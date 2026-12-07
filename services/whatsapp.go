/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package services

// The service "whatsapp": the WhatsApp Business Cloud API of Meta.
//
//	WHATSAPP_TOKEN      the access token (a system user of Meta Business); without it the service does not start
//	WHATSAPP_PHONE_ID   the id of the phone number of the business (not the number itself)
//
// A business writes first only by an approved message template (Meta Business
// Manager -> WhatsApp -> Message templates): Send takes a WhatsAppMessage with
// the name of the template, its language and the values of its {{1}}, {{2}}...

import (
	"context"
	"os"
	"strings"

	"github.com/pkg/errors"
	"github.com/valyala/fasthttp"

	"github.com/ruslanBik4/logs"
)

// WHATSAPP is the name of the service
const WHATSAPP = "whatsapp"

// the variables of the environment of the service
const (
	WHATSAPP_TOKEN    = "WHATSAPP_TOKEN"
	WHATSAPP_PHONE_ID = "WHATSAPP_PHONE_ID"
)

// WhatsAppMessage is a template message to a phone number (digits with the
// country code: 380501234567; "+", spaces, brackets and dashes are removed)
type WhatsAppMessage struct {
	To       string
	Template string   // the name of an approved template
	Lang     string   // its language: uk, en, ru (default en)
	Params   []string // the values of {{1}}, {{2}}... of its body
}

type whatsAppService struct {
	state serviceState
	api   string
	token string
	phone string
}

var whatsAppServ = &whatsAppService{api: "https://graph.facebook.com/v21.0"}

func (w *whatsAppService) Init(ctx context.Context) error {
	w.state.set(STATUS_PREPARING)
	w.token = strings.TrimSpace(os.Getenv(WHATSAPP_TOKEN))
	w.phone = strings.TrimSpace(os.Getenv(WHATSAPP_PHONE_ID))
	if w.token == "" || w.phone == "" {
		w.state.set(STATUS_ERROR)
		return errors.Errorf("%s and %s must be set", WHATSAPP_TOKEN, WHATSAPP_PHONE_ID)
	}
	var info struct {
		DisplayPhoneNumber string `json:"display_phone_number"`
	}
	if err := callJSON(ctx, fasthttp.MethodGet, w.api+"/"+w.phone, w.header(), nil, &info, botCallTimeout); err != nil {
		w.state.set(STATUS_ERROR)
		return errors.Wrap(err, "whatsapp phone number")
	}
	w.state.set(STATUS_READY)
	logs.StatusLog("whatsapp: the number %s is ready", info.DisplayPhoneNumber)
	return nil
}

func (w *whatsAppService) header() map[string]string {
	return map[string]string{"Authorization": "Bearer " + w.token}
}

// WhatsAppNumber: the digits of a phone number for the API; a Ukrainian
// number without the country code (0XX XXX XX XX) gets 38. "" - not a number.
func WhatsAppNumber(phone string) string {
	var b strings.Builder
	for _, r := range phone {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case strings.ContainsRune("+ ()-.", r):
		default:
			return ""
		}
	}
	n := b.String()
	if len(n) == 10 && n[0] == '0' {
		n = "38" + n
	}
	if len(n) < 10 || len(n) > 15 {
		return ""
	}
	return n
}

func (w *whatsAppService) Send(ctx context.Context, messages ...any) error {
	if len(messages) == 0 {
		return &ErrServiceNotEnoughParameter{Name: WHATSAPP}
	}
	for _, m := range messages {
		var msg *WhatsAppMessage
		switch t := m.(type) {
		case WhatsAppMessage:
			msg = &t
		case *WhatsAppMessage:
			msg = t
		default:
			return &ErrServiceNotCorrectParamType{Name: WHATSAPP}
		}
		if err := w.send(ctx, msg); err != nil {
			return err
		}
	}
	return nil
}

func (w *whatsAppService) send(ctx context.Context, m *WhatsAppMessage) error {
	if m == nil || m.Template == "" {
		return &ErrServiceNotEnoughParameter{Name: "whatsapp template"}
	}
	to := WhatsAppNumber(m.To)
	if to == "" {
		return errors.Errorf("whatsapp: '%s' is not a phone number", m.To)
	}
	lang := m.Lang
	if lang == "" {
		lang = "en"
	}
	template := map[string]any{"name": m.Template, "language": map[string]string{"code": lang}}
	if len(m.Params) > 0 {
		params := make([]map[string]string, len(m.Params))
		for i, p := range m.Params {
			params[i] = map[string]string{"type": "text", "text": p}
		}
		template["components"] = []map[string]any{{"type": "body", "parameters": params}}
	}
	return callJSON(ctx, fasthttp.MethodPost, w.api+"/"+w.phone+"/messages", w.header(), map[string]any{
		"messaging_product": "whatsapp",
		"to":                to,
		"type":              "template",
		"template":          template,
	}, nil, botCallTimeout)
}

func (w *whatsAppService) Get(ctx context.Context, messages ...any) (any, error) { return nil, nil }

func (w *whatsAppService) Connect(in <-chan any) (chan any, error) { return nil, nil }

func (w *whatsAppService) Close(out chan<- any) error { return nil }

func (w *whatsAppService) Status() string { return w.state.get() }

func init() {
	AddService(WHATSAPP, whatsAppServ)
}
