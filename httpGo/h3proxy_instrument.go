/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package httpGo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"strings"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"

	"github.com/ruslanBik4/logs"
)

// Why this file exists
//
// httputil.ReverseProxy, when copying the upstream body to the client fails,
// is meant to panic(http.ErrAbortHandler) so the server resets the stream.
// It only does that if the request context carries net/http's
// http.ServerContextKey. quic-go's http3.Server sets its OWN key
// (http3.ServerContextKey), so ReverseProxy believes it runs inside a test,
// logs
//
//	suppressing panic for copyResponse error in test; copy error: H3_REQUEST_CANCELLED
//
// (no URL, no handler, nothing) and returns normally. quic-go then finishes the
// stream cleanly — so if the UPSTREAM broke mid-body, the browser receives a
// truncated CSS/JS/HTML file marked as a successful response and may cache it.
//
// InstrumentH3Proxy fixes that and replaces the anonymous line with one that
// says which request it was and whose fault it was:
//   - client cancelled (navigation, closed tab, aborted prefetch): DebugLog —
//     H3_REQUEST_CANCELLED is normal browser behaviour, not a race;
//   - upstream body broke: ErrorLog with the upstream error, and the stream is
//     reset so the client knows the response is incomplete;
//   - upstream unreachable before any byte was sent: ErrorLog + 502
//     (or your own ErrorHandler if the proxy already has one).

// h3StdServerMarker only has to be non-nil for httputil.shouldPanicOnCopyError;
// it is a real *http.Server so any code asserting the value's type stays safe.
var h3StdServerMarker = &http.Server{}

type h3ReqInfoKey struct{}

// h3ReqInfo is per request; it's only touched by the handler goroutine
// (ReverseProxy reads the upstream body in ServeHTTP's goroutine).
type h3ReqInfo struct {
	start       time.Time
	upstreamErr error
}

// InstrumentH3Proxy wraps p for use as http3.Server.Handler. It chains, not
// replaces, an existing p.ModifyResponse / p.ErrorHandler.
func InstrumentH3Proxy(p *httputil.ReverseProxy) http.Handler {
	prevModify := p.ModifyResponse
	p.ModifyResponse = func(res *http.Response) error {
		if prevModify != nil {
			if err := prevModify(res); err != nil {
				return err
			}
		}
		// 101 bodies must stay io.ReadWriteCloser; h3 has no upgrades anyway.
		if res.StatusCode != http.StatusSwitchingProtocols {
			if info, ok := res.Request.Context().Value(h3ReqInfoKey{}).(*h3ReqInfo); ok {
				res.Body = &h3UpstreamBody{ReadCloser: res.Body, info: info}
			}
		}
		return nil
	}

	// ReverseProxy's own anonymous lines ("read error during body copy: ...")
	// duplicate the detailed ones below: keep them, but at debug level.
	if p.ErrorLog == nil {
		p.ErrorLog = log.New(h3DebugWriter{}, "", 0)
	}

	prevErr := p.ErrorHandler
	p.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		if r.Context().Err() != nil { // client went away before upstream answered
			logs.DebugLog("h3 proxy: client cancelled before response: %s (%v)", h3Describe(r, nil), err)
			return
		}
		logs.ErrorLog(err, "h3 proxy: upstream failed: %s", h3Describe(r, nil))
		if prevErr != nil {
			prevErr(w, r, err)
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := &h3ReqInfo{start: time.Now()}
		ctx := context.WithValue(r.Context(), h3ReqInfoKey{}, info)
		if ctx.Value(http.ServerContextKey) == nil {
			ctx = context.WithValue(ctx, http.ServerContextKey, h3StdServerMarker)
		}
		tw := &h3TrackingWriter{ResponseWriter: w}
		r = r.WithContext(ctx)

		defer func() {
			if rec := recover(); rec != nil {
				if rec == http.ErrAbortHandler {
					h3LogAbort(r, tw, info)
				}
				panic(rec) // http3.Server resets the stream silently for ErrAbortHandler
			}
		}()
		p.ServeHTTP(tw, r)
	})
}

func h3LogAbort(r *http.Request, tw *h3TrackingWriter, info *h3ReqInfo) {
	switch {
	case r.Context().Err() != nil || isH3ClientCancel(tw.writeErr):
		// When the client resets the stream, quic-go cancels r.Context(), and
		// ReverseProxy cancels the upstream read too — so check this first.
		logs.DebugLog("h3 proxy: client cancelled: %s", h3Describe(r, tw))
	case info.upstreamErr != nil:
		logs.ErrorLog(info.upstreamErr, "h3 proxy: upstream body broke, stream reset: %s", h3Describe(r, tw))
	default:
		logs.ErrorLog(tw.writeErr, "h3 proxy: write to client failed: %s", h3Describe(r, tw))
	}
}

func isH3ClientCancel(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return true
	}
	var h3e *http3.Error
	if errors.As(err, &h3e) {
		return h3e.ErrorCode == http3.ErrCodeRequestCanceled || h3e.ErrorCode == http3.ErrCodeNoError
	}
	var se *quic.StreamError
	if errors.As(err, &se) {
		return se.Remote && se.ErrorCode == quic.StreamErrorCode(http3.ErrCodeRequestCanceled)
	}
	return false
}

// h3Describe gives everything needed to find the request in the access logs.
func h3Describe(r *http.Request, tw *h3TrackingWriter) string {
	s := fmt.Sprintf("%s https://%s%s from %s", r.Method, r.Host, r.URL.RequestURI(), r.RemoteAddr)
	if ref := r.Referer(); ref != "" {
		s += " referer=" + ref
	}
	if info, ok := r.Context().Value(h3ReqInfoKey{}).(*h3ReqInfo); ok {
		s += fmt.Sprintf(" after=%s", time.Since(info.start).Round(time.Millisecond))
	}
	if tw != nil {
		s += fmt.Sprintf(" status=%d sent=%dB", tw.status, tw.written)
		if tw.writeErr != nil {
			s += fmt.Sprintf(" writeErr=%v", tw.writeErr)
		}
	}
	return s + " ua=" + r.UserAgent()
}

type h3DebugWriter struct{}

func (h3DebugWriter) Write(b []byte) (int, error) {
	logs.DebugLog(strings.TrimRight(string(b), "\n"))
	return len(b), nil
}

// h3UpstreamBody remembers the first non-EOF read error from the upstream.
type h3UpstreamBody struct {
	io.ReadCloser
	info *h3ReqInfo
}

func (b *h3UpstreamBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF && b.info.upstreamErr == nil {
		b.info.upstreamErr = err
	}
	return n, err
}

// h3TrackingWriter records status, bytes and the first write error.
// Unwrap keeps http.ResponseController (Flush, deadlines) working.
type h3TrackingWriter struct {
	http.ResponseWriter
	status   int
	written  int64
	writeErr error
}

func (w *h3TrackingWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *h3TrackingWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(p)
	w.written += int64(n)
	if err != nil && w.writeErr == nil {
		w.writeErr = err
	}
	return n, err
}

func (w *h3TrackingWriter) Flush() {
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *h3TrackingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
