/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package services

// The services of the messengers: telegram (telegram.go), viber (viber.go),
// whatsapp (whatsapp.go). Each is set by the environment and started only
// when the program asks for it (InitServices(ctx, "telegram", ...)): a service
// without its settings fails to start, the others work on.
//
// They answer users who wrote first - a bot can't start a chat on Telegram or
// Viber - so a site gives the user a link to the bot (TelegramLink, ViberLink)
// with a code; the bot gets the code (OnTelegramStart, OnViberStart) and
// answers. WhatsApp sends an approved template to a phone number.

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pkg/errors"
	"github.com/valyala/fasthttp"
)

// botClient calls the APIs of the messengers; the long polling of Telegram
// waits up to telegramPollTimeout for an answer
var botClient = &fasthttp.Client{
	Name:                "httpgo",
	ReadTimeout:         telegramPollTimeout + 20*time.Second,
	WriteTimeout:        30 * time.Second,
	MaxIdleConnDuration: time.Minute,
}

// botCallTimeout limits one call of an API (the long polling has its own)
const botCallTimeout = 30 * time.Second

// serviceState is the status of a service, read by other goroutines
type serviceState struct {
	v atomic.Value
}

func (s *serviceState) set(status string) { s.v.Store(status) }

func (s *serviceState) get() string {
	if v, ok := s.v.Load().(string); ok {
		return v
	}
	return ""
}

// callJSON sends in (as JSON, nil - no body) by method to url and reads the
// answer into out (when not nil). An answer other than 2xx is an error with its body.
func callJSON(ctx context.Context, method, url string, hdr map[string]string, in, out any, timeout time.Duration) error {
	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	req.Header.SetMethod(method)
	req.SetRequestURI(url)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if in != nil {
		body, err := json.Marshal(in)
		if err != nil {
			return errors.Wrap(err, "marshal")
		}
		req.Header.SetContentType("application/json")
		req.SetBody(body)
	}

	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := botClient.DoDeadline(req, resp, deadline); err != nil {
		return err
	}
	if code := resp.StatusCode(); code < 200 || code > 299 {
		return errors.Errorf("%s: status %d: %s", hideToken(url), code, trimBody(resp.Body()))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(resp.Body(), out); err != nil {
		return errors.Wrapf(err, "%s: %s", hideToken(url), trimBody(resp.Body()))
	}
	return nil
}

// hideToken: the token of Telegram is a part of its URLs - not for the logs
func hideToken(url string) string {
	if i := strings.Index(url, "/bot"); i >= 0 {
		if j := strings.Index(url[i+4:], "/"); j >= 0 {
			return url[:i+4] + "***" + url[i+4+j:]
		}
	}
	return url
}

func trimBody(b []byte) string {
	if len(b) > 300 {
		return string(b[:300]) + "…"
	}
	return string(b)
}
