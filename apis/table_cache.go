/*
 * Copyright (c) 2026. Author: Ruslan Bikchentaev. All rights reserved.
 * Use of this source code is governed by a BSD-style
 * license that can be found in the LICENSE file.
 * Перший приватний програміст.
 */

package apis

import (
	"bytes"
	"container/list"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/valyala/fasthttp"

	"github.com/ruslanBik4/logs"

	"github.com/ruslanBik4/httpgo/auth"
)

// DbChangesChannel is the PostgreSQL channel of the notify_table_change trigger.
const DbChangesChannel = "db_changes"

// DefaultDbChanges is the registry that generated routes use; give its Handle
// to the database as the handler of DbChangesChannel.
var DefaultDbChanges = NewDbChanges()

// DbChanges keeps the caches of tables and drops their results when a table
// changes: from the write routes of this process (TableCache.Bump/Changed) and
// from NOTIFY of PostgreSQL (Handle), which also covers other processes,
// triggers and changes made by hand.
type DbChanges struct {
	mu     sync.RWMutex
	tables map[string]*TableCache
}

// NewDbChanges creates an empty registry.
func NewDbChanges() *DbChanges {
	return &DbChanges{tables: make(map[string]*TableCache)}
}

// Table returns the cache of table name, creating it with DefaultCacheTTL and
// DefaultCacheMaxEntries; pkParams are the request parameters of its primary key.
func (d *DbChanges) Table(name string, pkParams ...string) *TableCache {
	d.mu.Lock()
	defer d.mu.Unlock()

	t := d.tableLocked(name)
	if len(pkParams) > 0 {
		t.mu.Lock()
		t.pkParams = pkParams
		t.mu.Unlock()
	}

	return t
}

// Find returns the cache of table name, if there is one.
func (d *DbChanges) Find(name string) (*TableCache, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	t, ok := d.tables[name]

	return t, ok
}

// SetDependencies sets the views (and materialized views) built on each table:
// deps maps a table to the relations that read it. A change of the table then
// drops their results too - a view has no trigger of its own. Views of views
// follow. It replaces the dependencies set before.
func (d *DbChanges) SetDependencies(deps map[string][]string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	for _, t := range d.tables {
		t.dependents.Store(nil)
	}
	for table, views := range deps {
		t := d.tableLocked(table)
		list := make([]*TableCache, 0, len(views))
		for _, v := range views {
			if v != table {
				list = append(list, d.tableLocked(v))
			}
		}
		t.dependents.Store(&list)
	}
}

// tableLocked returns the cache of name, creating it; d.mu must be held.
func (d *DbChanges) tableLocked(name string) *TableCache {
	t, ok := d.tables[name]
	if !ok {
		t = NewTableCache(name)
		d.tables[name] = t
	}

	return t
}

// FlushAll drops every cached result.
func (d *DbChanges) FlushAll() {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, t := range d.tables {
		t.Flush()
	}
}

// tableChange is the payload of notify_table_change: table, operation
// (I, U, D, T) and, when they are few, the primary keys of changed rows.
type tableChange struct {
	Table string `json:"t"`
	Op    string `json:"op"`
	PK    []any  `json:"pk"`
}

// Handle is a pgconn.NotificationHandler for DbChangesChannel. The marker
// that dbEngine sends after reconnecting the listener (PID 0, empty payload)
// drops all caches, since notifications were lost meanwhile.
func (d *DbChanges) Handle(_ *pgconn.PgConn, n *pgconn.Notification) {
	if n.PID == 0 && n.Payload == "" {
		logs.StatusLog("listener of %s reconnected: drop all caches", n.Channel)
		d.FlushAll()
		return
	}

	var ch tableChange
	dec := json.NewDecoder(strings.NewReader(n.Payload))
	dec.UseNumber()
	if err := dec.Decode(&ch); err != nil || ch.Table == "" {
		logs.ErrorLog(fmt.Errorf("bad payload of %s: %q (%v)", n.Channel, n.Payload, err))
		d.FlushAll()
		return
	}

	t, ok := d.Find(ch.Table)
	if !ok {
		return
	}

	switch {
	case ch.Op == "I":
		t.Bump()
	case (ch.Op == "U" || ch.Op == "D") && len(ch.PK) > 0:
		pks := make([]string, len(ch.PK))
		for i, pk := range ch.PK {
			pks[i] = fmt.Sprint(pk) // json.Number or string, as the request parameter
		}
		t.Changed(pks...)
	default:
		t.Flush()
	}
}

var (
	// DefaultCacheTTL bounds how long a result lives without a change
	// notification (e.g. a table without the trigger).
	DefaultCacheTTL = 5 * time.Minute
	// DefaultCacheMaxEntries bounds the results of one table (LRU).
	DefaultCacheMaxEntries = 1000
)

// TableCache is a PreCache for the GET routes of one table. A result is kept
// under the request: path, query arguments, Accept and user. Results asked by
// the whole primary key live until that row changes (Changed); the others
// until any change of the table (Bump), since a new or changed row may join
// or leave them.
type TableCache struct {
	TTL        time.Duration
	MaxEntries int

	name       string
	version    atomic.Uint64
	dependents atomic.Pointer[[]*TableCache] // views that read the table
	mu         sync.Mutex
	pkParams   []string
	entries    map[string]*list.Element
	lru        *list.List
	byPK       map[string]map[string]struct{}
}

type cacheEntry struct {
	key     string
	pk      string // "" - not asked by the whole primary key
	version uint64 // version of table, for entries without pk
	until   time.Time
	val     any
}

// NewTableCache creates a cache of table name; pkParams are the request
// parameters of its primary key (in order).
func NewTableCache(name string, pkParams ...string) *TableCache {
	return &TableCache{
		TTL:        DefaultCacheTTL,
		MaxEntries: DefaultCacheMaxEntries,
		name:       name,
		pkParams:   pkParams,
		entries:    make(map[string]*list.Element),
		lru:        list.New(),
		byPK:       make(map[string]map[string]struct{}),
	}
}

// Name of the table.
func (t *TableCache) Name() string { return t.name }

// keys of request values kept between Equal and Save
func (t *TableCache) ctxKey() string { return "tableCache." + t.name }

type pendingSave struct {
	key, pk string
	version uint64
}

// Equal implements PreCache: the result of the same request, if it is cached.
func (t *TableCache) Equal(ctx *fasthttp.RequestCtx) (any, bool) {
	key, pk := t.requestKey(ctx)
	// the version is taken before the handler reads the database: a change
	// during the request makes this result old at once
	version := t.version.Load()
	ctx.SetUserValue(t.ctxKey(), pendingSave{key: key, pk: pk, version: version})

	t.mu.Lock()
	defer t.mu.Unlock()

	el, ok := t.entries[key]
	if !ok {
		return nil, false
	}

	e := el.Value.(*cacheEntry)
	if time.Now().After(e.until) || e.pk == "" && e.version != version {
		t.remove(el)
		return nil, false
	}
	t.lru.MoveToFront(el)

	return e.val, true
}

// Save implements PreCache: keeps the result of the request.
func (t *TableCache) Save(ctx *fasthttp.RequestCtx, val any) {
	p, ok := ctx.UserValue(t.ctxKey()).(pendingSave)
	if !ok || ctx.Response.StatusCode() >= fasthttp.StatusMultipleChoices {
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	// a row changed by pk during the request: its entries were dropped after
	// the version was taken - the result may be old
	if p.pk > "" && t.version.Load() != p.version {
		return
	}

	if el, ok := t.entries[p.key]; ok {
		t.remove(el)
	}

	e := &cacheEntry{key: p.key, pk: p.pk, version: p.version, until: time.Now().Add(t.TTL), val: val}
	t.entries[p.key] = t.lru.PushFront(e)
	if p.pk > "" {
		keys := t.byPK[p.pk]
		if keys == nil {
			keys = make(map[string]struct{})
			t.byPK[p.pk] = keys
		}
		keys[p.key] = struct{}{}
	}

	for t.MaxEntries > 0 && t.lru.Len() > t.MaxEntries {
		t.remove(t.lru.Back())
	}
}

// Bump makes the results that are not asked by primary key old: a row was
// inserted (results by primary key stay - an existing row did not change).
func (t *TableCache) Bump() {
	t.version.Add(1)
	t.changeDependents()
}

// Changed drops the results of the rows with these primary keys (a single
// column; for a composite key the values joined by "\x00") and the results
// that are not asked by primary key.
func (t *TableCache) Changed(pks ...string) {
	t.mu.Lock()
	t.version.Add(1)
	for _, pk := range pks {
		for key := range t.byPK[pk] {
			if el, ok := t.entries[key]; ok {
				t.remove(el)
			}
		}
	}
	t.mu.Unlock()

	t.changeDependents()
}

// ChangedFromCtx is Changed for the primary key in the parameters of the
// request (e.g. of /update).
func (t *TableCache) ChangedFromCtx(ctx *fasthttp.RequestCtx) {
	if pk, ok := t.pkFromValues(func(name string) (any, bool) {
		v := ctx.UserValue(name)
		return v, v != nil
	}); ok {
		t.Changed(pk)
		return
	}
	t.Flush()
}

// Flush drops all results of the table.
func (t *TableCache) Flush() {
	t.flush()
	t.changeDependents()
}

func (t *TableCache) flush() {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.version.Add(1)
	clear(t.entries)
	clear(t.byPK)
	t.lru.Init()
}

// changeDependents drops the results of the views that read the table (rows
// of a view can't be matched to rows of the table), with views of views.
func (t *TableCache) changeDependents() {
	seen := map[*TableCache]bool{t: true}
	var walk func(c *TableCache)
	walk = func(c *TableCache) {
		deps := c.dependents.Load()
		if deps == nil {
			return
		}
		for _, v := range *deps {
			if !seen[v] {
				seen[v] = true
				v.flush()
				walk(v)
			}
		}
	}
	walk(t)
}

// Len returns the number of kept results.
func (t *TableCache) Len() int {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.lru.Len()
}

// remove deletes the entry; t.mu must be held.
func (t *TableCache) remove(el *list.Element) {
	e := t.lru.Remove(el).(*cacheEntry)
	delete(t.entries, e.key)
	if e.pk > "" {
		if keys := t.byPK[e.pk]; keys != nil {
			delete(keys, e.key)
			if len(keys) == 0 {
				delete(t.byPK, e.pk)
			}
		}
	}
}

// requestKey builds the key of the request and, when every parameter of the
// primary key is given once, the primary key.
func (t *TableCache) requestKey(ctx *fasthttp.RequestCtx) (key, pk string) {
	args := make([]string, 0, 8)
	addArg := func(k, v []byte) bool {
		args = append(args, string(k)+"="+string(v))
		return true
	}
	ctx.QueryArgs().All()(addArg)
	if ctx.IsPost() {
		ctx.PostArgs().All()(addArg)
	}
	slices.Sort(args)

	user := "-"
	if token, ok := ctx.UserValue(auth.UserValueToken).(auth.TokenData); ok && token != nil {
		user = fmt.Sprintf("%d/%t", token.GetUserID(), token.IsAdmin())
	}

	var b bytes.Buffer
	b.Write(ctx.Path())
	b.WriteByte('?')
	b.WriteString(strings.Join(args, "&"))
	b.WriteString("\x00")
	b.Write(ctx.Request.Header.Peek(fasthttp.HeaderAccept))
	b.WriteString("\x00")
	b.WriteString(user)

	t.mu.Lock()
	pkParams := t.pkParams
	t.mu.Unlock()
	if len(pkParams) > 0 {
		qa := ctx.QueryArgs()
		pk, _ = t.pkFromValues(func(name string) (any, bool) {
			vals := qa.PeekMulti(name)
			if len(vals) != 1 {
				return nil, false
			}
			return string(vals[0]), true
		})
	}

	return b.String(), pk
}

func (t *TableCache) pkFromValues(get func(name string) (any, bool)) (string, bool) {
	t.mu.Lock()
	pkParams := t.pkParams
	t.mu.Unlock()
	if len(pkParams) == 0 {
		return "", false
	}

	parts := make([]string, len(pkParams))
	for i, name := range pkParams {
		v, ok := get(name)
		if !ok {
			return "", false
		}
		parts[i] = fmt.Sprint(v)
	}

	return strings.Join(parts, "\x00"), true
}
