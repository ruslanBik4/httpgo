/*
 * Copyright (c) 2023-2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст. 
 */
"use strict";

const Auth = (function () {

    let userStruct;
    let urlAfterLogin = '';
    let pendingRequests = [];
    // Every htmx request that has been confirmed but not finished yet, with
    // the `issueRequest` closure htmx itself handed us in htmx:confirm (see
    // trackRequest() below). That closure IS the original request - same
    // element, target, swap, select, headers, handler - so a 401 can be
    // replayed by calling it again instead of guessing what to rebuild.
    const inflight = [];
    let reauthPromise = null;
    // What the last passkey attempt did, so passkeyAction() can tell the user
    // WHICH step failed instead of one generic sentence: `registered` - a new
    // passkey was saved on the server; `failure` - the reason of the last
    // failed step ("login/begin: HTTP 400 ...", "NotAllowedError: ...").
    const passkeyState = {registered: false, failure: ''};

    function passkeyFailed(step, reason) {
        passkeyState.failure = `${step}: ${reason}`;
        console.error('passkey', passkeyState.failure);
        return false;
    }

    // "HTTP 400 {error text}" from a failed fetch, for the messages above
    async function httpReason(resp) {
        let detail = '';
        try {
            const text = await resp.text();
            try {
                detail = JSON.parse(text)?.error || (text === 'null' ? '' : text);
            } catch (e) {
                detail = text;
            }
        } catch (e) { /* body unreadable */
        }
        return `HTTP ${resp.status}${detail ? ' ' + String(detail).slice(0, 200) : ''}`;
    }

    let loginRequestedAt = 0;   // when the sign-in window was last asked for (openLoginModal)
    let reauthResolve = null;
    let reauthTimeout = null;

    // --- session bootstrap / persistence -----------------------------------

    // localStorage("USER") is read exactly once, here, at closure-init time -
    // both readStoredToken() (below) and getUser() need it, and reading it
    // twice (once per function) was pointless duplicate work for a value
    // that can't change between the two reads happening a few lines apart
    // at page load.
    function readStoredUser() {
        const user = localStorage.getItem("USER");
        if (user > '') {
            try {
                return JSON.parse(user);
            } catch (e) {
                console.log(e);
            }
        }
    }

    const storedUser = readStoredUser();
    // Read once, here, and reused by both readStoredToken() (immediately
    // below) and getUser() (further down) - same reasoning as storedUser
    // above, just for the "TOKEN" key instead of "USER".
    const storedTokenValue = localStorage.getItem("TOKEN");

    // TOKEN is the normal home for a session token, but some login responses
    // only ever get stored as part of the "USER" JSON blob (property "token"
    // or "auth_token") - this is the one place that fallback is resolved, so
    // every other reader (headers(), registerPasskey()) just sees a correct
    // `token` closure variable regardless of which of the two it came from.
    function readStoredToken() {
        return storedTokenValue || (storedUser && (storedUser.token || storedUser.auth_token));
    }

    let token = readStoredToken();
    let lang = document.documentElement.lang.split(",")[0] || 'en';

    // Fixed: this used to bail out (`if (token) return;`) whenever a token
    // was already present - which is the NORMAL case on every page reload
    // once TOKEN is set, not just the first visit - so ensureUser() below
    // set `userStruct` to undefined on every reload despite a perfectly
    // valid session existing, and `Auth.userStruct` never reflected who was
    // actually logged in. Now it always returns the already-known user (the
    // one cached `storedUser`, no second localStorage read) once there is
    // one. saveUser()'s full re-render/theme/lang cascade still only runs
    // for the genuine self-heal case - TOKEN was missing and this came
    // solely from the USER blob's own fallback property - not on every
    // ordinary reload where TOKEN was already there and the page
    // (server-rendered) already reflects it.
    function getUser() {
        if (userStruct) return userStruct;
        if (!storedUser) return;

        if (!storedTokenValue) {
            saveUser(storedUser);
        }
        return storedUser;
    }

    // Only called from App.init() (via `Auth.ensureUser()`, wired through
    // jQuery's document-ready) - NOT eagerly here at closure-construction
    // time any more. `Auth`'s IIFE runs the instant the browser executes
    // user.js's <script> tag, synchronously, mid-parse - if htmx.min.js
    // happens to be a later <script> tag on the page, `window.htmx` doesn't
    // exist yet at that point. That's fine as long as nothing here needs it
    // - but the self-heal branch of getUser() below calls saveUser(), which
    // calls changeLang(), which now calls htmx.ajax() (it used to be
    // $.ajax(), and jQuery is reliably loaded first) - so an eager call
    // here threw "Can't find variable: htmx" whenever htmx.min.js's
    // <script> tag came after user.js's/app.js's in the page. App.init()
    // itself only runs on document-ready, which fires after every
    // synchronous <script> tag on the page has executed regardless of
    // their relative order, so calling it from there instead removes the
    // ordering dependency entirely - no need to move or reorder any
    // <script> tags.
    function ensureUser() {
        if (!userStruct) userStruct = getUser();
        return userStruct;
    }

// handling response login form, save users data & render some properties
function afterLogin(userData, thisForm) {
    if (!userData) {
        showMessage(thisForm, "Need users data!");
        console.log(thisForm)
        return false;
    }

    localStorage.setItem("USER", JSON.stringify(userData));
    saveUser(userData);
    userStruct = userData;
    $('input[autofocus]:last').focus();

    return true;
}

    // headers() is the single source of truth for the two headers every
    // request needs: observer.js's htmx:configRequest handler calls this for
    // every htmx request, and forms.js's sendFile() (the one remaining raw
    // XHR upload) calls it directly - instead of each keeping their own
    // copy of "read token/lang, build these two headers", as three separate
    // places (this, over_click.js's now-removed getHeaders(), and a couple
    // of $.ajaxSetup() calls) used to.
    function headers() {
        const h = {'Accept-Language': lang};
        if (token) {
            h['Authorization'] = 'Bearer ' + token;
        }
        return h;
    }

    // languages written from right to left: the page is mirrored for them
    const RTL_LANGS = ['ar', 'he', 'fa', 'ur', 'yi', 'ps', 'dv', 'ckb', 'sd', 'ug'];

    function isRTL(l) {
        return RTL_LANGS.includes(String(l || '').split(/[-_,;]/)[0].trim().toLowerCase());
    }

    // <html lang dir> follow the language: CSS (themes too) uses [dir=rtl] or :dir(rtl)
    function setLangDirection(l) {
        const html = document.documentElement;
        html.setAttribute('lang', l);
        html.setAttribute('dir', isRTL(l) ? 'rtl' : 'ltr');
    }

// opts.reload === false: update the language and the menus but do not load the
// page again (a relogin is under way - the request that got 401 is replayed
// by completeReauth(), a second load of the page would race it).
    function changeLang(newLang, opts) {
    if (lang.includes(newLang)) {
        return false
    }

    lang = newLang;
    setLangDirection(newLang);
    // htmx.ajax(), not $.ajax() - picks up Accept-Language (the whole
    // point of this call) from Auth.headers() via observer.js's
    // htmx:configRequest, same as every other request in the app now.
    htmx.ajax('GET', '/top_menu', {
        swap: 'none',
        handler: (elt, info) => $('.topline-navbar').html(info.xhr.responseText)
    });
    htmx.ajax('GET', '/foot_menu', {
        swap: 'none',
        handler: (elt, info) => $('.footer-mnu').html(info.xhr.responseText)
    });
        if (opts?.reload !== false) {
            loadContent(document.location.href.replace(/lang=\d+/, ``));
        }
    return false
}

    // htmx:afterRequest data-success handler for the login form, e.g.
    // <form ... data-success="Auth.SaveUser"> (or the global SaveUser alias)
    function saveUserFromEvent(evt) {
        let userData = JSON.parse(evt.detail.xhr.responseText);
    return saveUser(userData)
}

function saveUser(userData) {
    var userSuffix = userData.lang ? `(${userData.lang})` : '';
    token = userData.token || userData.access_token || userData.bearer_token || userData.auth_token;
    localStorage.setItem("TOKEN", token);
    // Fixed vs. the pre-refactor version, which passed userData here
    // directly: localStorage.setItem coerces a plain object to the
    // string "[object Object]", not JSON - so a page reload's
    // getUser() -> JSON.parse(...) would throw on the very next visit.
    localStorage.setItem("USER", JSON.stringify(userData));

    $('#sUser').text(userData.name + userSuffix);
    $('body').attr('auth', true);
    closeLoginModals();
    changeLang(userData.lang, {reload: !isReauthInProgress()});
    // No $.ajaxSetup({beforeSend: getHeaders}) here anymore - every
    // request in the app now either goes through htmx.ajax()/hx-* (and
    // gets these headers via htmx:configRequest -> Auth.headers()) or,
    // for the one raw XHR left (forms.js's sendFile upload), calls
    // Auth.headers() directly. A global ajaxSetup default was a third,
    // redundant way of doing the same thing for call sites that no
    // longer exist as raw $.ajax calls at all.

    if (userData.theme) {
        // call custom theme changer
        if (typeof CustomChangeTheme !== "undefined") {
            CustomChangeTheme(userData.theme);
        } else {
            // use default
            changeTheme(userData.theme);
        }
    }

    // Fixed vs. the pre-refactor version: `urlAfterLogin.onsubmit` was
    // always undefined - urlAfterLogin is a string, never a form/element
    // reference - so that branch could never run. What's left is exactly
    // the one live behavior it guarded: fall back to the server's own
    // suggested landing page when nothing else already set one.
    if (urlAfterLogin === '' && userData.formActions !== undefined) {
            urlAfterLogin = userData.formActions[0].url;
        }
    if (urlAfterLogin > '') {
        loadContent(urlAfterLogin);
        urlAfterLogin = '';
    }
    // No-op when this login wasn't a relogin() - completeReauth() only
    // does anything when beginReauth() actually ran.
    completeReauth();

    return false
}

    function changeTheme(id_themes) {
    LoadCSS(`/themes/?id=${id_themes}`, true,
        function (data, status, xhr) {
            switch (xhr.status) {
                case 201:
                case 204:
                case 200: {
                    let theme = xhr.getResponseHeader('Section-Name');
                    LoadStyles(theme, data);
                    $('body').attr('theme', theme);
                    return
                }
                default:
                    console.log(`themes load fail: ${status}, ${data}`)
            }
        });

    return false
}

function logOut(elem) {
    if (!confirm(`Do you sure to logout?`)) {
        return false;
    }
    token = null;
    $('#sUser').text('');
    localStorage.removeItem("USER");
    localStorage.removeItem("TOKEN");
    $('body').removeAttr('auth');
    loadContent(elem.href);

    return false;
}

    // --- Re-authentication: a generic, htmx-driven replacement for the old
    // hard-coded relogin(url)/App.relogin ------------------------------------
    //
    // beginReauth()/completeReauth() gate everything on a single shared
    // promise: beginReauth() opens it (idempotent - a second 401 arriving
    // before the user finishes logging in just shares the same promise),
    // completeReauth() (called from saveUser() above) resolves it and
    // replays whatever was queued while it was open. onceReady() is what
    // observer.js's htmx:confirm listener awaits to hold a *new* request
    // until that resolution happens, instead of letting it fail too.
    function isReauthInProgress() {
        return reauthPromise !== null;
    }

    function beginReauth() {
        if (!reauthPromise) {
            reauthPromise = new Promise(resolve => {
                reauthResolve = resolve;
            });
            // Escape valve: without this, an abandoned/unreachable relogin
            // (the login UI never actually shown, or the user just never
            // finishes it) leaves reauthPromise pending forever - and with
            // it, observer.js's htmx:confirm gate silently holds *every*
            // future request on the page, including the login form's own
            // submit, awaiting a promise nothing will ever resolve. 30s is
            // generous for someone actually mid-login but short enough that
            // a wedged/abandoned attempt can't brick the app until a hard
            // refresh. Giving up here does NOT replay the queued requests
            // (still no valid session to run them with - that would just
            // re-401 and re-queue), it only releases everything that was
            // being held so the page is usable again.
            const valve = () => {
                // the login window is still open - the user is typing; keep waiting
                if (document.getElementById('modal')) {
                    reauthTimeout = setTimeout(valve, 30000);
                    return;
                }
                console.warn('Auth: relogin was never completed - releasing requests held for it without replaying them.');
                // reauthResolve, not the executor's own `resolve` param -
                // that name only lives inside the Promise executor above,
                // out of scope here. reauthResolve is the same function,
                // just reached through the closure variable it was stashed
                // in a few lines up.
                const give_up = reauthResolve;
                reauthPromise = null;
                reauthResolve = null;
                pendingRequests = [];
                give_up();
            };
            reauthTimeout = setTimeout(valve, 30000);
        }
        return reauthPromise;
    }

    function onceReady() {
        return reauthPromise || Promise.resolve();
    }

    function completeReauth() {
        if (!reauthResolve) return;
        clearTimeout(reauthTimeout);
        const resolve = reauthResolve;
        reauthPromise = null;
        reauthResolve = null;
        resolve();
        replayPendingRequests();
    }

    // Read back whatever hx-get/hx-post/.../href a failed element actually
    // carries - a fallback source for verb/path, used only when the event
    // itself didn't already give us one (see queuePendingRequest() below).
    // This is the same information htmx itself would use to issue the
    // request, just read straight from the DOM instead of an htmx internal.
    function resolveRequest(elt) {
        for (const verb of ['get', 'post', 'put', 'patch', 'delete']) {
            const path = elt.getAttribute && elt.getAttribute(`hx-${verb}`);
            if (path) return {verb: verb.toUpperCase(), path};
        }
        if (elt.tagName === 'A' && elt.getAttribute('href')) {
            return {verb: 'GET', path: elt.getAttribute('href')};
        }
        return null;
    }

    // htmx:confirm fires for every request (links, forms, hx-* elements AND
    // htmx.ajax() calls) right before it is sent, and its detail carries
    // `issueRequest(true)`: htmx's own closure over the complete original
    // request. Remember it, so relogin() can re-send EXACTLY that request
    // after the login, wherever it was meant to land - a table's rows, a
    // sidebar, #content - instead of rebuilding a lookalike from the failed
    // event (which loses hx-select/swap/target for requests that have no
    // triggering element, and used to dump their response through
    // loadContent() into the page regions).
    function trackRequest(evt) {
        const d = evt && evt.detail;
        if (!d || typeof d.issueRequest !== 'function') return;
        inflight.push({
            elt: d.elt,
            verb: String(d.verb || 'get').toUpperCase(),
            path: d.path,
            issueRequest: d.issueRequest,
        });
        if (inflight.length > 50) inflight.shift(); // aborted requests never report back
    }

    function sameRequest(entry, evt) {
        const rc = evt.detail.requestConfig || {};
        return entry.elt === evt.detail.elt
            && entry.verb === String(rc.verb || 'get').toUpperCase()
            && entry.path === rc.path;
    }

    // Called from htmx:afterRequest. Deferred one tick: htmx:responseError
    // (which needs the entry, see queuePendingRequest()) may fire after
    // htmx:afterRequest for the same request.
    function forgetRequest(evt) {
        setTimeout(() => {
            const i = inflight.findIndex(entry => sameRequest(entry, evt));
            if (i >= 0) inflight.splice(i, 1);
        }, 0);
    }

    // Every failed request goes on this queue, not just the ones with a
    // specific triggering element - previously, anything without a usable
    // `elt` (loadContent()/appendTable()/loadTableWithOrder(), all of which
    // call htmx.ajax() with no `source`, so `elt` defaults to document.body)
    // fell back to overwriting a single `urlAfterLogin` string. That loses
    // every failure but the last one when more than one such request fails
    // around the same time (e.g. a page load and a background table poll
    // both hitting an expired session together) - this queue keeps all of
    // them instead of just the most recent.
    function queuePendingRequest(evt) {
        if (!evt || !evt.detail) return;
        const elt = evt.detail.elt;
        if (elt && (elt.id === 'fLogin' || elt.closest?.('#fLogin'))) {
            return; // never requeue the login form's own submit
        }

        const xhr = evt.detail.xhr;
        // requestConfig is a documented part of htmx:responseError/
        // htmx:onLoadError's event detail, but its own internal field names
        // aren't part of htmx's public docs - read defensively, in the
        // shape observed on this app's own htmx version (evt.detail.path/
        // pathInfo.requestPath/verb are already read the same way in
        // htmx:configRequest above), and fall back to the DOM/xhr when a
        // field isn't there.
        const requestConfig = evt.detail.requestConfig || {};
        const verb = (requestConfig.verb
            || (elt && elt !== document.body && resolveRequest(elt)?.verb)
            || 'GET').toUpperCase();
        const path = requestConfig.path
            || requestConfig.pathInfo?.requestPath
            || (elt && elt !== document.body && resolveRequest(elt)?.path)
            || (xhr && xhr.responseURL);

        if (!path) return; // nothing usable to replay

        // the original request, as htmx itself remembers it (trackRequest())
        const original = [...inflight].reverse().find(entry => sameRequest(entry, evt));

        pendingRequests.push({
            elt: (elt && elt !== document.body) ? elt : null,
            target: evt.detail.target || null,
            verb,
            path,
            issueRequest: original?.issueRequest || null,
        });
    }

    function replayPendingRequests() {
        const queued = pendingRequests;
        pendingRequests = [];
        queued.forEach(({elt, target, verb, path, issueRequest}) => {
            // Best case: send the very same request again. `true` skips
            // htmx:confirm (no second hx-confirm prompt, and no loop through
            // observer.js's reauth gate). A request without a triggering
            // element (elt === null) is fine - htmx.ajax() calls have none -
            // but one whose element has left the DOM can't be re-sent.
            if (issueRequest && (!elt || elt.isConnected)) {
                issueRequest(true);
                return;
            }
            // Fallback (no remembered request, or its element is gone): the
            // older rebuild-from-the-event logic below.
            if (elt && elt.isConnected) {
                if (elt.tagName === 'FORM') {
                    htmx.trigger(elt, 'submit');
                    return;
                }
                htmx.ajax(verb, path, {source: elt, target: target || elt});
                return;
            }
            // No triggering element (or it's no longer in the DOM) - this
            // was a whole-page/background fetch (loadContent(),
            // appendTable(), loadTableWithOrder()...). loadContent() redoes
            // exactly the same multi-region content load any of those would
            // have wanted on recovery; anything that isn't a plain GET
            // replays as a targetless htmx.ajax() call instead.
            if (verb === 'GET') {
                loadContent(path);
            } else {
                htmx.ajax(verb, path, {target: target || document.body});
            }
        });
    }

    // The one entry point every 401 now goes through - a plain
    // htmx:responseError/htmx:onLoadError event handed straight in by
    // observer.js, whether it came from a form, a plain hx-* element, or a
    // whole-page App.loadContent() fetch (which has no triggering element at
    // all, just document.body).
    function relogin(evt) {
        if (evt && evt.preventDefault) evt.preventDefault();

        // A 401 from the sign-in request itself means wrong credentials, not
        // an expired session: the form that is already open shows the
        // server's message (observer.js htmx:responseError). Don't clear the
        // token again, don't queue the sign-in POST for replay after the
        // next login (it would re-send the old password and 401 again), and
        // don't open a second window.
        if (evt?.target && typeof isSignInRequest === 'function' && isSignInRequest(evt)) {
            return false;
        }

        token = null;
        localStorage.removeItem("TOKEN");

        queuePendingRequest(evt);

        beginReauth();
        openLoginModal();
        return false;
    }

    // An expired token usually fails several requests at once (page content,
    // menus, theme...), and every one of them ends up in relogin(). Only the
    // first may open the sign-in window - otherwise the user gets a stack of
    // identical windows, and closing the top one after logging in reveals the
    // next: "the sign-in popup comes back". #bLogin's own request is async,
    // so the DOM check alone can't see a window that is still on its way;
    // hence the timestamp.
    function openLoginModal() {
        const now = Date.now();
        if (document.getElementById('modal') || now - loginRequestedAt < 3000) return;
        loginRequestedAt = now;
        htmx.trigger('#bLogin', 'click');
    }

    // Close every sign-in window (there can be more than one id="modal").
    // Called from saveUser(), so ANY successful login closes them - passkey,
    // password, or a replay after relogin - not just the passkey path.
    //
    // The sign-in window is opened through fancybox (fancyOpen() of the
    // /show/forms/signin response), so #modal is the *content* of a
    // .fancybox-container. Three things have to happen to really get rid
    // of it, and the passkey path used to do none of them reliably:
    //   1. fancybox itself must be closed - removing/animating #modal alone
    //      leaves the container, the overlay and the close button behind
    //      (the password path did this in observer.js's afterRequest, the
    //      passkey path never did);
    //   2. the app's own `closeModal` event is still fired for a modal that
    //      is NOT hosted by fancybox (its hyperscript adds .closing and
    //      removes the element on animationend);
    //   3. `animationend` only fires if .closing actually has a CSS
    //      animation - when it doesn't, the element would stay forever, so
    //      a timeout removes whatever is still attached.
    function closeLoginModals() {
        loginRequestedAt = 0;
        const modals = document.querySelectorAll('#modal');

        if (window.jQuery?.fancybox && [...modals].some(m => m.closest('.fancybox-container'))) {
            const instance = jQuery.fancybox.getInstance?.();
            if (instance) instance.close(); else jQuery.fancybox.close(true);
        }

        modals.forEach(modal => {
            if (!modal.classList.contains('closing')) htmx.trigger(modal, 'closeModal');
            setTimeout(() => {
                if (modal.isConnected) modal.remove();
                document.querySelectorAll('.fancybox-container').forEach(c => {
                    if (!c.querySelector('.fancybox-content')?.firstElementChild) c.remove();
                });
            }, 800);
        });
    }

    // --- Passkey (WebAuthn) - the PRIMARY sign-in path ----------------------
    // (moved in from passkey-auth.js unchanged; base64url<->ArrayBuffer glue
    // and the two wire-format converters stay private, nothing outside Auth
    // ever needs them)

    function isPasskeySupported() {
        return typeof window.PublicKeyCredential !== 'undefined';
    }

    // Optional: surface whether this device can do a *platform* passkey
    // (Face ID/Touch ID/Windows Hello) vs. only a security key, so the UI
    // can say "Use Face ID" instead of a generic "Use a passkey".
    async function isPlatformAuthenticatorAvailable() {
        if (!isPasskeySupported() || !window.PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable) {
            return false;
        }
        try {
            return await window.PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable();
        } catch (e) {
            console.log(e);
            return false;
        }
    }

    function base64urlToBuffer(base64url) {
        const padded = base64url.replace(/-/g, '+').replace(/_/g, '/')
            .padEnd(base64url.length + (4 - base64url.length % 4) % 4, '=');
        const raw = atob(padded);
        const buffer = new Uint8Array(raw.length);
        for (let i = 0; i < raw.length; i++) buffer[i] = raw.charCodeAt(i);
        return buffer.buffer;
    }

    function bufferToBase64url(buffer) {
        const bytes = new Uint8Array(buffer);
        let str = '';
        for (const b of bytes) str += String.fromCharCode(b);
        return btoa(str).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
    }

    // Recursively walk a PublicKeyCredentialCreationOptions/RequestOptions
    // JSON blob and turn the well-known base64url fields into ArrayBuffers
    // in place. Pass body.publicKey, not the raw response body - go-webauthn's
    // CredentialCreation/CredentialAssertion both marshal the actual options
    // under a "publicKey" key (see decode call sites below).
    function decodeCredentialOptions(options) {
        if (options.challenge) options.challenge = base64urlToBuffer(options.challenge);
        if (options.user?.id) options.user.id = base64urlToBuffer(options.user.id);
        for (const listName of ['excludeCredentials', 'allowCredentials']) {
            options[listName]?.forEach(cred => {
                cred.id = base64urlToBuffer(cred.id);
            });
        }
        return options;
    }

    // Turn a PublicKeyCredential response into the plain JSON shape the
    // server (go-webauthn's protocol.ParseCredentialCreationResponseBytes /
    // ParseCredentialRequestResponseBytes) expects.
    function encodeCredential(credential) {
        const base = {
            id: credential.id,
            rawId: bufferToBase64url(credential.rawId),
            type: credential.type,
            clientExtensionResults: credential.getClientExtensionResults(),
        };
        if (credential.response.attestationObject) {
            // registration
            return {
                ...base,
                response: {
                    clientDataJSON: bufferToBase64url(credential.response.clientDataJSON),
                    attestationObject: bufferToBase64url(credential.response.attestationObject),
                }
            };
        }
        // login
        return {
            ...base,
            response: {
                clientDataJSON: bufferToBase64url(credential.response.clientDataJSON),
                authenticatorData: bufferToBase64url(credential.response.authenticatorData),
                signature: bufferToBase64url(credential.response.signature),
                userHandle: credential.response.userHandle ? bufferToBase64url(credential.response.userHandle) : null,
            }
        };
    }

    // --- Registration: "Add a passkey" button in account settings, OR a
    // brand new login registering its first passkey (see
    // offerPasskeyRegistration below) ----------------------------------------
    // loginValue is REQUIRED now: register/begin identifies the account
    // purely by a "login" value in the request (see BeginRegistration's own
    // doc comment in passkey.go) - it no longer reads a Bearer token at all,
    // which is what makes it possible to register a passkey for a login
    // that was never signed in before (offerPasskeyRegistration's whole
    // point). A caller that already has a session (the "Add a passkey"
    // button in account settings) still sends the Bearer token too, if one
    // is set - harmless, and keeps this working unchanged if the server
    // ever re-adds NeedAuth here.
    async function registerPasskey(loginValue) {
        if (!isPasskeySupported()) {
            showMessage(null, 'Passkeys are not supported in this browser.');
            return false;
        }

        const headers = {'Accept': 'application/json', 'Content-Type': 'application/json'};
        if (token) {
            headers['Authorization'] = 'Bearer ' + token;
        }

        try {
            const beginResp = await fetch('/webauthn/register/begin', {
                method: 'POST',
                credentials: 'same-origin', // sends/receives the px_session cookie
                headers,
                body: JSON.stringify({login: loginValue}),
            });
            if (!beginResp.ok) return passkeyFailed('register/begin', await httpReason(beginResp));
            const options = decodeCredentialOptions((await beginResp.json()).publicKey);

            const credential = await navigator.credentials.create({publicKey: options});

            const finishResp = await fetch('/webauthn/register/finish', {
                method: 'POST',
                credentials: 'same-origin',
                headers,
                body: JSON.stringify(encodeCredential(credential)),
            });
            const data = await finishResp.json();
            if (!finishResp.ok) {
                showMessage(null, data.error || 'Could not save passkey.');
                return passkeyFailed('register/finish', `HTTP ${finishResp.status} ${data.error || ''}`);
            }
            passkeyState.registered = true;
            afterSaveAnyForm(data, 'Success');
            return true;
        } catch (e) {
            console.error(e);
            showMessage(null, 'Passkey registration was cancelled or failed: ' + e.message);
            return passkeyFailed('register', `${e.name}: ${e.message}`);
        }
    }

    // showConfirmToast is a non-blocking replacement for window.confirm().
    // WHY: navigator.credentials.create() (called inside registerPasskey,
    // right after this resolves) requires the page to have transient user
    // activation. A blocking native dialog like confirm()/alert()/prompt()
    // is a well-documented way to lose that activation window - by the time
    // the user dismisses the dialog and registerPasskey has awaited its own
    // fetch('/webauthn/register/begin') round trip, the activation from
    // whatever click originally led here has typically already expired,
    // which is exactly what was producing a NotAllowedError out of
    // navigator.credentials.create() (unrelated to anything server-side).
    // Reuses showToast's own .htmx-toast class so this looks consistent with
    // the rest of the app's messaging, but - unlike showToast - it doesn't
    // auto-dismiss on a timeout: the click on its own "Register" button IS
    // the fresh user gesture that registerPasskey's create() call needs, so
    // this has to stay up until the user actually clicks something.
    //
    // `host` (optional) is an element to put the prompt INTO instead of the
    // page footer. The sign-in window is a modal on top of everything, so a
    // toast appended to <body> ended up underneath it - visible only as a
    // strip at the bottom of the page and impossible to click. When no host is
    // given but a sign-in window is open, its form is used automatically, so
    // the question always appears next to the field the user just filled in.
    function showConfirmToast(message, confirmLabel, host) {
        host = host || document.querySelector('#modal form');
        return new Promise((resolve) => {
            const toast = document.createElement('div');
            toast.className = host ? 'passkey-offer' : 'htmx-toast';
            toast.style.display = 'flex';
            toast.style.alignItems = 'center';
            toast.style.gap = '0.75em';
            if (host) {
                // inline inside the form: wrap, full width, readable colors
                toast.style.flexWrap = 'wrap';
                toast.style.margin = '0.75em 0';
                toast.style.padding = '0.75em';
                toast.style.border = '1px solid currentColor';
                toast.style.borderRadius = '6px';
                toast.setAttribute('role', 'alert');
            }

            const text = document.createElement('span');
            text.textContent = message;
            toast.appendChild(text);

            const yesBtn = document.createElement('button');
            yesBtn.type = 'button';
            yesBtn.textContent = confirmLabel;
            toast.appendChild(yesBtn);

            const noBtn = document.createElement('button');
            noBtn.type = 'button';
            noBtn.textContent = 'Not now';
            toast.appendChild(noBtn);

            if (host) {
                const output = host.querySelector('output');
                if (output) output.before(toast); else host.appendChild(toast);
                yesBtn.focus();
            } else {
            document.body.appendChild(toast);
            }

            function cleanup(result) {
                toast.remove();
                resolve(result);
            }

            yesBtn.addEventListener('click', () => cleanup(true));
            noBtn.addEventListener('click', () => cleanup(false));
        });
    }

    // waitForDocumentFocus works around a real Chrome quirk: right after the
    // platform authenticator's native UI (Touch ID/Face ID/security-key
    // prompt) dismisses, document.hasFocus() can still read false for a
    // brief moment - the browser hasn't finished handing focus back to the
    // page yet. Calling navigator.credentials.create()/get() again in that
    // gap throws "NotAllowedError: The document is not focused." even
    // though everything else about the call is correct. Awaiting
    // registerPasskey()'s own network round trip (its fetch to
    // /webauthn/register/finish) is NOT enough to guarantee focus has come
    // back by the time it resolves - that's exactly what was happening in
    // offerPasskeyRegistration below, chaining straight from a successful
    // create() ceremony into a get() ceremony. Resolves immediately if the
    // document is already focused; otherwise waits for a real 'focus' event,
    // with a timeout so a tab that's genuinely lost focus for good (user
    // switched away) doesn't hang this forever - the caller's own get() call
    // will just fail normally in that case.
    function waitForDocumentFocus(timeoutMs = 2000) {
        if (document.hasFocus()) {
            return Promise.resolve();
        }

        return new Promise((resolve) => {
            let done = false;

            function finish() {
                if (done) return;
                done = true;
                window.removeEventListener('focus', finish);
                resolve();
            }

            window.addEventListener('focus', finish);
            setTimeout(finish, timeoutMs);
        });
    }

    // offerPasskeyRegistration is called after a login/begin failure (see
    // loginWithPasskey below) - the server deliberately returns the SAME
    // error for "no such login" and "login exists but has no passkey
    // registered yet" (auth.PasskeyStore.FindByLogin never leaks which
    // logins exist - see its own doc comment), so this can't tell those
    // apart either; either way, offering to register a passkey for this
    // login is the right next step. Registering only SAVES a credential -
    // FinishRegistration doesn't sign the caller in on its own (that's a
    // separate ceremony, ValidateLogin vs CreateCredential - see
    // passkey.go), so a successful registration here immediately retries the
    // login once, with offerRegistration:false so a second failure doesn't
    // loop back here.
    //
    // Uses showConfirmToast, NOT window.confirm() - see its own doc comment
    // for why a blocking native dialog here was breaking registerPasskey's
    // navigator.credentials.create() call with a NotAllowedError.
    async function offerPasskeyRegistration(loginValue, host) {
        const wantsToRegister = await showConfirmToast(
            `No passkey found for "${loginValue}" yet. Register one now?`,
            'Register passkey',
            host
        );
        if (!wantsToRegister) {
            return false;
        }

        const registered = await registerPasskey(loginValue);
        if (!registered) {
            return false;
        }

        // See waitForDocumentFocus's own doc comment - without this,
        // loginWithPasskey's navigator.credentials.get() call below can fire
        // before the browser finishes returning focus from the create()
        // ceremony that just closed, throwing "The document is not
        // focused." instead of showing the sign-in prompt.
        await waitForDocumentFocus();

        return loginWithPasskey(loginValue, {offerRegistration: false});
    }

    // --- Login: the primary sign-in path ------------------------------------
    // `loginValue` is whatever identifies the account (email/username) - the
    // server needs it in login/begin to look up that user's registered
    // credential ids so the browser only offers a matching passkey. It's NOT
    // repeated in the finish call: the server already tied that user to this
    // ceremony's px_session cookie at begin time, so finish only needs the
    // credential.
    // offerRegistration controls what happens when login/begin itself
    // fails (as opposed to the ceremony being declined/cancelled after a
    // successful begin, which always just falls through to `return false`
    // below): true offers to register a new passkey for loginValue instead
    // (see offerPasskeyRegistration above) - appropriate for an explicit,
    // deliberate "Use Face ID / Touch ID" button click
    // (tryPasskeyLoginFromForm, below, passes true). Defaults to false so
    // the automatic try-passkey-first-then-fall-back-to-password path
    // (login(), further below) stays silent on a plain login/begin miss,
    // exactly as before - every password-login attempt for an account with
    // no passkey yet would otherwise get interrupted by the registration
    // toast (showConfirmToast, in offerPasskeyRegistration above) before it
    // even reaches the password field. Flip that default here
    // (or pass {offerRegistration: true} from login() below) if this
    // project wants to actively prompt for passkey registration on every
    // login attempt instead.
    async function loginWithPasskey(loginValue, {offerRegistration = false, host = null} = {}) {
        if (!isPasskeySupported()) {
            return false;
        }

        try {
            const beginResp = await fetch('/webauthn/login/begin', {
                method: 'POST',
                credentials: 'same-origin',
                headers: {'Accept': 'application/json', 'Content-Type': 'application/json'},
                body: JSON.stringify({login: loginValue}),
            });
            if (!beginResp.ok) {
                if (offerRegistration) {
                    return await offerPasskeyRegistration(loginValue, host);
                }
                return passkeyFailed('login/begin', await httpReason(beginResp));
            }
            const options = decodeCredentialOptions((await beginResp.json()).publicKey);

            const credential = await navigator.credentials.get({publicKey: options});

            const finishResp = await fetch('/webauthn/login/finish', {
                method: 'POST',
                credentials: 'same-origin',
                headers: {'Accept': 'application/json', 'Content-Type': 'application/json'},
                body: JSON.stringify(encodeCredential(credential)),
            });
            const userData = await finishResp.json();
            if (!finishResp.ok) {
                showMessage(null, userData.error || 'Sign-in failed.');
                return passkeyFailed('login/finish', `HTTP ${finishResp.status} ${userData.error || ''}`);
            }
            // Same response shape a password login already produces, so it
            // plugs straight into the existing session bootstrap.
            return afterLogin(userData) || passkeyFailed('login/finish', 'no user data in the response');
        } catch (e) {
            passkeyFailed('login', `${e.name}: ${e.message}`);
            // A cancelled/failed platform prompt (e.g. Face ID declined)
            // falls back to the password form silently rather than alert() -
            // the browser's own biometric UI already told the user what
            // happened.
            console.log('Passkey sign-in was cancelled or failed: ' + e.message);
            return false;
        }
    }

    // Optional standalone wiring for a "Use Face ID / Touch ID" button placed
    // next to the password field, kept for callers that want an explicit,
    // user-initiated button rather than the automatic try-first behavior of
    // login() below.
    async function tryPasskeyLoginFromForm(thisForm) {
        const loginValue = thisForm.querySelector('[name=login], [name=email], [name=username]')?.value;
        if (!loginValue) {
            showMessage(thisForm, 'Enter your email/username first, then choose "Use Face ID / Touch ID".');
            return false;
        }
        // offerRegistration: true - this is an explicit, deliberate click on
        // a passkey-specific button (unlike login()'s automatic try-first
        // behavior below), so proposing registration on a miss is the
        // helpful response, not an unwelcome interruption.
        return loginWithPasskey(loginValue, {offerRegistration: true, host: thisForm});
    }

    // registerAndLogin is the "Create a passkey" button of the passkey modal:
    // register a passkey for this email right away, then sign in with it.
    // Unlike offerPasskeyRegistration() there is no confirm toast first - the
    // click itself is the consent, and it is also the fresh user gesture that
    // navigator.credentials.create() needs (a toast in between only adds a
    // second click).
    async function registerAndLogin(loginValue) {
        if (!await registerPasskey(loginValue)) {
            return false;
        }
        // see waitForDocumentFocus: create() just closed its native prompt
        await waitForDocumentFocus();

        return loginWithPasskey(loginValue, {offerRegistration: false});
    }

    // passkeyAction drives the two explicit buttons of the passkey modal
    // (SignForm in signinForm.qtpl) and its Enter key:
    //   mode 'login'    - sign in with the passkey of this email; if the email
    //                     has none yet, loginWithPasskey offers to create one
    //   mode 'register' - create a passkey for this email, then sign in
    // On success the modal closes (closeLoginForm); on a cancelled/failed
    // ceremony the "use password" section opens with a message, so the user is
    // never left at a dead end. Resolves to true on success.
    async function passkeyAction(thisForm, mode) {
        const emailField = thisForm.querySelector('[name=login], [name=email], [name=username]');
        if (!emailField || !emailField.reportValidity()) {
            return false;
        }
        const loginValue = emailField.value.trim();
        if (!loginValue) {
            showFormNotice(thisForm, 'Enter your email first.');
            emailField.focus();
            return false;
        }
        if (!isPasskeySupported()) {
            showFormNotice(thisForm, 'Passkeys are not supported in this browser - sign in with Google, Apple, GitHub or Meta.', true);
            return false;
        }

        passkeyState.registered = false;
        passkeyState.failure = '';

        // one ceremony at a time: a second click while the browser's own
        // passkey prompt is open would start a racing second ceremony
        const buttons = thisForm.querySelectorAll('button');
        buttons.forEach(b => b.disabled = true);
        try {
            const ok = mode === 'register'
                ? await registerAndLogin(loginValue)
                : await loginWithPasskey(loginValue, {offerRegistration: true, host: thisForm});
            if (ok) {
                closeLoginForm(thisForm);
                return true;
            }
            const why = passkeyState.failure ? ` (${passkeyState.failure})` : '';
            if (passkeyState.registered) {
                // the passkey IS saved - only the sign-in right after it failed
                showFormNotice(thisForm, `Passkey created, but signing in with it did not finish${why}. Click "Sign in with passkey" to sign in.`);
            } else {
                showFormNotice(thisForm, `Passkey was cancelled or failed${why}. Try again or sign in with another account.`, true);
            }
            return false;
        } finally {
            buttons.forEach(b => b.disabled = false);
        }
    }

    // Writes into the form's own <output> (same convention as htmx:afterRequest
    // in observer.js) and, when asked, opens the password fallback <details>.
    function showFormNotice(thisForm, message, openPasswordSection = false) {
        const output = thisForm.querySelector('output');
        if (output) {
            output.textContent = message;
        } else {
            showMessage(thisForm, message);
        }
        if (openPasswordSection) {
            const details = thisForm.querySelector('details');
            if (details) details.open = true;
        }
    }

    // login is the ONE entry point a login form needs. It no longer needs
    // wiring in the template at all: observer.js's cfgHTMX() binds a
    // capture-phase 'submit' listener on document.body that calls
    // Auth.login(evt, form) for any submit whose form's action is the real
    // sign-in endpoint (/user/signin/, matched the same way isSignInForm()/
    // isSignInRequest() do elsewhere) - so don't ALSO add
    // onsubmit="return Auth.login(event, this)" to that form's markup, that
    // would call this twice for the same submit (two concurrent
    // navigator.credentials.get() calls racing each other). This function
    // itself is unchanged and still usable directly for a form matched some
    // other way.
    //
    // It always tries a passkey first; if passkeys aren't supported, nothing
    // has been typed yet, or the ceremony is declined/fails, it falls back
    // to the form's own normal submit (already hx-boosted, per
    // <body hx-boost="true"> - see html.qtpl) - exactly once, via a one-shot
    // data attribute that guards against re-entering this same handler for
    // the fallback submit it triggers (including the re-entry from
    // observer.js's own delegated listener above, which sees that retriggered
    // submit too).
    //
    // Because this function is `async`, a direct `onsubmit="return
    // Auth.login(...)"` wiring would always see a Promise back, which the
    // browser treats as truthy (never "return false") - so this does NOT
    // rely on that return value to stop the native submit either way. It
    // calls event.preventDefault() itself, and only when it's actually
    // taking over (attempting a passkey); the synchronous portion of an
    // async function runs before its first `await`, so that
    // preventDefault() still lands inside the same submit-event dispatch -
    // which is also why observer.js's listener has to be capture-phase, to
    // run before htmx's own submit listener on the form itself.
    async function login(event, thisForm) {
        thisForm = thisForm || event.target;

        if (thisForm.dataset.passkeyTried) {
            // We already tried a passkey for this submit and it declined/
            // failed - this is our own re-triggered fallback submit, let it
            // through as an ordinary password POST.
            delete thisForm.dataset.passkeyTried;
            return true;
        }

        const loginField = thisForm.querySelector('[name=login], [name=email], [name=username]');
        const loginValue = loginField?.value;
        if (!isPasskeySupported() || !loginValue) {
            return true;
        }
        // A typed password means the user chose the password route (e.g. the
        // "use password instead" section of the passkey modal) - don't pop a
        // passkey prompt in front of it.
        if (thisForm.querySelector('[type=password]')?.value) {
            return true;
        }

        event.preventDefault();

        const ok = await loginWithPasskey(loginValue, {offerRegistration: true});
        if (!ok) {
            // Passkey unsupported/declined/failed - fall back to the form's
            // own password submit, exactly once.
            thisForm.dataset.passkeyTried = '1';
            htmx.trigger(thisForm, 'submit');
        return false;
    }

        closeLoginForm(thisForm);
        return false;
    }

    // closeLoginForm cleans up the sign-in form after a SUCCESSFUL passkey
    // login via the automatic try-first path above. A password login gets
    // this for free as a side effect of saveUser()'s urlAfterLogin redirect
    // (loadContent() swaps #content out from under the form entirely) - but
    // that only happens when the server's login response actually included
    // formActions, and it does nothing at all for the modal SignForm()
    // variant (signinForm.qtpl), whose <div id="modal"> sits outside
    // #content and only closes on its own explicit `closeModal` event (see
    // its hyperscript: `_="on closeModal add .closing then wait for
    // animationend then remove me"`). Without this, a passkey login left
    // via just an email typed into the form (no password) visibly stayed
    // open afterward, still showing the empty password field.
    //
    // thisForm.reset() clears the form's own fields/validation state
    // regardless of which markup variant this is; the closest('#modal')
    // check additionally fires the app's own modal-close convention when
    // the form happens to be inside one, and is a harmless no-op for the
    // plain inline SigningForm().
    function closeLoginForm(thisForm) {
        thisForm.reset();
        closeLoginModals();
    }

    // No eager ensureUser() call here any more - see the comment on
    // ensureUser() above. App.init() (app.js, wired via `$(App.init)`) is
    // the one and only place it's called now.

    return {
        getUser,
        ensureUser,
        afterLogin,
        SaveUser: saveUserFromEvent,
        saveUser,
        changeLang,
        ChangeTheme: changeTheme,
        isRTL,
        setLangDirection,
        logOut,
        headers,
        relogin,
        isReauthInProgress,
        onceReady,
        trackRequest,
        forgetRequest,
        isPasskeySupported,
        isPlatformAuthenticatorAvailable,
        registerPasskey,
        offerPasskeyRegistration,
        loginWithPasskey,
        tryPasskeyLoginFromForm,
        registerAndLogin,
        passkeyAction,
        login,
        get token() {
            return token;
        },
        set token(v) {
            token = v;
        },
        get lang() {
            return lang;
        },
        set lang(v) {
            lang = v;
        },
        get userStruct() {
            return userStruct;
        },
        get urlAfterLogin() {
            return urlAfterLogin;
        },
        set urlAfterLogin(v) {
            urlAfterLogin = v;
        },
    };
})();

// --- Backward-compatible global aliases ------------------------------------
// Same names as the pre-refactor user.js/passkey-auth.js - anything that
// still calls one of these bare (a data-success="afterLogin" attribute,
// generated HTML's onclick="return logOut(this)", etc.) keeps working with
// zero changes. New code should prefer Auth.* directly.
function getUser() {
    return Auth.getUser();
}

function afterLogin(userData, thisForm) {
    return Auth.afterLogin(userData, thisForm);
}

function SaveUser(event) {
    return Auth.SaveUser(event);
}

function saveUser(userData) {
    return Auth.saveUser(userData);
}

function changeLang(newLang, opts) {
    return Auth.changeLang(newLang, opts);
}

function ChangeTheme(id_themes) {
    return Auth.ChangeTheme(id_themes);
}

function logOut(elem) {
    return Auth.logOut(elem);
}
// Replaces app.js's old `function relogin(url) { return App.relogin(url); }`
// - relogin now takes the failing htmx event itself, not a bare URL, so it
// can tell what actually needs replaying. See Auth.relogin() above.
function relogin(evt) {
    return Auth.relogin(evt);
}

function isPasskeySupported() {
    return Auth.isPasskeySupported();
}

function isPlatformAuthenticatorAvailable() {
    return Auth.isPlatformAuthenticatorAvailable();
}

function registerPasskey(loginValue) {
    return Auth.registerPasskey(loginValue);
}

function loginWithPasskey(loginValue) {
    return Auth.loginWithPasskey(loginValue);
}

function tryPasskeyLoginFromForm(thisForm) {
    return Auth.tryPasskeyLoginFromForm(thisForm);
}