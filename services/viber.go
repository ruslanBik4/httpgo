/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package services

// The service "viber": a bot of the Viber REST API.
//
//	VIBER_AUTH_TOKEN    the token of the bot (partners.viber.com); without it the service does not start
//	VIBER_BOT_URI       the URI of the bot (viber://pa?chatURI=<it>): for ViberLink
//	VIBER_BOT_NAME      the name of the sender of the messages (default: the name of the bot)
//	VIBER_WEBHOOK_URL   the public https address of HandleViberWebhook: set at the start
//
// Viber has no polling: its events come to the webhook - the program gives
// the route of HandleViberWebhook (POST, the address of VIBER_WEBHOOK_URL).
// A user who opens ViberLink starts a conversation with the context:
// OnViberStart answers it with the welcome message; the texts of subscribed
// users go to OnViberText. Send takes a ViberMessage (to a subscribed user).

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/pkg/errors"
	"github.com/valyala/fasthttp"

	"github.com/ruslanBik4/logs"
)

// VIBER is the name of the service
const VIBER = "viber"

// the variables of the environment of the service
const (
	VIBER_AUTH_TOKEN  = "VIBER_AUTH_TOKEN"
	VIBER_BOT_URI     = "VIBER_BOT_URI"
	VIBER_BOT_NAME    = "VIBER_BOT_NAME"
	VIBER_WEBHOOK_URL = "VIBER_WEBHOOK_URL"
)

// ViberMessage is a text to a user of Viber (the id from ViberUser)
type ViberMessage struct {
	To   string
	Text string
}

// ViberUser is who wrote to the bot
type ViberUser struct {
	ID       string
	Name     string
	Language string
}

// ViberHandler answers a user: the text of the answer ("" - no answer)
type ViberHandler func(ctx context.Context, user ViberUser, text string) string

type viberService struct {
	state   serviceState
	api     string
	mu      sync.RWMutex
	token   string
	name    string // the sender of the messages
	uri     string
	onStart ViberHandler
	onText  ViberHandler
}

var viberServ = &viberService{api: "https://chatapi.viber.com/pa"}

// OnViberStart sets the welcome message of a conversation started by ViberLink: text is its context
func OnViberStart(h ViberHandler) {
	viberServ.mu.Lock()
	viberServ.onStart = h
	viberServ.mu.Unlock()
}

// OnViberText sets the answer to the messages of users
func OnViberText(h ViberHandler) {
	viberServ.mu.Lock()
	viberServ.onText = h
	viberServ.mu.Unlock()
}

// ViberLink opens the chat with the bot, the conversation gets the context
// (up to 512 characters); "" until the service is ready
func ViberLink(context string) string {
	viberServ.mu.RLock()
	defer viberServ.mu.RUnlock()
	if viberServ.uri == "" || viberServ.state.get() != STATUS_READY {
		return ""
	}
	link := "viber://pa?chatURI=" + url.QueryEscape(viberServ.uri)
	if context != "" {
		link += "&context=" + url.QueryEscape(context)
	}
	return link
}

func (v *viberService) Init(ctx context.Context) error {
	v.state.set(STATUS_PREPARING)
	token := strings.TrimSpace(os.Getenv(VIBER_AUTH_TOKEN))
	if token == "" {
		v.state.set(STATUS_ERROR)
		return errors.Errorf("%s is not set", VIBER_AUTH_TOKEN)
	}
	var info struct {
		Status        int    `json:"status"`
		StatusMessage string `json:"status_message"`
		Name          string `json:"name"`
		URI           string `json:"uri"`
	}
	if err := callJSON(ctx, fasthttp.MethodPost, v.api+"/get_account_info", v.header(token), map[string]any{}, &info, botCallTimeout); err != nil {
		v.state.set(STATUS_ERROR)
		return errors.Wrap(err, "viber get_account_info")
	}
	if info.Status != 0 {
		v.state.set(STATUS_ERROR)
		return errors.Errorf("viber get_account_info: %s", info.StatusMessage)
	}

	v.mu.Lock()
	v.token = token
	v.name = strings.TrimSpace(os.Getenv(VIBER_BOT_NAME))
	if v.name == "" {
		v.name = info.Name
	}
	v.uri = strings.TrimSpace(os.Getenv(VIBER_BOT_URI))
	if v.uri == "" {
		v.uri = info.URI
	}
	v.mu.Unlock()
	// ready before set_webhook: Viber checks the webhook at once
	v.state.set(STATUS_READY)

	if hook := strings.TrimSpace(os.Getenv(VIBER_WEBHOOK_URL)); hook != "" {
		var answer struct {
			Status        int    `json:"status"`
			StatusMessage string `json:"status_message"`
		}
		err := callJSON(ctx, fasthttp.MethodPost, v.api+"/set_webhook", v.header(token), map[string]any{
			"url":         hook,
			"event_types": []string{"conversation_started", "subscribed", "unsubscribed", "message"},
			"send_name":   true,
		}, &answer, botCallTimeout)
		if err == nil && answer.Status != 0 {
			err = errors.New(answer.StatusMessage)
		}
		if err != nil {
			logs.ErrorLog(err, "viber set_webhook", hook)
		}
	} else {
		logs.StatusLog("viber: %s is not set - the webhook of the bot is not changed", VIBER_WEBHOOK_URL)
	}
	logs.StatusLog("viber: the bot %s is ready", v.name)
	return nil
}

func (v *viberService) header(token string) map[string]string {
	return map[string]string{"X-Viber-Auth-Token": token}
}

// viberEvent is the part of a callback the service reads
type viberEvent struct {
	Event   string `json:"event"`
	Context string `json:"context"`
	User    *struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Language string `json:"language"`
	} `json:"user"`
	Sender *struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Language string `json:"language"`
	} `json:"sender"`
	Message *struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"message"`
}

// HandleViberWebhook is the handler of the callbacks of Viber (the route of
// VIBER_WEBHOOK_URL, POST): it checks the signature, answers a started
// conversation with the welcome message (OnViberStart) and the texts of users (OnViberText)
func HandleViberWebhook(ctx *fasthttp.RequestCtx) (any, error) {
	v := viberServ
	v.mu.RLock()
	token, name := v.token, v.name
	v.mu.RUnlock()
	body := ctx.PostBody()
	if token == "" || !viberSigned(body, string(ctx.Request.Header.Peek("X-Viber-Content-Signature")), token) {
		ctx.SetStatusCode(fasthttp.StatusForbidden)
		return nil, nil
	}
	var ev viberEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		ctx.SetStatusCode(fasthttp.StatusBadRequest)
		return nil, nil
	}

	switch ev.Event {
	case "conversation_started":
		v.mu.RLock()
		h := v.onStart
		v.mu.RUnlock()
		if h == nil || ev.User == nil {
			return nil, nil
		}
		if text := h(ctx, ViberUser{ID: ev.User.ID, Name: ev.User.Name, Language: ev.User.Language}, ev.Context); text != "" {
			// the welcome message: the answer of the callback itself
			return map[string]any{"sender": map[string]string{"name": name}, "type": "text", "text": text}, nil
		}
	case "message":
		v.mu.RLock()
		h := v.onText
		v.mu.RUnlock()
		if h == nil || ev.Sender == nil || ev.Message == nil || ev.Message.Type != "text" {
			return nil, nil
		}
		user := ViberUser{ID: ev.Sender.ID, Name: ev.Sender.Name, Language: ev.Sender.Language}
		if text := h(ctx, user, ev.Message.Text); text != "" {
			go func() {
				if err := v.send(context.Background(), &ViberMessage{To: user.ID, Text: text}); err != nil {
					logs.ErrorLog(err, "viber reply", user.ID)
				}
			}()
		}
	}
	return nil, nil
}

// viberSigned: X-Viber-Content-Signature is HMAC-SHA256 of the body by the token
func viberSigned(body []byte, signature, token string) bool {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write(body)
	want := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(want), []byte(strings.ToLower(signature)))
}

func (v *viberService) Send(ctx context.Context, messages ...any) error {
	if len(messages) == 0 {
		return &ErrServiceNotEnoughParameter{Name: VIBER}
	}
	for _, m := range messages {
		var msg *ViberMessage
		switch t := m.(type) {
		case ViberMessage:
			msg = &t
		case *ViberMessage:
			msg = t
		default:
			return &ErrServiceNotCorrectParamType{Name: VIBER}
		}
		if err := v.send(ctx, msg); err != nil {
			return err
		}
	}
	return nil
}

func (v *viberService) send(ctx context.Context, m *ViberMessage) error {
	if m == nil || m.To == "" || m.Text == "" {
		return &ErrServiceNotEnoughParameter{Name: "viber receiver and text"}
	}
	v.mu.RLock()
	token, name := v.token, v.name
	v.mu.RUnlock()
	var answer struct {
		Status        int    `json:"status"`
		StatusMessage string `json:"status_message"`
	}
	err := callJSON(ctx, fasthttp.MethodPost, v.api+"/send_message", v.header(token), map[string]any{
		"receiver": m.To,
		"type":     "text",
		"sender":   map[string]string{"name": name},
		"text":     m.Text,
	}, &answer, botCallTimeout)
	if err == nil && answer.Status != 0 {
		err = errors.Errorf("viber send_message: %s", answer.StatusMessage)
	}
	return err
}

func (v *viberService) Get(ctx context.Context, messages ...any) (any, error) {
	return ViberLink(""), nil
}

func (v *viberService) Connect(in <-chan any) (chan any, error) { return nil, nil }

func (v *viberService) Close(out chan<- any) error { return nil }

func (v *viberService) Status() string { return v.state.get() }

func init() {
	AddService(VIBER, viberServ)
}
