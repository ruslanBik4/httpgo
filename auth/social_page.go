/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package auth

import (
	"encoding/json"
	"io"
)

// SocialChannel is the BroadcastChannel (and postMessage type) a finished
// social sign-in reports on; the sign-in form (signinForm.qtpl) listens to it
const SocialChannel = "httpgo-social"

// socialResult is what the callback page hands to the page that opened it
type socialResult struct {
	Type  string `json:"type"`
	ID    string `json:"id"` // the sign-in state: a listener ignores a second copy
	Data  any    `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
}

// WriteSocialResult writes the page the provider redirects back to.
//
// Popup (the usual case - the sign-in form opens the provider in a popup):
// the page reports {type, id, data | error} on the BroadcastChannel
// SocialChannel and to window.opener, then closes itself. Both are sent
// because a provider page with Cross-Origin-Opener-Policy may cut the
// opener link; the BroadcastChannel reaches the site's tabs anyway.
//
// Not a popup (popups blocked - the form then navigates to the provider
// itself): the user data goes into localStorage "USER" exactly as
// afterLogin() keeps it, "TOKEN" is dropped so user.js's getUser() runs the
// full saveUser() for it on the next page, and the browser goes to returnTo.
func WriteSocialResult(w io.Writer, sess *SocialSession, data any, errMsg string) {
	res := socialResult{Type: SocialChannel, Data: data, Error: errMsg}
	popup, returnTo := true, "/"
	if sess != nil {
		res.ID, popup, returnTo = sess.State, sess.Popup, safeReturnTo(sess.ReturnTo)
	}

	// json.Marshal escapes <, > and & - safe inside <script>
	payload, err := json.Marshal(res)
	if err != nil {
		payload, _ = json.Marshal(socialResult{Type: SocialChannel, ID: res.ID, Error: err.Error()})
		errMsg = err.Error()
	}
	back, _ := json.Marshal(returnTo)
	popupJS := "false"
	if popup {
		popupJS = "true"
	}

	title, text := "Вхід виконано", "Вхід виконано, це вікно можна закрити."
	if errMsg > "" {
		title, text = "Вхід не вдався", "Вхід не вдався. Закрийте це вікно і спробуйте ще раз."
	}

	_, _ = io.WriteString(w, `<!doctype html>
<html lang="uk"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex"><title>`+title+`</title>
<style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;font:16px Manrope,system-ui,sans-serif;background:#041826;color:#fff;text-align:center;padding:24px}a{color:#9fc5f4}</style>
</head><body><p id="msg">`+text+`</p>
<script>
(function () {
	const res = `+string(payload)+`, popup = `+popupJS+`, back = `+string(back)+`;
	if (popup) {
		try { const ch = new BroadcastChannel(res.type); ch.postMessage(res); ch.close(); } catch (e) {}
		try { if (window.opener) window.opener.postMessage(res, location.origin); } catch (e) {}
		if (res.error) document.getElementById('msg').textContent += ' (' + res.error + ')';
		setTimeout(() => window.close(), res.error ? 4000 : 300);
		return;
	}
	if (res.data) {
		localStorage.setItem('USER', JSON.stringify(res.data));
		localStorage.removeItem('TOKEN');
		location.replace(back);
		return;
	}
	const p = document.getElementById('msg');
	p.textContent = 'Вхід не вдався: ' + res.error + ' ';
	const a = document.createElement('a');
	a.href = back;
	a.textContent = 'Повернутися';
	p.appendChild(a);
})();
</script>
</body></html>`)
}
