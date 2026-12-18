/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package httpGo

// Certificates of single names from Let's Encrypt (ACME), made when they are
// first needed - for the names the program allows (EnableAutoCert), e.g. the
// subdomain of every project of gozaurus: a certificate of its own for each
// one instead of a wildcard, so no other name under the domain gets a valid
// certificate by accident.
//
// The order of the certificates (LnMultiCerts.getCertificate):
//  1. a certificate of the name itself from the directories (certbot, files);
//  2. an allowed name: its certificate from Let's Encrypt, once it is ready.
//     It is made in the background - on the first visit or by PrefetchAutoCert,
//     once at a time, after a failure not again for autoCertRetry; meanwhile
//     the handshake gets the next certificate (3.) and never waits for
//     Let's Encrypt. Then it is kept in the cache and renewed by autocert;
//     In the httpgo of a project in a container (no EnableAutoCert) - the
//     certificate gate got for the name, read from the mounted cache
//     (autocert_files.go): the project answers on its own port with it too;
//  3. a wildcard, the parent directory, the fallback - as before.
//
// Let's Encrypt checks the name on this server: by TLS-ALPN-01 on the TLS
// port (acme-tls/1, no extra setup) or by HTTP-01 on the redirect port
// (/.well-known/acme-challenge/, RunRedirectNoSecure).
//
//	HTTPGO_AUTOCERT_DIR     the cache of the certificates, default /etc/ssl/autocert
//	HTTPGO_AUTOCERT_EMAIL   the e-mail of the account at Let's Encrypt (its notices), optional

import (
	"context"
	"crypto/tls"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/errors"
	"github.com/valyala/fasthttp"
	"github.com/valyala/fasthttp/fasthttpadaptor"
	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"

	"github.com/ruslanBik4/logs"
)

// the settings of the environment
const (
	AutoCertDirEnv   = "HTTPGO_AUTOCERT_DIR"
	AutoCertEmailEnv = "HTTPGO_AUTOCERT_EMAIL"
	// DefaultAutoCertDir keeps the account key and the certificates
	DefaultAutoCertDir = "/etc/ssl/autocert"
)

// autoCertRetry: a name whose certificate failed is not asked for again before
// (Let's Encrypt allows 5 failed checks of a name an hour)
const autoCertRetry = 15 * time.Minute

// autoCert is the manager of EnableAutoCert (nil - off)
type autoCert struct {
	m     *autocert.Manager
	allow func(host string) bool
	http  fasthttp.RequestHandler // HTTP-01 answers

	ready   sync.Map // host -> true: its certificate is made (or read from the cache)
	pending sync.Map // host -> true: being made now
	failed  sync.Map // host -> time.Time of the last failure
}

// obtain makes the certificate of host in the background, once at a time
func (a *autoCert) obtain(host string) {
	if t, ok := a.failed.Load(host); ok && time.Since(t.(time.Time)) < autoCertRetry {
		return
	}
	if _, busy := a.pending.LoadOrStore(host, true); busy {
		return
	}
	go func() {
		defer a.pending.Delete(host)
		if !a.allow(host) {
			return
		}
		start := time.Now()
		// the cache first (a quick read), else Let's Encrypt (seconds .. a minute)
		if _, err := a.m.GetCertificate(browserHello(host)); err != nil {
			a.failed.Store(host, time.Now())
			logs.ErrorLog(err, "[CERT] the certificate of %s from Let's Encrypt (next try in %v)", host, autoCertRetry)
			return
		}
		a.failed.Delete(host)
		a.ready.Store(host, true)
		logs.StatusLog("[CERT] %s: the certificate of Let's Encrypt is ready (%v)", host, time.Since(start).Round(time.Millisecond))
		notifyAutoCertReady(host)
	}()
}

// browserHello is the ClientHelloInfo of a browser of today for host.
// autocert picks the key of the certificate by it: from an empty one (no
// ECDSA in it) it made an RSA certificate ("<host>+rsa" in the cache), which
// browsers do not use - the first visitor's handshake asked Let's Encrypt for
// the ECDSA one again, waiting for it (and spending the limit of the domain).
func browserHello(host string) *tls.ClientHelloInfo {
	return &tls.ClientHelloInfo{
		ServerName:        host,
		SignatureSchemes:  []tls.SignatureScheme{tls.ECDSAWithP256AndSHA256},
		SupportedCurves:   []tls.CurveID{tls.X25519, tls.CurveP256},
		CipherSuites:      []uint16{tls.TLS_AES_128_GCM_SHA256, tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256},
		SupportedVersions: []uint16{tls.VersionTLS13, tls.VersionTLS12},
	}
}

var autoCertOn atomic.Pointer[autoCert]

// AutoCertCacheDir is the folder of the cache of autocert: $HTTPGO_AUTOCERT_DIR
// or DefaultAutoCertDir. A certificate of a name is the file <name> there
// (the key and the chain in PEM).
func AutoCertCacheDir() string {
	if dir := strings.TrimSpace(os.Getenv(AutoCertDirEnv)); dir != "" {
		return dir
	}
	return DefaultAutoCertDir
}

var (
	readyHooksMu sync.RWMutex
	readyHooks   []func(host string)
)

// OnAutoCertReady registers hook, called (in the background) when the
// certificate of a name is ready in the cache: e.g. to copy it into the folder
// of the app of that name. Renewals of autocert do not call it: they rewrite
// the file of the cache in its own time.
func OnAutoCertReady(hook func(host string)) {
	readyHooksMu.Lock()
	defer readyHooksMu.Unlock()
	readyHooks = append(readyHooks, hook)
}

func notifyAutoCertReady(host string) {
	readyHooksMu.RLock()
	hooks := readyHooks
	readyHooksMu.RUnlock()
	for _, hook := range hooks {
		hook(host)
	}
}

// EnableAutoCert turns the certificates of Let's Encrypt on: a name for which
// allow returns true gets a certificate of its own on its first TLS handshake.
// allow is called for every such handshake: keep it fast. Only names that
// point to this server can be checked by Let's Encrypt; mind its rate limits
// (50 certificates a week for a registered domain).
func EnableAutoCert(allow func(host string) bool) error {
	if allow == nil {
		return errors.New("EnableAutoCert: no policy of the names")
	}
	dir := AutoCertCacheDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.Wrap(err, "the cache of the certificates")
	}
	m := &autocert.Manager{
		Prompt: autocert.AcceptTOS,
		Cache:  autocert.DirCache(dir),
		Email:  strings.TrimSpace(os.Getenv(AutoCertEmailEnv)),
		HostPolicy: func(_ context.Context, host string) error {
			if allow(host) {
				return nil
			}
			return errors.Errorf("%s is not allowed for a certificate", host)
		},
		RenewBefore: 30 * 24 * time.Hour,
	}
	a := &autoCert{m: m, allow: allow}
	// HTTPHandler(nil) answers the challenges and redirects the rest to https
	a.http = fasthttpadaptor.NewFastHTTPHandler(m.HTTPHandler(nil))
	autoCertOn.Store(a)
	logs.StatusLog("[CERT] certificates of Let's Encrypt for the allowed names: cache %s", dir)
	return nil
}

// PrefetchAutoCert makes (or reads from the cache) the certificate of an
// allowed name now, so its first visitor does not wait for Let's Encrypt
// (in the background: it never blocks; the policy is checked there too).
func PrefetchAutoCert(host string) {
	a := autoCertOn.Load()
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if a == nil || host == "" {
		return
	}
	a.obtain(host)
}

// autoCertificate: the certificate of Let's Encrypt for an allowed name when
// it is ready, or the answer of a TLS-ALPN-01 check; nil, nil - not ready yet
// (it is asked for in the background) or not ours to make
func autoCertificate(chi *tls.ClientHelloInfo, host string) (*tls.Certificate, error) {
	a := autoCertOn.Load()
	if a == nil {
		return nil, nil
	}
	// the check of Let's Encrypt on this port: autocert answers it at once
	if slices.Contains(chi.SupportedProtos, acme.ALPNProto) {
		return a.m.GetCertificate(chi)
	}
	if !a.allow(host) {
		return nil, nil
	}
	if _, ok := a.ready.Load(host); ok {
		// in the memory of autocert: no waiting (it renews in the background)
		return a.m.GetCertificate(chi)
	}
	a.obtain(host)
	return nil, nil
}

// autoCertChallenge answers an HTTP-01 check of Let's Encrypt; false - it is
// not a check (or the certificates are off)
func autoCertChallenge(ctx *fasthttp.RequestCtx) bool {
	a := autoCertOn.Load()
	if a == nil || !strings.HasPrefix(string(ctx.Path()), "/.well-known/acme-challenge/") {
		return false
	}
	a.http(ctx)
	return true
}
