/*
 * Copyright (c) 2023-2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package services

import (
	"bufio"
	"bytes"
	"context"
	"mime/multipart"
	"time"

	"github.com/pkg/errors"
	"github.com/valyala/fasthttp"
)

// streamClient reads long answers (server-sent events) as they come
var streamClient = &fasthttp.Client{
	StreamResponseBody:  true,
	ReadTimeout:         5 * time.Minute,
	MaxIdleConnDuration: time.Minute,
}

// DoGetStream reads the answer of a GET line by line while it comes (a log of
// server-sent events): onLine gets each line without its end, the slice is
// valid only during the call. Returning false, ctx (checked at each line) or
// the end of the answer stops the reading; ReadTimeout ends a dead connection. Returns the status (the body of a status other than 200
// is not read) - one request, no retries.
func DoGetStream(ctx context.Context, url string, hdr *fasthttp.RequestHeader, onLine func(line []byte) bool) (int, error) {
	req := &fasthttp.Request{}
	if hdr != nil {
		hdr.CopyTo(&req.Header)
	}
	req.Header.SetMethod(fasthttp.MethodGet)
	req.SetRequestURI(url)

	resp := &fasthttp.Response{}
	if err := streamClient.Do(req, resp); err != nil {
		return 0, err
	}
	defer resp.CloseBodyStream()
	if resp.StatusCode() != fasthttp.StatusOK {
		return resp.StatusCode(), nil
	}

	// ctx is checked at every line: a server-sent log pings while it is quiet.
	// (closing the stream from another goroutine races with the reading.)
	sc := bufio.NewScanner(resp.BodyStream())
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		if err := ctx.Err(); err != nil {
			return fasthttp.StatusOK, err
		}
		if !onLine(sc.Bytes()) {
			return fasthttp.StatusOK, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return fasthttp.StatusOK, err
	}
	return fasthttp.StatusOK, sc.Err()
}

// DoPostFile posts params and one file (field, fileName, data) as
// multipart/form-data - one request, no retries (an upload is not repeated
// on its own)
func DoPostFile(url string, params map[string]string, field, fileName string, data []byte, hdr *fasthttp.RequestHeader) (*fasthttp.Response, error) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for name, val := range params {
		if err := w.WriteField(name, val); err != nil {
			return nil, err
		}
	}
	part, err := w.CreateFormFile(field, fileName)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(data); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, errors.Wrap(err, "w.Close")
	}

	req := &fasthttp.Request{}
	if hdr != nil {
		hdr.CopyTo(&req.Header)
	}
	req.Header.SetContentType(w.FormDataContentType())
	req.Header.SetMethod(fasthttp.MethodPost)
	req.SetRequestURI(url)
	req.SetBody(b.Bytes())

	c := fasthttp.Client{MaxIdleConnDuration: time.Minute}
	resp := &fasthttp.Response{}
	if err := c.DoTimeout(req, resp, 3*time.Minute); err != nil {
		return nil, err
	}
	return resp, nil
}
