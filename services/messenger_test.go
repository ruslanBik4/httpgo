/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package services

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/valyala/fasthttp"
)

// fakeAPI answers the calls of a messenger and keeps their bodies by path
type fakeAPI struct {
	mu     sync.Mutex
	calls  map[string][]string
	answer func(path string, body []byte) (int, string)
}

func newFakeAPI(t *testing.T, answer func(path string, body []byte) (int, string)) (*httptest.Server, *fakeAPI) {
	f := &fakeAPI{calls: map[string][]string{}, answer: answer}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.calls[r.URL.Path] = append(f.calls[r.URL.Path], string(body))
		f.mu.Unlock()
		code, out := f.answer(r.URL.Path+"?"+r.URL.RawQuery, body)
		w.WriteHeader(code)
		_, _ = io.WriteString(w, out)
	}))
	t.Cleanup(s.Close)
	return s, f
}

func (f *fakeAPI) bodies(path string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls[path]...)
}

func TestTelegram(t *testing.T) {
	var once sync.Once
	s, f := newFakeAPI(t, func(path string, body []byte) (int, string) {
		switch {
		case strings.HasPrefix(path, "/botTOKEN/getMe"):
			return 200, `{"ok":true,"result":{"username":"gomc_bot"}}`
		case strings.HasPrefix(path, "/botTOKEN/getUpdates"):
			upd := `{"ok":true,"result":[]}`
			once.Do(func() {
				upd = `{"ok":true,"result":[
					{"update_id":7,"message":{"text":"/start c0de","chat":{"id":42,"type":"private"},"from":{"username":"ann","first_name":"Ann","language_code":"uk"}}},
					{"update_id":8,"message":{"text":"hello","chat":{"id":42,"type":"private"},"from":{"username":"ann"}}},
					{"update_id":9,"message":{"text":"in a group","chat":{"id":-5,"type":"group"},"from":{"username":"bob"}}}]}`
			})
			if upd == `{"ok":true,"result":[]}` {
				time.Sleep(200 * time.Millisecond)
			}
			return 200, upd
		case strings.HasPrefix(path, "/botTOKEN/"):
			return 200, `{"ok":true}`
		}
		return 404, `{"ok":false}`
	})
	t.Setenv(TELEGRAM_BOT_TOKEN, "TOKEN")
	tg := &telegramService{api: s.URL}
	got := make(chan string, 4)
	tg.onStart = func(ctx context.Context, chat TelegramChat, payload string) string {
		got <- "start:" + payload + ":" + chat.Name() + ":" + chat.Lang
		return "Дякуємо!"
	}
	tg.onText = func(ctx context.Context, chat TelegramChat, text string) string {
		got <- "text:" + text
		return ""
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := tg.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if tg.Status() != STATUS_READY || tg.botName != "gomc_bot" {
		t.Fatalf("status %s, bot %s", tg.Status(), tg.botName)
	}
	for _, want := range []string{"start:c0de:@ann:uk", "text:hello"} {
		select {
		case g := <-got:
			if g != want {
				t.Errorf("got %q, want %q", g, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("no %q", want)
		}
	}
	time.Sleep(100 * time.Millisecond)
	sent := f.bodies("/botTOKEN/sendMessage")
	if len(sent) != 1 || !strings.Contains(sent[0], `"chat_id":"42"`) || !strings.Contains(sent[0], "Дякуємо!") {
		t.Errorf("sendMessage: %v", sent)
	}
	select {
	case g := <-got:
		t.Errorf("a group message was answered: %s", g)
	default:
	}

	err := tg.Send(ctx, TelegramMessage{ChatID: "@chan", Text: "new", ButtonText: "Open", ButtonURL: "https://gomc.dev"})
	if err != nil {
		t.Fatal(err)
	}
	sent = f.bodies("/botTOKEN/sendMessage")
	if !strings.Contains(sent[len(sent)-1], `"inline_keyboard":[[{"text":"Open","url":"https://gomc.dev"}]]`) {
		t.Errorf("button: %s", sent[len(sent)-1])
	}
	if err := tg.Send(ctx, "text"); err == nil {
		t.Error("a string was sent")
	}
}

func TestTelegramLink(t *testing.T) {
	old := telegramServ.botName
	defer func() { telegramServ.botName = old }()
	telegramServ.botName = ""
	if l := TelegramLink("x"); l != "" {
		t.Errorf("not ready: %s", l)
	}
	telegramServ.botName = "gomc_bot"
	if l := TelegramLink("ab_1"); l != "https://t.me/gomc_bot?start=ab_1" {
		t.Error(l)
	}
	if p, ok := startPayload("/start ab"); !ok || p != "ab" {
		t.Error(p, ok)
	}
	if _, ok := startPayload("/started"); ok {
		t.Error("/started")
	}
	if u := hideToken("https://api.telegram.org/bot123:ABC/sendMessage"); u != "https://api.telegram.org/bot***/sendMessage" {
		t.Error(u)
	}
}

func TestViber(t *testing.T) {
	s, f := newFakeAPI(t, func(path string, body []byte) (int, string) {
		switch {
		case strings.HasPrefix(path, "/get_account_info"):
			return 200, `{"status":0,"name":"gomc","uri":"gomcbot"}`
		default:
			return 200, `{"status":0}`
		}
	})
	t.Setenv(VIBER_AUTH_TOKEN, "VTOKEN")
	t.Setenv(VIBER_WEBHOOK_URL, "https://gomc.dev/viber/webhook")
	old := viberServ
	defer func() { viberServ = old }()
	viberServ = &viberService{api: s.URL}
	OnViberStart(func(ctx context.Context, user ViberUser, text string) string {
		return "Привіт, " + user.Name + " " + text
	})
	replied := make(chan string, 1)
	OnViberText(func(ctx context.Context, user ViberUser, text string) string { replied <- text; return "ok" })
	if err := viberServ.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	if hooks := f.bodies("/set_webhook"); len(hooks) != 1 || !strings.Contains(hooks[0], "gomc.dev/viber/webhook") {
		t.Errorf("set_webhook: %v", hooks)
	}
	if l := ViberLink("c0de"); l != "viber://pa?chatURI=gomcbot&context=c0de" {
		t.Error(l)
	}

	call := func(body string, sign bool) (*fasthttp.RequestCtx, any) {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBody([]byte(body))
		if sign {
			mac := hmac.New(sha256.New, []byte("VTOKEN"))
			mac.Write([]byte(body))
			ctx.Request.Header.Set("X-Viber-Content-Signature", hex.EncodeToString(mac.Sum(nil)))
		}
		resp, err := HandleViberWebhook(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return ctx, resp
	}
	start := `{"event":"conversation_started","context":"c0de","user":{"id":"U1","name":"Ann"}}`
	if ctx, _ := call(start, false); ctx.Response.StatusCode() != fasthttp.StatusForbidden {
		t.Error("an unsigned callback was accepted")
	}
	_, resp := call(start, true)
	b, _ := json.Marshal(resp)
	if !strings.Contains(string(b), `"text":"Привіт, Ann c0de"`) || !strings.Contains(string(b), `"name":"gomc"`) {
		t.Errorf("welcome: %s", b)
	}
	call(`{"event":"message","sender":{"id":"U1","name":"Ann"},"message":{"type":"text","text":"hi"}}`, true)
	if g := <-replied; g != "hi" {
		t.Error(g)
	}
	time.Sleep(200 * time.Millisecond)
	if sent := f.bodies("/send_message"); len(sent) != 1 || !strings.Contains(sent[0], `"receiver":"U1"`) {
		t.Errorf("send_message: %v", sent)
	}
}

func TestWhatsApp(t *testing.T) {
	s, f := newFakeAPI(t, func(path string, body []byte) (int, string) {
		if strings.HasPrefix(path, "/PHONE?") {
			return 200, `{"display_phone_number":"+380 50 000 0000"}`
		}
		return 200, `{"messages":[{"id":"wamid"}]}`
	})
	t.Setenv(WHATSAPP_TOKEN, "WTOKEN")
	t.Setenv(WHATSAPP_PHONE_ID, "PHONE")
	w := &whatsAppService{api: s.URL}
	if err := w.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	err := w.Send(context.Background(), WhatsAppMessage{To: "+38 (050) 123-45-67", Template: "order_received", Lang: "uk", Params: []string{"Ann"}})
	if err != nil {
		t.Fatal(err)
	}
	sent := f.bodies("/PHONE/messages")
	if len(sent) != 1 || !strings.Contains(sent[0], `"to":"380501234567"`) || !strings.Contains(sent[0], `"text":"Ann"`) {
		t.Errorf("messages: %v", sent)
	}
	for in, want := range map[string]string{"050 123 45 67": "380501234567", "@ann": "", "123": "", "+1 (212) 555-0100": "12125550100"} {
		if got := WhatsAppNumber(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
