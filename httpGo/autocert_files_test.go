/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package httpGo

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeCacheCert writes a file of the cache of autocert: key + certificate of names
func writeCacheCert(t *testing.T, fileName string, serial int64, notAfter time.Time, names ...string) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: names[0]}, DNSNames: names,
		NotBefore: time.Now().Add(-2 * time.Hour), NotAfter: notAfter}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	b := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})
	b = append(b, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	if err := os.WriteFile(fileName, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// the httpgo of a project (no EnableAutoCert) serves the certificate gate got
// for its name: portyanki.gomc.dev:44139 must not get the first certificate of the dirs
func TestCertFromAutoCertCache(t *testing.T) {
	sites := t.TempDir()
	writeCert(t, filepath.Join(sites, "farba.box"), "farba.box", 1) // the fallback

	cache := t.TempDir()
	t.Setenv(AutoCertDirEnv, cache)
	autoCertOn.Store(nil)
	old := autoCertFilesCheck
	autoCertFilesCheck = 0
	t.Cleanup(func() { autoCertFilesCheck = old })

	future := time.Now().Add(80 * 24 * time.Hour)
	writeCacheCert(t, filepath.Join(cache, "portyanki.gomc.dev"), 2, future, "portyanki.gomc.dev")
	writeCacheCert(t, filepath.Join(cache, "toools.gomc.dev+rsa"), 3, future, "toools.gomc.dev")
	writeCacheCert(t, filepath.Join(cache, "old.gomc.dev"), 4, time.Now().Add(-time.Hour), "old.gomc.dev")
	// a file under a name it is not valid for
	writeCacheCert(t, filepath.Join(cache, "wrong.gomc.dev"), 5, future, "other.gomc.dev")

	m := newCertMaps(sites)
	if err := m.loadCertificates(); err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]int64{
		"portyanki.gomc.dev":  2,
		"PORTYANKI.gomc.dev.": 2,
		"toools.gomc.dev":     1, // only "+rsa": not used
		"old.gomc.dev":        1, // expired
		"wrong.gomc.dev":      1, // not its name
		"unknown.gomc.dev":    1,
	} {
		if got := serial(t, m, host); got != want {
			t.Errorf("%q: serial %d, want %d", host, got, want)
		}
	}

	// renewed by gate: the new file is read
	writeCacheCert(t, filepath.Join(cache, "portyanki.gomc.dev"), 6, future, "portyanki.gomc.dev")
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(filepath.Join(cache, "portyanki.gomc.dev"), later, later); err != nil {
		t.Fatal(err)
	}
	if got := serial(t, m, "portyanki.gomc.dev"); got != 6 {
		t.Errorf("after renewal: serial %d, want 6", got)
	}

	// removed (the project is gone): the fallback again, nothing kept
	if err := os.Remove(filepath.Join(cache, "portyanki.gomc.dev")); err != nil {
		t.Fatal(err)
	}
	if got := serial(t, m, "portyanki.gomc.dev"); got != 1 {
		t.Errorf("after removal: serial %d, want 1", got)
	}
}

// gate (EnableAutoCert) does not read the files itself: its manager decides
func TestCertAutoCertCacheNotOnGate(t *testing.T) {
	sites := t.TempDir()
	writeCert(t, filepath.Join(sites, "farba.box"), "farba.box", 1)
	cache := t.TempDir()
	t.Setenv(AutoCertDirEnv, cache)
	writeCacheCert(t, filepath.Join(cache, "stopped.gomc.dev"), 2, time.Now().Add(24*time.Hour), "stopped.gomc.dev")
	if err := EnableAutoCert(func(string) bool { return false }); err != nil {
		t.Fatal(err)
	}
	defer autoCertOn.Store(nil)

	m := newCertMaps(sites)
	if err := m.loadCertificates(); err != nil {
		t.Fatal(err)
	}
	// a stopped project has no certificate on gate (phishing)
	if got := serial(t, m, "stopped.gomc.dev"); got != 1 {
		t.Errorf("gate served the file of a not allowed name: serial %d", got)
	}
}

func TestCacheFileName(t *testing.T) {
	for name, want := range map[string]bool{
		"portyanki.gomc.dev":  true,
		"acme_account+key":    false,
		"toools.gomc.dev+rsa": false,
		"../etc/passwd":       false,
		"a/b.dev":             false,
		".hidden.dev":         false,
		"localhost":           false,
		"":                    false,
	} {
		if got := cacheFileName(name); got != want {
			t.Errorf("cacheFileName(%q) = %v, want %v", name, got, want)
		}
	}
}
