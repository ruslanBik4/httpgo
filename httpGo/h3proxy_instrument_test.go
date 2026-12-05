/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package httpGo

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/quic-go/quic-go/http3"

	"github.com/ruslanBik4/logs"
)

func tlsCert(t *testing.T) tls.Certificate {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: k}
}

// upstream: /trunc promises 100000 bytes, sends 5000, then drops the TCP conn;
// /slow streams 64KiB chunks for a while; /ok is fine.
func upstream(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/trunc":
			w.Header().Set("Content-Length", "100000")
			w.WriteHeader(200)
			_, _ = w.Write([]byte(strings.Repeat("a", 5000)))
			w.(http.Flusher).Flush()
			c, _, _ := w.(http.Hijacker).Hijack()
			_ = c.Close()
		case "/slow":
			for i := 0; i < 200 && r.Context().Err() == nil; i++ {
				_, _ = w.Write(make([]byte, 64<<10))
				w.(http.Flusher).Flush()
				time.Sleep(5 * time.Millisecond)
			}
		default:
			_, _ = io.WriteString(w, "ok")
		}
	}))
}

func startH3(t *testing.T, h http.Handler) (addr string, cl *http.Client) {
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http3.Server{Handler: h, TLSConfig: http3.ConfigureTLSConfig(&tls.Config{Certificates: []tls.Certificate{tlsCert(t)}})}
	go func() { _ = srv.Serve(udp) }()
	t.Cleanup(func() { _ = srv.Close() })
	tr := &http3.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	t.Cleanup(func() { _ = tr.Close() })
	return udp.LocalAddr().String(), &http.Client{Transport: tr, Timeout: 10 * time.Second}
}

func newProxy(target string) *httputil.ReverseProxy {
	u, _ := url.Parse(target)
	return httputil.NewSingleHostReverseProxy(u)
}

func get(cl *http.Client, url string) (int, int, error) {
	resp, err := cl.Get(url)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return resp.StatusCode, len(b), err
}

func hasLine(prefix, contains string) bool {
	for _, l := range logs.Snapshot() {
		if strings.HasPrefix(l, prefix) && strings.Contains(l, contains) {
			return true
		}
	}
	return false
}

func TestTruncatedUpstream_BeforeAndAfter(t *testing.T) {
	up := upstream(t)
	defer up.Close()

	// BEFORE: plain ReverseProxy as http3 handler -> truncated body looks like success.
	addr, cl := startH3(t, newProxy(up.URL))
	status, n, err := get(cl, "https://"+addr+"/trunc")
	t.Logf("plain proxy:        status=%d bytes=%d readErr=%v", status, n, err)
	if err != nil || n != 5000 {
		t.Fatalf("expected silent truncation with plain proxy, got n=%d err=%v", n, err)
	}

	// AFTER: instrumented -> stream is reset, client sees an error, log has details.
	logs.Clear()
	addr, cl = startH3(t, InstrumentH3Proxy(newProxy(up.URL)))
	status, n, err = get(cl, "https://"+addr+"/trunc?x=1")
	t.Logf("instrumented proxy: status=%d bytes=%d readErr=%v", status, n, err)
	if err == nil {
		t.Fatal("client must see the response as broken")
	}
	time.Sleep(50 * time.Millisecond)
	if !hasLine("ERROR", "upstream body broke") || !hasLine("ERROR", "/trunc?x=1") {
		t.Fatalf("logs: %q", logs.Snapshot())
	}
	t.Logf("log: %s", logs.Snapshot()[0])
}

func TestClientCancelIsDebug(t *testing.T) {
	up := upstream(t)
	defer up.Close()
	logs.Clear()
	addr, cl := startH3(t, InstrumentH3Proxy(newProxy(up.URL)))

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://"+addr+"/slow", nil)
	req.Header.Set("Referer", "https://gomc.dev/Createx/Courses.html")
	resp, err := cl.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.CopyN(io.Discard, resp.Body, 200<<10)
	cancel() // like navigating to another page
	resp.Body.Close()

	deadline := time.Now().Add(3 * time.Second)
	for !hasLine("DEBUG", "client cancelled") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	for _, l := range logs.Snapshot() {
		t.Logf("log: %s", l)
		if strings.HasPrefix(l, "ERROR") {
			t.Errorf("client cancel must not be an error: %s", l)
		}
	}
	if !hasLine("DEBUG", "referer=https://gomc.dev/Createx/Courses.html") {
		t.Fatal("no debug line with request details")
	}

	// connection still fine
	if status, _, err := get(cl, "https://"+addr+"/ok"); err != nil || status != 200 {
		t.Fatal(status, err)
	}
}

func TestUpstreamDown(t *testing.T) {
	logs.Clear()
	addr, cl := startH3(t, InstrumentH3Proxy(newProxy("http://127.0.0.1:1")))
	status, _, err := get(cl, "https://"+addr+"/page")
	if err != nil || status != http.StatusBadGateway || !hasLine("ERROR", "upstream failed: GET https://"+addr+"/page") {
		t.Fatalf("status=%d err=%v logs=%q", status, err, logs.Snapshot())
	}
	fmt.Println(logs.Snapshot()[0])
}
