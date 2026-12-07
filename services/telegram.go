/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package services

// The service "telegram": a bot of the Telegram Bot API.
//
//	TELEGRAM_BOT_TOKEN   the token of the bot (@BotFather); without it the service does not start
//
// The bot reads its updates by long polling (no public address is needed; a
// webhook of the bot is removed at the start). A user who opens TelegramLink
// gets to the bot with /start <payload>: OnTelegramStart answers it; the other
// texts of users go to OnTelegramText. Send takes a TelegramMessage.

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/pkg/errors"
	"github.com/valyala/fasthttp"

	"github.com/ruslanBik4/logs"
)

// TELEGRAM is the name of the service
const TELEGRAM = "telegram"

// TELEGRAM_BOT_TOKEN is the variable of the environment with the token of the bot
const TELEGRAM_BOT_TOKEN = "TELEGRAM_BOT_TOKEN"

// telegramPollTimeout: how long getUpdates waits for an update
const telegramPollTimeout = 50 * time.Second

// TelegramMessage is a message of the bot. ChatID: the id of a chat (a user
// who wrote to the bot, a group) or "@channel". With ButtonURL the message
// gets a button that opens it.
type TelegramMessage struct {
	ChatID     string
	Text       string
	ButtonText string
	ButtonURL  string
}

// TelegramChat is who wrote to the bot
type TelegramChat struct {
	ID        int64
	Username  string // without "@", may be empty
	FirstName string
	Lang      string // the language of the Telegram of the user: uk, en...
}

// Name: @username, else the first name
func (c TelegramChat) Name() string {
	if c.Username != "" {
		return "@" + c.Username
	}
	return c.FirstName
}

// TelegramHandler answers a user: the text of the answer ("" - no answer)
type TelegramHandler func(ctx context.Context, chat TelegramChat, text string) string

type telegramService struct {
	state    serviceState
	api      string // https://api.telegram.org/bot<token>
	mu       sync.RWMutex
	botName  string // the username of the bot, without "@"
	onStart  TelegramHandler
	onText   TelegramHandler
	starting sync.Once
}

var telegramServ = &telegramService{api: "https://api.telegram.org"}

// OnTelegramStart sets the answer to /start <payload> (a TelegramLink opened):
// text is the payload
func OnTelegramStart(h TelegramHandler) {
	telegramServ.mu.Lock()
	telegramServ.onStart = h
	telegramServ.mu.Unlock()
}

// OnTelegramText sets the answer to the other messages of users
func OnTelegramText(h TelegramHandler) {
	telegramServ.mu.Lock()
	telegramServ.onText = h
	telegramServ.mu.Unlock()
}

// TelegramBotName is the username of the bot (without "@"), "" until the service is ready
func TelegramBotName() string {
	telegramServ.mu.RLock()
	defer telegramServ.mu.RUnlock()
	return telegramServ.botName
}

// TelegramLink opens the chat with the bot; the bot gets /start payload
// (payload: up to 64 of A-Z, a-z, 0-9, _ and -). "" until the service is ready.
func TelegramLink(payload string) string {
	name := TelegramBotName()
	if name == "" {
		return ""
	}
	if payload == "" {
		return "https://t.me/" + name
	}
	return "https://t.me/" + name + "?start=" + url.QueryEscape(payload)
}

func (t *telegramService) Init(ctx context.Context) error {
	t.state.set(STATUS_PREPARING)
	token := os.Getenv(TELEGRAM_BOT_TOKEN)
	if token == "" {
		t.state.set(STATUS_ERROR)
		return errors.Errorf("%s is not set", TELEGRAM_BOT_TOKEN)
	}
	base := t.api + "/bot" + token

	var me struct {
		Ok     bool `json:"ok"`
		Result struct {
			Username string `json:"username"`
		} `json:"result"`
	}
	if err := callJSON(ctx, fasthttp.MethodGet, base+"/getMe", nil, nil, &me, botCallTimeout); err != nil || !me.Ok {
		t.state.set(STATUS_ERROR)
		return errors.Wrap(err, "telegram getMe")
	}
	// getUpdates does not work while the bot has a webhook
	if err := callJSON(ctx, fasthttp.MethodPost, base+"/deleteWebhook", nil, nil, nil, botCallTimeout); err != nil {
		logs.ErrorLog(err, "telegram deleteWebhook")
	}

	t.mu.Lock()
	t.botName = me.Result.Username
	t.api = base
	t.mu.Unlock()
	t.starting.Do(func() { go t.poll(context.WithoutCancel(ctx)) })
	t.state.set(STATUS_READY)
	logs.StatusLog("telegram: the bot @%s is ready", me.Result.Username)
	return nil
}

// telegramUpdate is the part of an update the service reads
type telegramUpdate struct {
	UpdateID int64 `json:"update_id"`
	Message  *struct {
		Text string `json:"text"`
		Chat struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
		} `json:"chat"`
		From struct {
			Username     string `json:"username"`
			FirstName    string `json:"first_name"`
			LanguageCode string `json:"language_code"`
			IsBot        bool   `json:"is_bot"`
		} `json:"from"`
	} `json:"message"`
}

// poll reads the updates of the bot while the program runs
func (t *telegramService) poll(ctx context.Context) {
	var offset int64
	for ctx.Err() == nil {
		var answer struct {
			Ok     bool             `json:"ok"`
			Result []telegramUpdate `json:"result"`
		}
		u := fmt.Sprintf("%s/getUpdates?timeout=%d&offset=%d&allowed_updates=%%5B%%22message%%22%%5D",
			t.base(), int(telegramPollTimeout/time.Second), offset)
		if err := callJSON(ctx, fasthttp.MethodGet, u, nil, nil, &answer, telegramPollTimeout+15*time.Second); err != nil {
			logs.DebugLog("telegram getUpdates: %v", err)
			time.Sleep(5 * time.Second)
			continue
		}
		for _, upd := range answer.Result {
			offset = upd.UpdateID + 1
			t.handle(ctx, upd)
		}
	}
}

func (t *telegramService) base() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.api
}

// handle answers a message of a user in a private chat
func (t *telegramService) handle(ctx context.Context, upd telegramUpdate) {
	m := upd.Message
	if m == nil || m.From.IsBot || m.Chat.Type != "private" || m.Text == "" {
		return
	}
	chat := TelegramChat{ID: m.Chat.ID, Username: m.From.Username, FirstName: m.From.FirstName, Lang: m.From.LanguageCode}

	t.mu.RLock()
	h, text := t.onText, m.Text
	if payload, ok := startPayload(m.Text); ok {
		h, text = t.onStart, payload
	}
	t.mu.RUnlock()
	if h == nil {
		return
	}
	defer catch(TELEGRAM)
	if reply := h(ctx, chat, text); reply != "" {
		if err := t.send(ctx, &TelegramMessage{ChatID: strconv.FormatInt(chat.ID, 10), Text: reply}); err != nil {
			logs.ErrorLog(err, "telegram reply", chat.ID)
		}
	}
}

// startPayload: "/start abc" -> "abc", true; "/start" -> "", true
func startPayload(text string) (string, bool) {
	if text == "/start" {
		return "", true
	}
	if len(text) > 7 && text[:7] == "/start " {
		return text[7:], true
	}
	return "", false
}

func (t *telegramService) Send(ctx context.Context, messages ...any) error {
	if len(messages) == 0 {
		return &ErrServiceNotEnoughParameter{Name: TELEGRAM}
	}
	for _, m := range messages {
		var msg *TelegramMessage
		switch v := m.(type) {
		case TelegramMessage:
			msg = &v
		case *TelegramMessage:
			msg = v
		default:
			return &ErrServiceNotCorrectParamType{Name: TELEGRAM}
		}
		if err := t.send(ctx, msg); err != nil {
			return err
		}
	}
	return nil
}

func (t *telegramService) send(ctx context.Context, m *TelegramMessage) error {
	if m == nil || m.ChatID == "" || m.Text == "" {
		return &ErrServiceNotEnoughParameter{Name: "telegram chat and text"}
	}
	body := map[string]any{
		"chat_id":                  m.ChatID,
		"text":                     m.Text,
		"disable_web_page_preview": true,
	}
	if m.ButtonURL != "" {
		label := m.ButtonText
		if label == "" {
			label = m.ButtonURL
		}
		body["reply_markup"] = map[string]any{
			"inline_keyboard": [][]map[string]string{{{"text": label, "url": m.ButtonURL}}},
		}
	}
	return callJSON(ctx, fasthttp.MethodPost, t.base()+"/sendMessage", nil, body, nil, botCallTimeout)
}

func (t *telegramService) Get(ctx context.Context, messages ...any) (any, error) {
	return TelegramBotName(), nil
}

func (t *telegramService) Connect(in <-chan any) (chan any, error) { return nil, nil }

func (t *telegramService) Close(out chan<- any) error { return nil }

func (t *telegramService) Status() string { return t.state.get() }

func init() {
	AddService(TELEGRAM, telegramServ)
}
