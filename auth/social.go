/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/errors"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/endpoints"
)

// Social sign-in ("Sign in with Google / Apple / GitHub / Meta") - the
// password-free alternative to passkeys. The flow is plain OAuth 2.0 /
// OpenID Connect authorization code:
//
//	GET  /oauth/begin/{provider}           -> 302 to the provider (SocialAuth.Begin)
//	GET  /oauth/callback/{provider}        <- the provider sends the browser back
//	POST /oauth/post_callback/{provider}   <- the same for Apple (response_mode=form_post)
//
// The routes live in httpGo (createAdminRoutes), next to /webauthn/*. A
// project switches social sign-in on by putting a *SocialAuth into its
// apis.CtxApis under SocialAuthKey; without it the routes answer
// ErrRouteForbidden and the sign-in form shows no social buttons.
//
// The account is found the same way a passkey finds it: by login (the
// e-mail) through the app-wide auth manager when it is a SocialAccounts
// (*WebAuthnPasskey and every PasskeyStore are), so one person signing in
// with a passkey on one device and with Google on another lands in one
// account. Only an e-mail the provider itself vouches for (SocialIdentity.
// EmailVerified) is used as the login; otherwise the login is
// "provider:subject", a separate account, so nobody can take over an
// account by registering its e-mail at some provider unverified.

// SocialAuthKey is the apis.CtxApis key a project's *SocialAuth is stored under
const SocialAuthKey = authValue("socialAuth")

// SocialStateCookie binds the provider round trip to the browser that started it
const SocialStateCookie = "httpgo_oauth"

// SocialStateTTL is how long a started sign-in may take
const SocialStateTTL = 10 * time.Minute

// social errors
var (
	ErrSocialUnknownProvider = errors.New("social: unknown provider")
	ErrSocialState           = errors.New("social: sign-in expired or was started in another browser, try again")
	ErrSocialNoIdentity      = errors.New("social: the provider returned no account id")
	ErrSocialNoAccounts      = errors.New("social: the auth manager can not issue tokens")
)

// SocialIdentity is who the provider says signed in
type SocialIdentity struct {
	Provider      string `json:"provider"`
	Subject       string `json:"subject"` // the provider's own stable user id
	Email         string `json:"email,omitempty"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name,omitempty"`
}

// Login is the account key: the e-mail when the provider verified it,
// else "provider:subject"
func (s *SocialIdentity) Login() string {
	if s.EmailVerified && s.Email > "" {
		return strings.ToLower(s.Email)
	}

	return s.Provider + ":" + s.Subject
}

// SocialAccounts finds or creates the account of a social sign-in and issues
// its token. Every PasskeyStore (and so *WebAuthnPasskey, which embeds one)
// already is one.
type SocialAccounts interface {
	TokenIssuer
	FindOrCreateByLogin(login string) (PasskeyUser, error)
}

// SocialProvider is one "Sign in with ..." button
type SocialProvider struct {
	Name  string // url part and button id: google, apple, github, meta
	Title string // button text
	oauth2.Config
	// PKCE adds a code_verifier (RFC 7636) to the round trip
	PKCE bool
	// FormPost - the provider answers with a POST (Apple), so its callback
	// is /oauth/post_callback/{name}
	FormPost bool
	// AuthOptions are extra parameters of the authorization URL
	AuthOptions []oauth2.AuthCodeOption
	// secret, when set, makes a fresh client secret for every code exchange (Apple)
	secret func() (string, error)
	// identity reads who signed in from the exchanged token
	identity func(ctx context.Context, p *SocialProvider, tok *oauth2.Token) (*SocialIdentity, error)
}

// CallbackPath is the path of the redirect URI to register at the provider
func (p *SocialProvider) CallbackPath() string {
	if p.FormPost {
		return "/oauth/post_callback/" + p.Name
	}

	return "/oauth/callback/" + p.Name
}

// GoogleProvider - credentials of an OAuth client ("Web application") of
// https://console.cloud.google.com/apis/credentials
func GoogleProvider(clientID, clientSecret string) *SocialProvider {
	return &SocialProvider{
		Name:  "google",
		Title: "Google",
		Config: oauth2.Config{
			ClientID:     clientID,
			ClientSecret: clientSecret,
			Endpoint:     endpoints.Google,
			Scopes:       []string{"openid", "email", "profile"},
		},
		PKCE:        true,
		AuthOptions: []oauth2.AuthCodeOption{oauth2.SetAuthURLParam("prompt", "select_account")},
		identity: func(_ context.Context, p *SocialProvider, tok *oauth2.Token) (*SocialIdentity, error) {
			return identityOfIDToken(p, tok, "https://accounts.google.com", "accounts.google.com")
		},
	}
}

// GitHubProvider - an OAuth App of https://github.com/settings/developers
func GitHubProvider(clientID, clientSecret string) *SocialProvider {
	return &SocialProvider{
		Name:  "github",
		Title: "GitHub",
		Config: oauth2.Config{
			ClientID:     clientID,
			ClientSecret: clientSecret,
			Endpoint:     endpoints.GitHub,
			Scopes:       []string{"read:user", "user:email"},
		},
		PKCE:     true,
		identity: githubIdentity,
	}
}

// MetaProvider - a Facebook Login app of https://developers.facebook.com/apps.
// Meta does not say whether the e-mail it returns is verified, so a Meta
// sign-in gets its own account ("meta:{id}") unless trustEmail is set.
func MetaProvider(clientID, clientSecret string, trustEmail bool) *SocialProvider {
	return &SocialProvider{
		Name:  "meta",
		Title: "Meta",
		Config: oauth2.Config{
			ClientID:     clientID,
			ClientSecret: clientSecret,
			Endpoint:     endpoints.Facebook,
			Scopes:       []string{"email", "public_profile"},
		},
		identity: func(ctx context.Context, p *SocialProvider, tok *oauth2.Token) (*SocialIdentity, error) {
			var me struct {
				ID    string `json:"id"`
				Name  string `json:"name"`
				Email string `json:"email"`
			}
			err := getJSON(ctx, p, tok, "https://graph.facebook.com/v21.0/me?fields=id,name,email", &me)
			if err != nil {
				return nil, err
			}

			return &SocialIdentity{Subject: me.ID, Email: me.Email, EmailVerified: trustEmail, Name: me.Name}, nil
		},
	}
}

// AppleProvider - Sign in with Apple for the web. clientID is the Services ID,
// teamID - the Apple developer team, keyID and privateKeyPEM - a key with
// "Sign in with Apple" enabled (the .p8 file). Apple has no fixed client
// secret: every code exchange signs a short-lived ES256 JWT with that key.
func AppleProvider(clientID, teamID, keyID string, privateKeyPEM []byte) (*SocialProvider, error) {
	key, err := parseES256Key(privateKeyPEM)
	if err != nil {
		return nil, errors.Wrap(err, "apple private key")
	}

	return &SocialProvider{
		Name:  "apple",
		Title: "Apple",
		Config: oauth2.Config{
			ClientID: clientID,
			Endpoint: oauth2.Endpoint{
				AuthURL:   "https://appleid.apple.com/auth/authorize",
				TokenURL:  "https://appleid.apple.com/auth/token",
				AuthStyle: oauth2.AuthStyleInParams,
			},
			Scopes: []string{"name", "email"},
		},
		FormPost:    true,
		AuthOptions: []oauth2.AuthCodeOption{oauth2.SetAuthURLParam("response_mode", "form_post")},
		secret: func() (string, error) {
			now := time.Now()
			return signES256(key, map[string]any{"alg": "ES256", "kid": keyID}, map[string]any{
				"iss": teamID,
				"iat": now.Unix(),
				"exp": now.Add(5 * time.Minute).Unix(),
				"aud": "https://appleid.apple.com",
				"sub": clientID,
			})
		},
		identity: func(_ context.Context, p *SocialProvider, tok *oauth2.Token) (*SocialIdentity, error) {
			return identityOfIDToken(p, tok, "https://appleid.apple.com")
		},
	}, nil
}

// SocialFromEnv builds the providers whose credentials are set in the
// environment, skipping (and reporting in the error) a broken one:
//
//	GOOGLE_CLIENT_ID, GOOGLE_CLIENT_SECRET
//	GITHUB_CLIENT_ID, GITHUB_CLIENT_SECRET
//	META_CLIENT_ID, META_CLIENT_SECRET, META_TRUST_EMAIL=true
//	APPLE_CLIENT_ID (Services ID), APPLE_TEAM_ID, APPLE_KEY_ID,
//	APPLE_PRIVATE_KEY (the .p8 text) or APPLE_PRIVATE_KEY_FILE
//	SOCIAL_BASE_URL - optional, e.g. https://example.com, when the server
//	                  sits behind a proxy that hides the public scheme/host
func SocialFromEnv() (*SocialAuth, error) {
	var (
		providers []*SocialProvider
		errs      []string
	)
	pair := func(prefix string) (string, string, bool) {
		id, secret := os.Getenv(prefix+"_CLIENT_ID"), os.Getenv(prefix+"_CLIENT_SECRET")
		if id == "" && secret == "" {
			return "", "", false
		}
		if id == "" || secret == "" {
			errs = append(errs, prefix+": both _CLIENT_ID and _CLIENT_SECRET are needed")
			return "", "", false
		}
		return id, secret, true
	}

	if id, secret, ok := pair("GOOGLE"); ok {
		providers = append(providers, GoogleProvider(id, secret))
	}

	if id := os.Getenv("APPLE_CLIENT_ID"); id > "" {
		key := []byte(os.Getenv("APPLE_PRIVATE_KEY"))
		if f := os.Getenv("APPLE_PRIVATE_KEY_FILE"); len(key) == 0 && f > "" {
			b, err := os.ReadFile(f)
			if err != nil {
				errs = append(errs, "APPLE_PRIVATE_KEY_FILE: "+err.Error())
			}
			key = b
		}
		if len(key) > 0 {
			p, err := AppleProvider(id, os.Getenv("APPLE_TEAM_ID"), os.Getenv("APPLE_KEY_ID"), key)
			if err != nil {
				errs = append(errs, "APPLE: "+err.Error())
			} else {
				providers = append(providers, p)
			}
		} else {
			errs = append(errs, "APPLE: APPLE_PRIVATE_KEY or APPLE_PRIVATE_KEY_FILE is needed")
		}
	}

	if id, secret, ok := pair("GITHUB"); ok {
		providers = append(providers, GitHubProvider(id, secret))
	}

	if id, secret, ok := pair("META"); ok {
		trust, _ := strconv.ParseBool(os.Getenv("META_TRUST_EMAIL"))
		providers = append(providers, MetaProvider(id, secret, trust))
	}

	s := NewSocialAuth(providers...)
	s.BaseURL = strings.TrimSuffix(os.Getenv("SOCIAL_BASE_URL"), "/")
	if len(errs) > 0 {
		return s, errors.New("social sign-in: " + strings.Join(errs, "; "))
	}

	return s, nil
}

// SocialAuth holds the providers of a project and the started sign-ins
type SocialAuth struct {
	// BaseURL ("https://example.com") is the public origin of redirect URIs;
	// empty - taken from each request
	BaseURL   string
	providers map[string]*SocialProvider
	order     []string
	lock      sync.Mutex
	states    map[string]*SocialSession
}

// SocialSession is one started sign-in, between Begin and Finish
type SocialSession struct {
	State    string
	Provider string
	ReturnTo string // a local path to come back to
	Popup    bool   // started in a popup window
	verifier string
	expires  time.Time
}

// SocialProviderInfo describes a button of the sign-in form
type SocialProviderInfo struct {
	Name, Title string
}

// NewSocialAuth - providers in the order of the buttons
func NewSocialAuth(providers ...*SocialProvider) *SocialAuth {
	s := &SocialAuth{
		providers: make(map[string]*SocialProvider, len(providers)),
		states:    make(map[string]*SocialSession),
	}
	for _, p := range providers {
		if p == nil {
			continue
		}
		if _, ok := s.providers[p.Name]; !ok {
			s.order = append(s.order, p.Name)
		}
		s.providers[p.Name] = p
	}

	return s
}

// Providers of the buttons, in order; nil-safe
func (s *SocialAuth) Providers() []SocialProviderInfo {
	if s == nil {
		return nil
	}
	res := make([]SocialProviderInfo, 0, len(s.order))
	for _, name := range s.order {
		res = append(res, SocialProviderInfo{Name: name, Title: s.providers[name].Title})
	}

	return res
}

// Provider by name
func (s *SocialAuth) Provider(name string) (*SocialProvider, bool) {
	if s == nil {
		return nil, false
	}
	p, ok := s.providers[name]
	return p, ok
}

// Begin starts a sign-in: returns the provider URL to send the browser to
// and the state to put into SocialStateCookie. redirectURL is the absolute
// callback URL (origin + provider.CallbackPath()).
func (s *SocialAuth) Begin(provider, redirectURL, returnTo string, popup bool) (authURL, state string, err error) {
	p, ok := s.Provider(provider)
	if !ok {
		return "", "", ErrSocialUnknownProvider
	}

	state, err = generateRandomString(32)
	if err != nil {
		return "", "", err
	}

	sess := &SocialSession{
		State:    state,
		Provider: provider,
		ReturnTo: safeReturnTo(returnTo),
		Popup:    popup,
		expires:  time.Now().Add(SocialStateTTL),
	}
	cfg := p.Config
	cfg.RedirectURL = redirectURL
	opts := append([]oauth2.AuthCodeOption{}, p.AuthOptions...)
	if p.PKCE {
		sess.verifier = oauth2.GenerateVerifier()
		opts = append(opts, oauth2.S256ChallengeOption(sess.verifier))
	}

	s.lock.Lock()
	now := time.Now()
	for k, v := range s.states {
		if now.After(v.expires) {
			delete(s.states, k)
		}
	}
	s.states[state] = sess
	s.lock.Unlock()

	return cfg.AuthCodeURL(state, opts...), state, nil
}

// TakeSession returns (and forgets) the sign-in of state, checking it came
// back to the browser that started it (cookieState) and for the same provider
func (s *SocialAuth) TakeSession(provider, state, cookieState string) (*SocialSession, error) {
	if s == nil || state == "" || state != cookieState {
		return nil, ErrSocialState
	}

	s.lock.Lock()
	sess, ok := s.states[state]
	delete(s.states, state)
	s.lock.Unlock()

	if !ok || sess.Provider != provider || time.Now().After(sess.expires) {
		return nil, ErrSocialState
	}

	return sess, nil
}

// Exchange trades the code for a token and reads who signed in
func (s *SocialAuth) Exchange(ctx context.Context, sess *SocialSession, code, redirectURL string) (*SocialIdentity, error) {
	p, ok := s.Provider(sess.Provider)
	if !ok {
		return nil, ErrSocialUnknownProvider
	}
	if code == "" {
		return nil, errors.New("social: the provider returned no code")
	}

	cfg := p.Config
	cfg.RedirectURL = redirectURL
	if p.secret != nil {
		secret, err := p.secret()
		if err != nil {
			return nil, err
		}
		cfg.ClientSecret = secret
	}
	var opts []oauth2.AuthCodeOption
	if sess.verifier > "" {
		opts = append(opts, oauth2.VerifierOption(sess.verifier))
	}

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tok, err := cfg.Exchange(ctx, code, opts...)
	if err != nil {
		return nil, errors.Wrap(err, p.Name+" code exchange")
	}

	id, err := p.identity(ctx, p, tok)
	if err != nil {
		return nil, errors.Wrap(err, p.Name+" profile")
	}
	if id.Subject == "" {
		return nil, ErrSocialNoIdentity
	}
	id.Provider = p.Name

	return id, nil
}

// SocialLogin finds or creates the account of id through the app-wide auth
// manager and returns the login response (with the Bearer token) - the same
// shape a passkey login answers with. A manager that only issues tokens
// (*AuthBearer, *OAuth2) gets a bare *SimpleTokenData for the login.
func SocialLogin(manager any, id *SocialIdentity) (any, error) {
	login := id.Login()
	switch m := manager.(type) {
	case SocialAccounts:
		user, err := m.FindOrCreateByLogin(login)
		if err != nil {
			return nil, err
		}
		data, err := user.NewToken()
		if err != nil {
			return nil, err
		}
		token, err := m.NewToken(data)
		if err != nil {
			return nil, err
		}
		if wt, ok := data.(tokenWithSetter); ok {
			wt.WithToken(token)
		}
		if res := user.LoginResponse(); res != nil {
			return res, nil
		}
		return nil, ErrPasskeyEmptyResponse

	case TokenIssuer:
		name := id.Name
		if name == "" {
			name = login
		}
		data := NewSimpleTokenData(login, name, "en", -1, false, time.Now().Add(tokenExpires))
		data.Creds = nil // no passkey behind a social sign-in
		token, err := m.NewToken(data)
		if err != nil {
			return nil, err
		}
		return data.WithToken(token), nil

	default:
		return nil, ErrSocialNoAccounts
	}
}

// safeReturnTo keeps only a local path, so the sign-in can't be used to
// send someone to another site
func safeReturnTo(s string) string {
	if !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.ContainsAny(s, "\\\r\n") {
		return "/"
	}

	return s
}

// identityOfIDToken reads the OpenID Connect id_token of the token response.
// The token came straight from the provider's token endpoint over TLS, so
// its signature need not be checked again (OpenID Connect Core 3.1.3.7);
// issuer, audience and expiry still are.
func identityOfIDToken(p *SocialProvider, tok *oauth2.Token, issuers ...string) (*SocialIdentity, error) {
	raw, _ := tok.Extra("id_token").(string)
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return nil, errors.New("no id_token in the token response")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.Wrap(err, "id_token")
	}

	var claims struct {
		Iss           string          `json:"iss"`
		Aud           json.RawMessage `json:"aud"`
		Exp           int64           `json:"exp"`
		Sub           string          `json:"sub"`
		Email         string          `json:"email"`
		EmailVerified json.RawMessage `json:"email_verified"` // Apple sends "true" as a string
		Name          string          `json:"name"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, errors.Wrap(err, "id_token claims")
	}

	issOK := false
	for _, iss := range issuers {
		issOK = issOK || claims.Iss == iss
	}
	if !issOK {
		return nil, errors.Errorf("id_token issuer %q", claims.Iss)
	}
	if !audienceHas(claims.Aud, p.ClientID) {
		return nil, errors.New("id_token is for another client")
	}
	if claims.Exp > 0 && time.Now().After(time.Unix(claims.Exp, 0).Add(time.Minute)) {
		return nil, errors.New("id_token expired")
	}

	verified := strings.Trim(string(claims.EmailVerified), `"`) == "true"

	return &SocialIdentity{Subject: claims.Sub, Email: claims.Email, EmailVerified: verified, Name: claims.Name}, nil
}

func audienceHas(raw json.RawMessage, clientID string) bool {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return one == clientID
	}
	var many []string
	if json.Unmarshal(raw, &many) == nil {
		for _, a := range many {
			if a == clientID {
				return true
			}
		}
	}

	return false
}

func githubIdentity(ctx context.Context, p *SocialProvider, tok *oauth2.Token) (*SocialIdentity, error) {
	var user struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Name  string `json:"name"`
	}
	if err := getJSON(ctx, p, tok, "https://api.github.com/user", &user); err != nil {
		return nil, err
	}

	id := &SocialIdentity{Name: user.Name}
	if user.ID > 0 {
		id.Subject = strconv.FormatInt(user.ID, 10)
	}
	if id.Name == "" {
		id.Name = user.Login
	}

	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := getJSON(ctx, p, tok, "https://api.github.com/user/emails", &emails); err != nil {
		return nil, err
	}
	for _, e := range emails {
		if e.Primary && e.Verified {
			id.Email, id.EmailVerified = e.Email, true
			break
		}
	}

	return id, nil
}

func getJSON(ctx context.Context, p *SocialProvider, tok *oauth2.Token, url string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := p.Client(ctx, tok).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d %s", url, resp.StatusCode, strings.TrimSpace(string(body)))
	}

	return json.Unmarshal(body, dst)
}

func parseES256Key(pemBytes []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("not a PEM key")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		if ec, errEC := x509.ParseECPrivateKey(block.Bytes); errEC == nil {
			return ec, nil
		}
		return nil, err
	}
	key, ok := k.(*ecdsa.PrivateKey)
	if !ok || key.Curve.Params().BitSize != 256 {
		return nil, errors.New("need a P-256 (ES256) key")
	}

	return key, nil
}

// signES256 makes a compact JWS (RFC 7515) signed with ES256
func signES256(key *ecdsa.PrivateKey, header, claims map[string]any) (string, error) {
	h, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	c, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}

	enc := base64.RawURLEncoding
	signing := enc.EncodeToString(h) + "." + enc.EncodeToString(c)
	sum := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, key, sum[:])
	if err != nil {
		return "", err
	}

	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])

	return signing + "." + enc.EncodeToString(sig), nil
}
