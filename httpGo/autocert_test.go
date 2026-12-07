/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package httpGo

import (
	"crypto/tls"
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
