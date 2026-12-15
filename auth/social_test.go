/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package auth

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func fakeIDToken(claims map[string]any) string {
	enc := base64.RawURLEncoding
	h, _ := json.Marshal(map[string]any{"alg": "none"})
	c, _ := json.Marshal(claims)
	return enc.EncodeToString(h) + "." + enc.EncodeToString(c) + ".sig"
}

// a provider whose token endpoint is a local test server answering with id_token
func fakeOIDC(t *testing.T, claims map[string]any, wantVerifier bool) (*SocialProvider, *httptest.Server) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("code") != "good-code" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		if wantVerifier && r.Form.Get("code_verifier") == "" {
			http.Error(w, `{"error":"no verifier"}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "at", "token_type": "Bearer", "expires_in": 3600,
			"id_token": fakeIDToken(claims),
		})
	}))
	t.Cleanup(srv.Close)

	p := GoogleProvider("client-1", "secret")
	p.Endpoint = oauth2.Endpoint{AuthURL: srv.URL + "/auth", TokenURL: srv.URL + "/token", AuthStyle: oauth2.AuthStyleInParams}

	return p, srv
}

func TestSocialFlow(t *testing.T) {
	p, _ := fakeOIDC(t, map[string]any{
		"iss": "https://accounts.google.com", "aud": "client-1", "sub": "42",
		"email": "Ann@Example.com", "email_verified": true, "name": "Ann",
		"exp": time.Now().Add(time.Hour).Unix(),
	}, true)
	s := NewSocialAuth(p)

	authURL, state, err := s.Begin("google", "https://site/oauth/callback/google", "//evil.com", true)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(authURL)
	q := u.Query()
	if q.Get("state") != state || q.Get("code_challenge") == "" || q.Get("redirect_uri") != "https://site/oauth/callback/google" {
		t.Fatalf("auth url %s", authURL)
	}

	if _, err := s.TakeSession("google", state, "other-browser"); err != ErrSocialState {
		t.Fatalf("a state from another browser must fail, got %v", err)
	}
	// the failed take above must not have burnt the state of the real browser?
	// It does: a state is one-shot - start again.
	_, state, _ = s.Begin("google", "https://site/oauth/callback/google", "/shop?x=1", true)
	sess, err := s.TakeSession("google", state, state)
	if err != nil {
		t.Fatal(err)
	}
	if sess.ReturnTo != "/shop?x=1" || !sess.Popup {
		t.Fatalf("session %+v", sess)
	}
	if _, err := s.TakeSession("google", state, state); err != ErrSocialState {
		t.Fatal("a state must work only once")
	}

	id, err := s.Exchange(context.Background(), sess, "good-code", "https://site/oauth/callback/google")
	if err != nil {
		t.Fatal(err)
	}
	if id.Login() != "ann@example.com" || id.Provider != "google" || id.Name != "Ann" {
		t.Fatalf("identity %+v", id)
	}

	data, err := SocialLogin(NewAuthBearer(nil), id)
	if err != nil {
		t.Fatal(err)
	}
	td := data.(*SimpleTokenData)
	if td.Token == "" || td.Name != "ann@example.com" || td.Admin || td.Creds != nil {
		t.Fatalf("token data %+v", td)
	}
}

func TestSocialRejectsForeignIDToken(t *testing.T) {
	for name, claims := range map[string]map[string]any{
		"other client": {"iss": "https://accounts.google.com", "aud": "client-2", "sub": "1"},
		"other issuer": {"iss": "https://evil.example", "aud": "client-1", "sub": "1"},
		"expired":      {"iss": "accounts.google.com", "aud": []string{"client-1"}, "sub": "1", "exp": time.Now().Add(-time.Hour).Unix()},
	} {
		p, _ := fakeOIDC(t, claims, false)
		s := NewSocialAuth(p)
		_, state, _ := s.Begin("google", "https://site/cb", "/", false)
		sess, _ := s.TakeSession("google", state, state)
		if _, err := s.Exchange(context.Background(), sess, "good-code", "https://site/cb"); err == nil {
			t.Errorf("%s: id_token accepted", name)
		}
	}
}

func TestSocialUnverifiedEmailIsSeparateAccount(t *testing.T) {
	id := &SocialIdentity{Provider: "meta", Subject: "777", Email: "boss@example.com"}
	if id.Login() != "meta:777" {
		t.Fatalf("unverified e-mail used as login: %s", id.Login())
	}
}

func TestSafeReturnTo(t *testing.T) {
	for in, want := range map[string]string{
		"/a/b?c=1":          "/a/b?c=1",
		"//evil.com":        "/",
		"https://evil.com":  "/",
		"/\\evil.com":       "/",
		"":                  "/",
		"/x\r\nSet-Cookie:": "/",
	} {
		if got := safeReturnTo(in); got != want {
			t.Errorf("safeReturnTo(%q) = %q", in, got)
		}
	}
}

func TestAppleClientSecret(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})

	p, err := AppleProvider("com.example.web", "TEAM123", "KEY456", pemKey)
	if err != nil {
		t.Fatal(err)
	}
	if p.CallbackPath() != "/oauth/post_callback/apple" {
		t.Fatal(p.CallbackPath())
	}

	jwt, err := p.secret()
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(jwt, ".")
	enc := base64.RawURLEncoding
	var header, claims map[string]any
	h, _ := enc.DecodeString(parts[0])
	c, _ := enc.DecodeString(parts[1])
	_ = json.Unmarshal(h, &header)
	_ = json.Unmarshal(c, &claims)
	if header["alg"] != "ES256" || header["kid"] != "KEY456" ||
		claims["iss"] != "TEAM123" || claims["sub"] != "com.example.web" || claims["aud"] != "https://appleid.apple.com" {
		t.Fatalf("header %v claims %v", header, claims)
	}

	sig, _ := enc.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
	if len(sig) != 64 || !ecdsa.Verify(&key.PublicKey, sum[:], r, s) {
		t.Fatal("ES256 signature does not verify")
	}

	if _, err := AppleProvider("id", "team", "key", []byte("not a key")); err == nil {
		t.Fatal("a broken key must be refused")
	}
}

func TestWriteSocialResult(t *testing.T) {
	var buf bytes.Buffer
	WriteSocialResult(&buf, &SocialSession{State: "st", Popup: false, ReturnTo: "/p"},
		map[string]string{"name": "</script><b>x"}, "")
	out := buf.String()
	if strings.Contains(out, "</script><b>") {
		t.Fatal("user data must not break out of <script>")
	}
	if !strings.Contains(out, `back = "/p"`) || !strings.Contains(out, `popup = false`) {
		t.Fatal(out)
	}
}

// the passkey account and the social one are the same account
func TestSocialLoginSharesPasskeyAccount(t *testing.T) {
	store := NewSimplePasskeyStore(NewMapTokens(time.Hour))
	passkeyUser, err := store.FindOrCreateByLogin("ann@example.com")
	if err != nil {
		t.Fatal(err)
	}

	res, err := SocialLogin(store, &SocialIdentity{Provider: "github", Subject: "9", Email: "ANN@example.com", EmailVerified: true})
	if err != nil {
		t.Fatal(err)
	}
	td, ok := res.(*SimpleTokenData)
	if !ok || td.Token == "" {
		t.Fatalf("login response %#v", res)
	}
	data, _ := passkeyUser.NewToken()
	if td.GetUserID() != data.GetUserID() {
		t.Fatalf("social login opened another account: %d != %d", td.GetUserID(), data.GetUserID())
	}
}
