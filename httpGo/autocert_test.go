/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package httpGo

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/valyala/fasthttp"
	"golang.org/x/crypto/acme"
)

func TestAutoCertPolicy(t *testing.T) {
	t.Setenv(AutoCertDirEnv, t.TempDir())
	if c, err := autoCertificate(&tls.ClientHelloInfo{ServerName: "x.gomc.dev"}, "x.gomc.dev"); c != nil || err != nil {
		t.Fatal("off: must give nothing")
	}
	if err := EnableAutoCert(func(h string) bool { return h == "createx.gomc.dev" }); err != nil {
		t.Fatal(err)
	}
	defer autoCertOn.Store(nil)
	if c, err := autoCertificate(&tls.ClientHelloInfo{ServerName: "evil.gomc.dev"}, "evil.gomc.dev"); c != nil || err != nil {
		t.Fatal("a name not allowed must give nothing")
	}
	var req fasthttp.Request
	req.SetRequestURI("http://createx.gomc.dev/.well-known/acme-challenge/abc")
	ctx := &fasthttp.RequestCtx{}
	ctx.Init(&req, nil, nil)
	if !autoCertChallenge(ctx) || ctx.Response.StatusCode() != 404 {
		t.Fatal("an unknown token: 404 of autocert", ctx.Response.StatusCode())
	}
	var req2 fasthttp.Request
	req2.SetRequestURI("http://createx.gomc.dev/index.html")
	ctx2 := &fasthttp.RequestCtx{}
	ctx2.Init(&req2, nil, nil)
	if autoCertChallenge(ctx2) {
		t.Fatal("not a challenge")
	}
}

// a handshake never waits for Let's Encrypt; a failed name is not asked again at once
func TestAutoCertNoWait(t *testing.T) {
	t.Setenv(AutoCertDirEnv, t.TempDir())
	if err := EnableAutoCert(func(h string) bool { return h == "createx.gomc.dev" }); err != nil {
		t.Fatal(err)
	}
	defer autoCertOn.Store(nil)
	a := autoCertOn.Load()
	// an ACME server that does not answer: the certificate cannot be made
	a.m.Client = &acme.Client{DirectoryURL: "http://127.0.0.1:1/directory"}

	start := time.Now()
	c, err := autoCertificate(&tls.ClientHelloInfo{ServerName: "createx.gomc.dev"}, "createx.gomc.dev")
	if c != nil || err != nil || time.Since(start) > 100*time.Millisecond {
		t.Fatalf("the handshake waited %v (%v, %v)", time.Since(start), c, err)
	}
	for i := 0; i < 100; i++ {
		if _, failed := a.failed.Load("createx.gomc.dev"); failed {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, failed := a.failed.Load("createx.gomc.dev"); !failed {
		t.Fatal("the failure is not kept")
	}
	PrefetchAutoCert("createx.gomc.dev")
	if _, busy := a.pending.Load("createx.gomc.dev"); busy {
		t.Fatal("asked again right after the failure")
	}
}

// writeAutoCertCache stores a certificate of host in the cache of autocert the
// way autocert does it (key, then the chain); rsa - the "+rsa" entry
func writeAutoCertCache(t *testing.T, dir, host string, rsa bool) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(80 * 24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	var b bytes.Buffer
	pem.Encode(&b, &pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})
	pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	name := host
	if rsa {
		name += "+rsa"
	}
	if err := os.WriteFile(filepath.Join(dir, name), b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

// the prefetch asks for the certificate browsers use (ECDSA): with an empty
// ClientHelloInfo autocert made an RSA one ("host+rsa"), so the first visitor's
// handshake asked Let's Encrypt for a second certificate
func TestAutoCertPrefetchECDSA(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(AutoCertDirEnv, dir)
	if err := EnableAutoCert(func(h string) bool { return h == "toools.gomc.dev" }); err != nil {
		t.Fatal(err)
	}
	defer autoCertOn.Store(nil)
	a := autoCertOn.Load()
	// Let's Encrypt cannot be reached: only the cache can give the certificate
	a.m.Client = &acme.Client{DirectoryURL: "http://127.0.0.1:1/directory"}
	writeAutoCertCache(t, dir, "toools.gomc.dev", false)

	readyHost := make(chan string, 1)
	OnAutoCertReady(func(host string) { readyHost <- host })
	defer func() { readyHooks = nil }()

	PrefetchAutoCert("toools.gomc.dev")
	for i := 0; i < 100; i++ {
		if _, busy := a.pending.Load("toools.gomc.dev"); !busy {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, ok := a.ready.Load("toools.gomc.dev"); !ok {
		t.Fatal("the ECDSA certificate in the cache is not found by the prefetch")
	}
	select {
	case host := <-readyHost:
		if host != "toools.gomc.dev" {
			t.Errorf("OnAutoCertReady got %q", host)
		}
	case <-time.After(time.Second):
		t.Error("OnAutoCertReady is not called")
	}

	// a browser (ECDSA) gets it at once
	chi := &tls.ClientHelloInfo{ServerName: "toools.gomc.dev",
		SignatureSchemes: []tls.SignatureScheme{tls.ECDSAWithP256AndSHA256, tls.PSSWithSHA256},
		SupportedCurves:  []tls.CurveID{tls.X25519, tls.CurveP256},
		CipherSuites:     []uint16{tls.TLS_AES_128_GCM_SHA256, tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256}}
	c, err := autoCertificate(chi, "toools.gomc.dev")
	if err != nil || c == nil {
		t.Fatalf("no certificate for the browser: %v", err)
	}
	if _, ok := c.PrivateKey.(*ecdsa.PrivateKey); !ok {
		t.Fatalf("the browser got %T, want an ECDSA key", c.PrivateKey)
	}
}
