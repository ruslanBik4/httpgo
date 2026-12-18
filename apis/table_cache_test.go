/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package apis

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/valyala/fasthttp"
)

func cacheRequest(uri string) *fasthttp.RequestCtx {
	ctx := &fasthttp.RequestCtx{}
	ctx.Request.SetRequestURI(uri)
	ctx.Request.Header.SetMethod(fasthttp.MethodGet)
	return ctx
}

// get runs a request through the cache: a hit or "load" saved as the result.
func cacheGet(t *TableCache, uri string, load any) (any, bool) {
	ctx := cacheRequest(uri)
	if v, ok := t.Equal(ctx); ok {
		return v, true
	}
	t.Save(ctx, load)
	return load, false
}

func TestTableCache(t *testing.T) {
	d := NewDbChanges()
	c := d.Table("themes", "id")

	if _, hit := cacheGet(c, "/table/themes/get?name=a", 1); hit {
		t.Fatal("hit on empty cache")
	}
	if v, hit := cacheGet(c, "/table/themes/get?name=a", 2); !hit || v != 1 {
		t.Fatal("want hit 1, got", v, hit)
	}
	// the order of arguments does not matter
	cacheGet(c, "/table/themes/get?id=5&lang=uk", "row5")
	if v, hit := cacheGet(c, "/table/themes/get?lang=uk&id=5", "x"); !hit || v != "row5" {
		t.Fatal("want row5 hit, got", v, hit)
	}

	// insert: lists are old, rows by primary key stay
	d.Handle(nil, &pgconn.Notification{PID: 1, Payload: `{"t":"themes","op":"I"}`})
	if _, hit := cacheGet(c, "/table/themes/get?name=a", 3); hit {
		t.Fatal("list survived insert")
	}
	if _, hit := cacheGet(c, "/table/themes/get?id=5&lang=uk", "x"); !hit {
		t.Fatal("row by pk dropped on insert")
	}

	// update of another row keeps row 5
	d.Handle(nil, &pgconn.Notification{PID: 1, Payload: `{"t":"themes","op":"U","pk":[7]}`})
	if _, hit := cacheGet(c, "/table/themes/get?id=5&lang=uk", "x"); !hit {
		t.Fatal("row 5 dropped on update of 7")
	}
	d.Handle(nil, &pgconn.Notification{PID: 1, Payload: `{"t":"themes","op":"U","pk":[5]}`})
	if _, hit := cacheGet(c, "/table/themes/get?id=5&lang=uk", "new5"); hit {
		t.Fatal("row 5 survived its update")
	}

	// a text key
	k := d.Table("tk", "code")
	cacheGet(k, "/table/tk/get?code=ab", "ab")
	cacheGet(k, "/table/tk/get?code=cd", "cd")
	d.Handle(nil, &pgconn.Notification{PID: 1, Payload: `{"t":"tk","op":"U","pk":["ab"]}`})
	if k.Len() != 1 {
		t.Fatal("text pk", k.Len())
	}

	// reconnect marker drops everything
	cacheGet(c, "/table/themes/get?id=5", "r")
	d.Handle(nil, &pgconn.Notification{Channel: DbChangesChannel})
	if c.Len() != 0 {
		t.Fatal("marker did not flush", c.Len())
	}

	// another table's notification does not touch this one
	cacheGet(c, "/table/themes/get?name=b", 1)
	d.Handle(nil, &pgconn.Notification{PID: 1, Payload: `{"t":"fonts","op":"T"}`})
	if _, hit := cacheGet(c, "/table/themes/get?name=b", 1); !hit {
		t.Fatal("dropped by other table")
	}
}

func TestTableCacheChangeDuringRequest(t *testing.T) {
	c := NewTableCache("themes", "id")
	ctx := cacheRequest("/table/themes/get?name=a")
	if _, ok := c.Equal(ctx); ok {
		t.Fatal("hit")
	}
	c.Bump() // a write while the handler reads
	c.Save(ctx, "old")
	if _, hit := cacheGet(c, "/table/themes/get?name=a", "fresh"); hit {
		t.Fatal("old result served after a change during the request")
	}

	ctx = cacheRequest("/table/themes/get?id=1")
	c.Equal(ctx)
	c.Changed("1")
	c.Save(ctx, "old")
	if c.Len() != 1 { // only "fresh" of the list
		t.Fatal("old row saved", c.Len())
	}
}

func TestTableCacheTTLAndLimit(t *testing.T) {
	c := NewTableCache("t")
	c.TTL = time.Millisecond
	cacheGet(c, "/a", 1)
	time.Sleep(3 * time.Millisecond)
	if _, hit := cacheGet(c, "/a", 2); hit {
		t.Fatal("expired entry served")
	}

	c.TTL = time.Minute
	c.MaxEntries = 2
	cacheGet(c, "/x?n=1", 1)
	cacheGet(c, "/x?n=2", 2)
	cacheGet(c, "/x?n=3", 3)
	if c.Len() != 2 {
		t.Fatal("limit", c.Len())
	}
}

func TestTableCacheViews(t *testing.T) {
	d := NewDbChanges()
	themes := d.Table("themes", "id")
	view := d.Table("themes_view")
	report := d.Table("report") // a view of the view
	d.SetDependencies(map[string][]string{"themes": {"themes_view"}, "themes_view": {"report"}})

	fill := func() {
		cacheGet(view, "/table/themes_view/get?id=1", 1)
		cacheGet(report, "/table/report/get", 1)
	}
	for _, change := range []func(){
		themes.Bump,
		func() { themes.Changed("1") },
		themes.Flush,
		func() { d.Handle(nil, &pgconn.Notification{PID: 1, Payload: `{"t":"themes","op":"U","pk":[7]}`}) },
	} {
		fill()
		change()
		if view.Len() != 0 || report.Len() != 0 {
			t.Fatal("view results survived a change of the table", view.Len(), report.Len())
		}
	}

	// a change of an unrelated table keeps them
	fill()
	d.Table("fonts").Bump()
	if view.Len() != 1 || report.Len() != 1 {
		t.Fatal("dropped by another table")
	}
}
