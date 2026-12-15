/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package httpGo

import (
	"github.com/valyala/fasthttp"

	"github.com/ruslanBik4/gotools"
	"github.com/ruslanBik4/logs"

	. "github.com/ruslanBik4/httpgo/apis"
	"github.com/ruslanBik4/httpgo/auth"
	"github.com/ruslanBik4/httpgo/views"
)

// Social sign-in endpoints (see auth/social.go). Like /webauthn/* they are
// standard equipment of every server: a project without a *auth.SocialAuth
// under auth.SocialAuthKey in its CtxApis gets ErrRouteForbidden from them.

func socialAuthOf(ctx *fasthttp.RequestCtx) (*auth.SocialAuth, error) {
	s, ok := ctx.UserValue(auth.SocialAuthKey).(*auth.SocialAuth)
	if !ok || s == nil {
		return nil, ErrRouteForbidden
	}

	return s, nil
}

// socialProviderOf - the provider named by the last path segment
func socialProviderOf(ctx *fasthttp.RequestCtx, s *auth.SocialAuth) (*auth.SocialProvider, error) {
	name, _ := ctx.UserValue(ChildRoutePath).(string)
	p, ok := s.Provider(name)
	if !ok {
		return nil, ErrNotFoundPage
	}

	return p, nil
}

// socialRedirectURL is the absolute callback URL of p: SocialAuth.BaseURL, or
// the origin the browser used (X-Forwarded-Proto/-Host first, for a server
// behind a proxy). It must match a redirect URI registered at the provider.
func socialRedirectURL(ctx *fasthttp.RequestCtx, s *auth.SocialAuth, p *auth.SocialProvider) string {
	if s.BaseURL > "" {
		return s.BaseURL + p.CallbackPath()
	}

	scheme := "http"
	if ctx.IsTLS() {
		scheme = "https"
	}
	if v := ctx.Request.Header.Peek("X-Forwarded-Proto"); len(v) > 0 {
		scheme = string(v)
	}
	host := string(ctx.Host())
	if v := ctx.Request.Header.Peek("X-Forwarded-Host"); len(v) > 0 {
		host = string(v)
	}

	return scheme + "://" + host + p.CallbackPath()
}

// setSocialStateCookie: SameSite=None, because Apple's answer is a
// cross-site POST that a Lax cookie would not come back with
func setSocialStateCookie(ctx *fasthttp.RequestCtx, state string) {
	c := fasthttp.AcquireCookie()
	defer fasthttp.ReleaseCookie(c)
	c.SetKey(auth.SocialStateCookie)
	c.SetValue(state)
	c.SetPath("/oauth/")
	c.SetHTTPOnly(true)
	c.SetSecure(true)
	c.SetSameSite(fasthttp.CookieSameSiteNoneMode)
	c.SetMaxAge(int(auth.SocialStateTTL.Seconds()))
	ctx.Response.Header.SetCookie(c)
}

// handleSocialBegin -> GET /oauth/begin/{provider}?popup=1&return=/path
func handleSocialBegin(ctx *fasthttp.RequestCtx) (any, error) {
	s, err := socialAuthOf(ctx)
	if err != nil {
		return nil, err
	}
	p, err := socialProviderOf(ctx, s)
	if err != nil {
		return nil, err
	}

	args := ctx.QueryArgs()
	authURL, state, err := s.Begin(p.Name,
		socialRedirectURL(ctx, s, p),
		string(args.Peek("return")),
		string(args.Peek("popup")) == "1")
	if err != nil {
		logs.ErrorLog(err, "social begin", p.Name)
		return nil, err
	}

	setSocialStateCookie(ctx, state)
	ctx.Response.Header.Set("Cache-Control", "no-store")
	ctx.Redirect(authURL, fasthttp.StatusFound)

	return nil, nil
}

// handleSocialCallback -> GET /oauth/callback/{provider} and
// POST /oauth/post_callback/{provider} (Apple). Always answers with the
// small page of auth.WriteSocialResult - errors included - because it is
// a browser window, not an API call.
func handleSocialCallback(ctx *fasthttp.RequestCtx) (any, error) {
	s, err := socialAuthOf(ctx)
	if err != nil {
		return nil, err
	}
	p, err := socialProviderOf(ctx, s)
	if err != nil {
		return nil, err
	}

	args := ctx.QueryArgs()
	if ctx.IsPost() {
		args = ctx.PostArgs()
	}
	state := string(args.Peek("state"))
	cookieState := cookieValue(ctx, auth.SocialStateCookie)
	ctx.Response.Header.DelClientCookie(auth.SocialStateCookie)

	views.WriteHeadersHTML(ctx)
	ctx.Response.Header.Set("Cache-Control", "no-store")

	sess, err := s.TakeSession(p.Name, state, cookieState)
	if err != nil {
		auth.WriteSocialResult(ctx, nil, nil, err.Error())
		return nil, nil
	}

	if e := args.Peek("error"); len(e) > 0 {
		msg := gotools.BytesToString(e)
		if d := args.Peek("error_description"); len(d) > 0 {
			msg += ": " + string(d)
		}
		auth.WriteSocialResult(ctx, sess, nil, msg)
		return nil, nil
	}

	id, err := s.Exchange(ctx, sess, string(args.Peek("code")), socialRedirectURL(ctx, s, p))
	if err != nil {
		logs.ErrorLog(err, "social sign-in", p.Name)
		auth.WriteSocialResult(ctx, sess, nil, "не вдалося підтвердити вхід через "+p.Title)
		return nil, nil
	}

	manager, _ := auth.GetAuthManager(ctx)
	data, err := auth.SocialLogin(manager, id)
	if err != nil {
		logs.ErrorLog(err, "social account", p.Name, id.Login())
		auth.WriteSocialResult(ctx, sess, nil, "не вдалося відкрити акаунт")
		return nil, nil
	}

	logs.StatusLog("social sign-in", p.Name, id.Login())
	auth.WriteSocialResult(ctx, sess, data, "")

	return nil, nil
}

// socialRoutes are added to createAdminRoutes
func socialRoutes() ApiRoutes {
	return ApiRoutes{
		"/oauth/begin/": {
			Desc: "begin a social sign-in: /oauth/begin/{google|apple|github|meta}?popup=1&return=/path",
			Fnc:  handleSocialBegin,
		},
		"/oauth/callback/": {
			Desc: "social sign-in: the provider returns here (redirect URI /oauth/callback/{provider})",
			Fnc:  handleSocialCallback,
		},
		"/oauth/post_callback/": {
			Desc:   "social sign-in answered by POST (Sign in with Apple, response_mode=form_post)",
			Fnc:    handleSocialCallback,
			Method: POST,
		},
	}
}
