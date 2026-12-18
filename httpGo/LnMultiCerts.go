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
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/valyala/fasthttp/reuseport"
	"golang.org/x/crypto/acme"

	"github.com/ruslanBik4/httpgo/services"
	"github.com/ruslanBik4/logs"
)

// DefaultCertName is the domain directory whose certificate is served to
// clients asking for an unknown name (e.g. "localhost", an IP, no SNI).
// Without it the first certificate loaded is used.
const DefaultCertName = "default"

// DefaultCertDir is a directory containing a subfolder per domain
// (<dir>/<domain>/fullchain.pem + privkey.pem, or server.crt + server.key).
const DefaultCertDir = "/etc/ssl/sites"

// CertReloadEnv is how often the certificates are read again (a renewed one
// of Let's Encrypt is used without a restart): a duration ("6h", "30m"),
// "0" - never; DefaultCertReload when it is not set
const CertReloadEnv = "HTTPGO_CERT_RELOAD"

// DefaultCertReload: certbot renews a certificate 30 days before its end
const DefaultCertReload = 12 * time.Hour

// certReload is the period of CertReloadEnv (0 - no reload)
func certReload() time.Duration {
	v := strings.TrimSpace(os.Getenv(CertReloadEnv))
	if v == "" {
		return DefaultCertReload
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		logs.ErrorLog(err, "%s=%q: the certificates are read again every %v", CertReloadEnv, v, DefaultCertReload)
		return DefaultCertReload
	}
	return d
}

// CertDirEnv overrides DefaultCertDir when no directory is passed explicitly.
// Several directories are separated like $PATH: "/etc/ssl/sites:/home/app/certs".
const CertDirEnv = "HTTPGO_CERT_DIR"

// ResolveCertDirs picks the certificate directories:
// explicit arguments > $HTTPGO_CERT_DIR > DefaultCertDir.
// Empty entries are ignored, duplicates removed, order kept (it is the priority).
func ResolveCertDirs(dirs ...string) []string {
	res := cleanDirs(dirs)
	if len(res) == 0 {
		res = cleanDirs(filepath.SplitList(os.Getenv(CertDirEnv)))
	}
	if len(res) == 0 {
		res = []string{DefaultCertDir}
	}
	return res
}

func cleanDirs(dirs []string) []string {
	res := make([]string, 0, len(dirs))
	for _, d := range dirs {
		if d = strings.TrimSpace(d); d == "" {
			continue
		}
		if d = filepath.Clean(d); !slices.Contains(res, d) {
			res = append(res, d)
		}
	}
	return res
}

// certificate cache
type certMaps struct {
	baseDirs  []string
	certMap   map[string]*tls.Certificate
	certMutex sync.RWMutex
	// fallback answers unknown names; fixed at load time so every connection
	// gets the same certificate (map iteration order is random)
	fallback *tls.Certificate
	// loadOrder - domains in the order they were loaded (dirs priority, then name)
	loadOrder []string
	// bySAN: a name listed in a certificate (DNSNames) -> that certificate, so a
	// subdomain is served by the certificate that names it whatever its directory is
	bySAN map[string]*tls.Certificate
	// byWildcard: "example.com" -> the certificate of "*.example.com"
	byWildcard map[string]*tls.Certificate
	// warned: hosts served by a parent certificate that does not cover them (logged once)
	warned sync.Map
	// quiet: a periodic reload (reloadEvery) - only renewed certificates are logged
	quiet bool
	// autoFiles: the certificates of the cache of autocert of gate (autocert_files.go),
	// for the httpgo of a project in a container
	autoFiles *autoCertFiles
}

// newCertMaps creates a cache reading from baseDirs (none/empty -> ResolveCertDirs default).
func newCertMaps(baseDirs ...string) *certMaps {
	return &certMaps{
		baseDirs: ResolveCertDirs(baseDirs...),
		certMap:  make(map[string]*tls.Certificate),

		bySAN:      make(map[string]*tls.Certificate),
		byWildcard: make(map[string]*tls.Certificate),
		autoFiles:  newAutoCertFiles(),
	}
}

// firstExisting returns the first file of names that exists in dir.
func firstExisting(dir string, names ...string) (string, error) {
	var err error
	for _, name := range names {
		p := filepath.Join(dir, name)
		if _, err = os.Stat(p); err == nil {
			return p, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("none of %v found in %s: %w", names, dir, err)
}

// hasCertFiles reports that dir has a certificate and its key
func hasCertFiles(dir string) bool {
	_, errCert := firstExisting(dir, "fullchain.pem", "server.crt")
	_, errKey := firstExisting(dir, "privkey.pem", "server.key")
	return errCert == nil && errKey == nil
}

func (m *certMaps) readCertificates(baseDir, domain string) (tls.Certificate, error) {
	dir := filepath.Join(baseDir, domain)

	certFile, err := firstExisting(dir, "fullchain.pem", "server.crt")
	if err != nil {
		return tls.Certificate{}, err
	}
	keyFile, err := firstExisting(dir, "privkey.pem", "server.key")
	if err != nil {
		return tls.Certificate{}, err
	}

	return tls.LoadX509KeyPair(certFile, keyFile)
}

// loadCertificates scans every base directory in order. When a domain exists
// in several directories, the first one wins. A missing/unreadable directory
// is logged and skipped; it's an error only if no certificate loads at all.
func (m *certMaps) loadCertificates() error {
	m.certMutex.Lock()
	defer m.certMutex.Unlock()

	// alias domain -> target domain, e.g. www.example.com -> example.com.
	// Resolved after all directories are read, so an alias may point to a
	// domain found in another directory.
	symLinks := make(map[string]string)
	var dirErrs []error
	for _, baseDir := range m.baseDirs {
		if err := m.loadDir(baseDir, symLinks); err != nil {
			logs.ErrorLog(err)
			dirErrs = append(dirErrs, err)
		}
	}

	for alias, target := range symLinks {
		if _, ok := m.certMap[alias]; ok {
			continue // a real cert directory with that name wins over an alias
		}
		if cert, ok := m.certMap[target]; ok {
			m.certMap[alias] = cert
			if !m.quiet {
				logs.StatusLog("[CERT] %s uses certificate of %s", alias, target)
			}
		}
	}

	m.indexNames()
	m.fallback = m.chooseFallback()

	if len(m.certMap) == 0 {
		return fmt.Errorf("no certificates loaded from %v (set %s or pass certDirs): %w",
			m.baseDirs, CertDirEnv, errors.Join(dirErrs...))
	}

	return nil
}

func (m *certMaps) loadDir(baseDir string, symLinks map[string]string) error {
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return fmt.Errorf("cannot read cert directory %s: %w", baseDir, err)
	}

	for _, e := range entries {
		name := strings.ToLower(e.Name())
		isDir := e.IsDir()
		if e.Type()&fs.ModeSymlink != 0 {
			// a link to a directory of certificate files is the directory of its name:
			// /etc/ssl/sites/gomc.dev -> /etc/letsencrypt/live/gomc.dev
			if info, err := os.Stat(filepath.Join(baseDir, e.Name())); err == nil && info.IsDir() &&
				hasCertFiles(filepath.Join(baseDir, e.Name())) {
				isDir = true
			}
		}
		if !isDir {
			if e.Type()&fs.ModeSymlink != 0 {
				// Resolve symlink (one hop)
				targetPath, err := os.Readlink(filepath.Join(baseDir, e.Name()))
				if err != nil {
					logs.ErrorLog(err)
					continue
				}
				if _, ok := symLinks[name]; !ok { // first directory wins
					symLinks[name] = strings.ToLower(filepath.Base(targetPath))
				}
			}
			continue
		}
		if _, ok := m.certMap[name]; ok {
			logs.DebugLog("[CERT] %s in %s skipped: already loaded from an earlier directory", e.Name(), baseDir)
			continue
		}
		cert, err := m.readCertificates(baseDir, e.Name())
		if err != nil {
			logs.ErrorLog(err, "Load cert for %s failed", e.Name())
			continue
		}

		m.certMap[name] = &cert
		m.loadOrder = append(m.loadOrder, name)
		if !m.quiet {
			logs.StatusLog("[CERT] Loaded certificate for %s from %s", e.Name(), baseDir)
		}
	}
	return nil
}

// reload reads the certificates again into a new cache and takes it when
// it loads: a failed read (a certificate being renewed) keeps the old ones
func (m *certMaps) reload() error {
	fresh := newCertMaps(m.baseDirs...)
	fresh.quiet = true
	if err := fresh.loadCertificates(); err != nil {
		return err
	}
	m.certMutex.Lock()
	changed := len(fresh.certMap) != len(m.certMap)
	for _, name := range fresh.loadOrder {
		c, old := fresh.certMap[name], m.certMap[name]
		switch {
		case old == nil:
			changed = true
			logs.StatusLog("[CERT] Loaded new certificate for %s", name)
		case c.Leaf != nil && !sameCert(old, c):
			changed = true
			logs.StatusLog("[CERT] Renewed certificate for %s, valid until %s", name, c.Leaf.NotAfter.Format(time.DateOnly))
		}
	}
	m.certMap, m.fallback, m.loadOrder = fresh.certMap, fresh.fallback, fresh.loadOrder
	m.bySAN, m.byWildcard = fresh.bySAN, fresh.byWildcard
	m.certMutex.Unlock()
	// warn again only about certificates that changed: the same ones were warned about
	if changed {
		m.warned.Clear()
	}
	return nil
}

// sameCert: both are the same certificate (by its serial number)
func sameCert(a, b *tls.Certificate) bool {
	return a != nil && b != nil && a.Leaf != nil && b.Leaf != nil && a.Leaf.SerialNumber.Cmp(b.Leaf.SerialNumber) == 0
}

// reloadEvery reads the certificates again every period (0 - never)
func (m *certMaps) reloadEvery(period time.Duration) {
	if period <= 0 {
		return
	}
	go func() {
		for range time.Tick(period) {
			if err := m.reload(); err != nil {
				logs.ErrorLog(err, "[CERT] the certificates are not read again, the old ones are kept")
			}
		}
	}()
}

// chooseFallback picks the certificate for unknown names: DefaultCertName if
// present, else the first one loaded. Caller holds certMutex.
func (m *certMaps) chooseFallback() *tls.Certificate {
	if cert, ok := m.certMap[DefaultCertName]; ok {
		return cert
	}
	for _, name := range m.loadOrder {
		if cert, ok := m.certMap[name]; ok {
			return cert
		}
	}
	return nil
}

// indexNames lists the names every loaded certificate is valid for, so a
// request for a subdomain finds the certificate by its names, not only by the
// name of its directory. The first loaded certificate (dirs priority, then
// name) wins a name. Caller holds certMutex.
func (m *certMaps) indexNames() {
	m.bySAN = make(map[string]*tls.Certificate)
	m.byWildcard = make(map[string]*tls.Certificate)
	for _, dir := range m.loadOrder {
		cert, ok := m.certMap[dir]
		if !ok {
			continue
		}
		leaf := cert.Leaf
		if leaf == nil && len(cert.Certificate) > 0 {
			var err error
			if leaf, err = x509.ParseCertificate(cert.Certificate[0]); err != nil {
				logs.ErrorLog(err, "[CERT] %s: cannot read names of the certificate", dir)
				continue
			}
			cert.Leaf = leaf
		}
		if leaf == nil {
			continue
		}
		for _, name := range leaf.DNSNames {
			name = strings.ToLower(strings.TrimSpace(name))
			if parent, ok := strings.CutPrefix(name, "*."); ok {
				if _, ok := m.byWildcard[parent]; !ok {
					m.byWildcard[parent] = cert
				}
			} else if _, ok := m.bySAN[name]; !ok {
				m.bySAN[name] = cert
			}
		}
	}
	// a directory "*.example.com" without a readable name list still serves its level
	for dir, cert := range m.certMap {
		if parent, ok := strings.CutPrefix(dir, "*."); ok {
			if _, ok := m.byWildcard[parent]; !ok {
				m.byWildcard[parent] = cert
			}
		}
	}
}

// lookup finds the certificate for host:
//  1. the directory of that name (a subdomain with its own certificate);
//  2. a certificate that lists the name;
//  3. a wildcard ("*.example.com") of a parent: a.b.example.com is checked
//     against *.b.example.com, *.example.com;
//  4. the directory of the nearest parent: createx.gomc.dev -> gomc.dev.
//
// nil - there is none. Caller holds certMutex.
func (m *certMaps) lookup(host string) *tls.Certificate {
	if cert, ok := m.certMap[host]; ok {
		return cert
	}
	if cert, ok := m.bySAN[host]; ok {
		return cert
	}
	for parent := parentDomain(host); parent != ""; parent = parentDomain(parent) {
		if cert, ok := m.byWildcard[parent]; ok {
			return cert
		}
	}
	for parent := parentDomain(host); parent != ""; parent = parentDomain(parent) {
		// a top level domain ("dev") is not a parent of sites
		if !strings.Contains(parent, ".") {
			break
		}
		if cert, ok := m.certMap[parent]; ok {
			m.warnNotCovered(host, parent, cert)
			return cert
		}
	}

	return nil
}

// parentDomain: "a.b.example.com" -> "b.example.com", "com" -> ""
func parentDomain(host string) string {
	_, parent, _ := strings.Cut(host, ".")
	return parent
}

// warnNotCovered logs once per host that the certificate of parent directory
// is not valid for host (it is not a wildcard): browsers will reject it
func (m *certMaps) warnNotCovered(host, parent string, cert *tls.Certificate) {
	if cert.Leaf == nil || cert.Leaf.VerifyHostname(host) == nil {
		return
	}
	// Not a site to fix: a name deeper than a child of parent (www.shop.gomc.dev -
	// *.gomc.dev would not cover it either) or, with the certificates of
	// Let's Encrypt on, a child that is not allowed one. Such names come from
	// scanners: they read the new certificates in the Certificate Transparency
	// logs and try www.<name> at once. Not kept in warned: random names would grow it.
	if parentDomain(host) != parent || autoCertOn.Load() != nil {
		logs.DebugLog("[CERT] %s is not a site of this server (a scanner, an old link?): it gets the certificate of %s", host, parent)
		return
	}
	if _, loaded := m.warned.LoadOrStore(host, true); !loaded {
		logs.ErrorLog(errors.New("certificate is not valid for the subdomain"),
			"[CERT] %s uses certificate of %s %v: add *.%s into it", host, parent, cert.Leaf.DNSNames, parent)
	}
}

func (m *certMaps) getCertificate(chi *tls.ClientHelloInfo) (*tls.Certificate, error) {
	host := strings.TrimSuffix(strings.ToLower(chi.ServerName), ".")

	// 1. a certificate of the name itself (files of the directories)
	m.certMutex.RLock()
	cert, own := m.certMap[host]
	if !own {
		cert, own = m.bySAN[host]
	}
	m.certMutex.RUnlock()
	if own {
		return cert, nil
	}

	// 2. a name allowed for Let's Encrypt (autocert.go) - outside the lock:
	// the first certificate of a name takes seconds
	if cert, err := autoCertificate(chi, host); cert != nil || err != nil {
		if err != nil {
			logs.ErrorLog(err, "[CERT] Let's Encrypt for %q", host)
		} else {
			return cert, nil
		}
	}

	// 2b. not gate: the certificate gate got for the name, read from its cache
	// of autocert (a project in a container on its own port)
	if autoCertOn.Load() == nil {
		if cert := m.autoFiles.get(host); cert != nil {
			return cert, nil
		}
	}

	// 3. a wildcard, the parent directory, the fallback
	m.certMutex.RLock()
	defer m.certMutex.RUnlock()
	if cert := m.lookup(host); cert != nil {
		return cert, nil
	}
	if m.fallback != nil {
		return m.fallback, nil
	}
	logs.StatusLog("[CERT] No certificate for %q", host)
	return nil, nil
}

type LnMultiCerts struct {
	net.Listener
	certMaps *certMaps
	tlsCfg   *tls.Config
	fPort    string
}

// CertDirs reports the directories certificates are loaded from, in priority order.
func (ln LnMultiCerts) CertDirs() []string { return slices.Clone(ln.certMaps.baseDirs) }

// GetTSLListener listens on fPort; when secure, serves TLS with per-domain
// certificates searched in certDirs, in order (optional; default:
// $HTTPGO_CERT_DIR or /etc/ssl/sites).
func GetTSLListener(secure bool, fPort string, certDirs ...string) net.Listener {
	ln, err := reuseport.Listen("tcp", fPort)
	if err != nil {
		cmd := exec.Command("lsof", "-i", "-P", "-n")
		b, err1 := cmd.CombinedOutput()
		if err1 == nil {
			b, err1 = services.RunGrep(b, fmt.Sprintf(`':%s.*(LISTEN'`, fPort))
		}
		if err1 != nil {
			logs.ErrorLog(err1, string(b), cmd.String())
		}
		// port is occupied - work serve unpassable
		logs.Fatal(err, "'%s'", b)
	}

	if secure {
		tlsListener := LnMultiCerts{
			certMaps: newCertMaps(certDirs...),
			fPort:    fPort,
		}
		err := tlsListener.certMaps.loadCertificates()
		if err != nil {
			logs.Fatal(err)
		}
		tlsListener.certMaps.reloadEvery(certReload())
		tlsListener.tlsCfg = &tls.Config{
			GetCertificate: tlsListener.certMaps.getCertificate,
			// acme-tls/1: the checks of Let's Encrypt (autocert.go)
			NextProtos: []string{"h2", "http/1.1", acme.ALPNProto},
			MinVersion: tls.VersionTLS12,
		}

		tlsListener.Listener = tls.NewListener(ln, tlsListener.tlsCfg)

		logs.StatusLog("[*] HTTPS multi-site proxy running on %s (certs: %v)", fPort, tlsListener.CertDirs())
		return tlsListener
	}
	return ln
}
