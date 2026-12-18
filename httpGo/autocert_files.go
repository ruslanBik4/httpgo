/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package httpGo

import (
	"crypto/tls"
	"crypto/x509"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ruslanBik4/logs"
)

// autoCertFilesCheck: how often a certificate read from the cache of autocert
// is checked for a renewed file
var autoCertFilesCheck = time.Minute

// autoCertFiles serves the certificates that another httpgo (gate with
// EnableAutoCert) got from Let's Encrypt, in the format of the cache of
// autocert, from $HTTPGO_AUTOCERT_DIR (/etc/ssl/autocert): a project in a
// container answers on its own port (portyanki.gomc.dev:44139) with the
// certificate gate got for its name. Gate copies only that one file into the
// folder of the project (gozaurus fabric/project_certs.go) - never its whole
// cache with the key of the account and the certificates of the others.
// The files are only read here: gate makes and renews the certificates.
//
// A file of the cache is named by its host and holds the key and the chain;
// "<host>+rsa" (RSA), "acme_account+key" and the tokens are not used.
type autoCertFiles struct {
	dir   string
	mu    sync.Mutex
	certs map[string]*autoCertFile // host -> its certificate (only found ones)
}

type autoCertFile struct {
	cert    *tls.Certificate
	modTime time.Time
	checked time.Time
}

func newAutoCertFiles() *autoCertFiles {
	return &autoCertFiles{dir: AutoCertCacheDir(), certs: make(map[string]*autoCertFile)}
}

// get returns the certificate of host from the cache, nil - there is none
// (or it is not valid for host any more)
func (f *autoCertFiles) get(host string) *tls.Certificate {
	if f == nil || f.dir == "" || !cacheFileName(host) {
		return nil
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	now := time.Now()
	entry, ok := f.certs[host]
	if ok && now.Sub(entry.checked) < autoCertFilesCheck {
		return entry.cert
	}

	fileName := filepath.Join(f.dir, host)
	info, err := os.Stat(fileName)
	if err != nil {
		// no file (a name of a scanner, a stopped project): not kept, so random names do not grow the map
		delete(f.certs, host)
		return nil
	}
	if ok && info.ModTime().Equal(entry.modTime) {
		entry.checked = now
		if entry.cert.Leaf.NotAfter.Before(now) {
			delete(f.certs, host)
			return nil
		}
		return entry.cert
	}

	cert, err := readAutoCertFile(fileName, host)
	if err != nil {
		logs.ErrorLog(err, "[CERT] %s in the cache of autocert", host)
		delete(f.certs, host)
		return nil
	}
	f.certs[host] = &autoCertFile{cert: cert, modTime: info.ModTime(), checked: now}
	if ok {
		logs.StatusLog("[CERT] %s: the renewed certificate of autocert is read (till %s)", host, cert.Leaf.NotAfter.Format(time.DateOnly))
	} else {
		logs.StatusLog("[CERT] %s: the certificate of autocert is read from %s (till %s)", host, f.dir, cert.Leaf.NotAfter.Format(time.DateOnly))
	}

	return cert
}

// readAutoCertFile parses a file of the cache of autocert (key + chain in PEM)
// and checks that it is valid for host now
func readAutoCertFile(fileName, host string) (*tls.Certificate, error) {
	b, err := os.ReadFile(fileName)
	if err != nil {
		return nil, err
	}
	// X509KeyPair takes the CERTIFICATE blocks from the first and the key from the second
	cert, err := tls.X509KeyPair(b, b)
	if err != nil {
		return nil, err
	}
	if cert.Leaf == nil {
		if cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0]); err != nil {
			return nil, err
		}
	}
	if err := cert.Leaf.VerifyHostname(host); err != nil {
		return nil, err
	}
	if now := time.Now(); now.After(cert.Leaf.NotAfter) || now.Before(cert.Leaf.NotBefore) {
		return nil, x509.CertificateInvalidError{Cert: cert.Leaf, Reason: x509.Expired}
	}

	return &cert, nil
}

// cacheFileName: host may be the name of a file of the cache - no path,
// none of the files of autocert that are not certificates of a name
func cacheFileName(host string) bool {
	return host != "" && strings.Contains(host, ".") &&
		!strings.ContainsAny(host, `/\+`) && !strings.Contains(host, "..") &&
		!strings.HasPrefix(host, ".")
}
