// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"bufio"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/danielgtaylor/huma/v2"

	"github.com/amanuelmr/wickframe/internal/api/httpapi"
	"github.com/amanuelmr/wickframe/internal/platform/id"
)

// The resources of the matrix (authz_matrix_test.go), in its order.
var resources = []string{"own", "shared-read", "shared-edit", "other"}

// authzRow is what an operation answers each principal: anonymous, then a
// member and an admin for each of the resources, or for any one when the
// operation acts on none of them. "-" is a resource the kind cannot be.
type authzRow struct {
	anon          string
	member, admin []string
}

func parseMatrix(t *testing.T, text string) map[string]authzRow {
	t.Helper()
	rows := map[string]authzRow{}
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		parts := strings.Split(strings.Join(f[2:], " "), "|")
		if len(parts) != 3 {
			t.Fatalf("matrix line %q: want anon | member | admin", line)
		}
		key := f[0] + " " + f[1]
		if _, dup := rows[key]; dup {
			t.Fatalf("matrix lists %s twice", key)
		}
		rows[key] = authzRow{strings.TrimSpace(parts[0]), strings.Fields(parts[1]), strings.Fields(parts[2])}
	}
	return rows
}

// kindOf returns the kind of resource an operation acts on, if any.
func kindOf(path string) string {
	for prefix, kind := range map[string]string{
		"/api/v1/layouts/{id}": "layout", "/api/v1/drawings": "layout", "/api/v1/watchlists/{id}": "watchlist",
		"/api/v1/alerts/{id}": "alert", "/api/v1/notification-channels/{id}": "channel", "/api/v1/tokens/{id}": "token",
		"/api/v1/scripts/{id}": "script",
	} {
		if strings.HasPrefix(path, prefix) {
			return kind
		}
	}
	return ""
}

// authzWorld is a server with the users of the matrix: the member bob, the
// admin root, ann, who owns what is shared with them, and cy, whom the user
// operations act on.
type authzWorld struct {
	t              *testing.T
	s              server
	root, bob, ann *client
	ids            map[string]string
	passwords      map[*client]string
	names          map[*client]string
	addr           atomic.Int32
	reg            huma.Registry
	ops            []*huma.Operation
}

func newAuthzWorld(t *testing.T) *authzWorld {
	t.Helper()
	w := &authzWorld{t: t, s: startServer(t, map[string]any{"server.trustedProxies": []string{"127.0.0.0/8"}}), ids: map[string]string{}}
	w.root = w.s.setUp(t)
	w.passwords, w.names = map[*client]string{w.root: adminPassword}, map[*client]string{w.root: "root"}
	var root struct {
		User apiUser `json:"user"`
	}
	w.root.must(http.StatusOK, http.MethodGet, "/api/v1/session", nil, &root)
	w.ids["root"] = root.User.ID
	for _, u := range []string{"bob", "ann", "cy"} {
		var out apiUser
		w.root.must(http.StatusCreated, http.MethodPost, "/api/v1/users", map[string]string{"username": u, "password": u + " password 1", "role": "member"}, &out)
		w.ids[u] = out.ID
	}
	w.bob, w.ann = w.signIn("bob", "bob password 1"), w.signIn("ann", "ann password 1")
	api := httpapi.New(http.NewServeMux(), httpapi.Services{})
	w.reg, w.ops = api.OpenAPI().Components.Schemas, api.Operations()
	return w
}

// signIn signs in from an address of its own, as the matrix signs in more
// often than one address may.
func (w *authzWorld) signIn(username, password string) *client {
	c := w.s.client(w.t)
	ip := "198.51.100." + strconv.Itoa(int(w.addr.Add(1))%250+1)
	c.must(http.StatusOK, http.MethodPost, "/api/v1/session", map[string]string{"username": username, "password": password}, nil, "X-Forwarded-For", ip)
	w.passwords[c], w.names[c] = password, username
	return c
}

// fresh returns c, signed in again if an operation ended its session.
func (w *authzWorld) fresh(c *client) *client {
	var s struct {
		User *struct{} `json:"user"`
	}
	c.must(http.StatusOK, http.MethodGet, "/api/v1/session", nil, &s)
	if s.User != nil {
		return c
	}
	n := w.signIn(w.names[c], w.passwords[c])
	*c = *n
	return c
}

func newID() string { return id.New(time.Now()).String() }

// authzBodies are the bodies of the operations whose checks of who may act
// come after checks of the body that a body made of the least its schema
// requires fails.
var authzBodies = map[string]func(rid string) any{
	"PUT /api/v1/alerts/{id}":           func(string) any { return demoAlert },
	"POST /api/v1/drawings:batchUpdate": func(rid string) any { return map[string]any{"layout": rid, "instrument": "fake:DEMO"} },
}

// fixtures makes resources of a kind for an operation and returns the IDs
// of each principal's: their own, ann's shared with them read-only and to
// edit, and ann's not shared with them. A kind that is never shared has "-"
// for those it shares.
func (w *authzWorld) fixtures(kind string) map[string]map[string]string {
	t := w.t
	t.Helper()
	make1 := func(c *client) string {
		switch kind {
		case "layout":
			lid := newID()
			c.must(http.StatusCreated, http.MethodPost, "/api/v1/layouts", map[string]any{"id": lid, "name": lid, "doc": layoutDocBody}, nil)
			return lid
		case "watchlist":
			wid := newID()
			c.must(http.StatusCreated, http.MethodPost, "/api/v1/watchlists", map[string]any{"id": wid, "name": wid}, nil)
			return wid
		case "alert":
			var out struct {
				ID string `json:"id"`
			}
			c.must(http.StatusCreated, http.MethodPost, "/api/v1/alerts", demoAlert, &out)
			return out.ID
		case "channel":
			var out struct {
				ID string `json:"id"`
			}
			c.must(http.StatusCreated, http.MethodPost, "/api/v1/notification-channels", map[string]any{
				"kind": "ntfy", "name": newID(), "settings": map[string]string{"server": "https://ntfy.invalid", "topic": "t"},
			}, &out)
			return out.ID
		case "script":
			var out struct {
				ID string `json:"id"`
			}
			c.must(http.StatusCreated, http.MethodPost, "/api/v1/scripts", map[string]string{"source": smaScript}, &out)
			return out.ID
		case "token":
			var out struct {
				Token struct {
					ID string `json:"id"`
				} `json:"token"`
			}
			c.must(http.StatusCreated, http.MethodPost, "/api/v1/tokens", map[string]any{"name": "t", "scopes": []string{"read"}}, &out)
			return out.Token.ID
		}
		t.Fatalf("no fixtures for %s", kind)
		return ""
	}
	share := func(c *client, rid, user, access string) {
		c.must(http.StatusOK, http.MethodPost, "/api/v1/"+kind+"s/"+rid+"/shares", map[string]string{"username": user, "access": access}, nil)
	}
	shared := kind == "layout" || kind == "watchlist"
	out := map[string]map[string]string{}
	other := make1(w.ann)
	read, edit := "-", "-"
	if shared {
		read, edit = make1(w.ann), make1(w.ann)
	}
	for p, c := range map[string]*client{"member": w.bob, "admin": w.root} {
		own := make1(c)
		if shared {
			share(c, own, "ann", "read")
			share(w.ann, read, w.names[c], "read")
			share(w.ann, edit, w.names[c], "edit")
		}
		out[p] = map[string]string{"own": own, "shared-read": read, "shared-edit": edit, "other": other}
	}
	return out
}

// sample is a value the schema accepts, made of the least it requires.
func (w *authzWorld) sample(s *huma.Schema, rid string) any {
	if s == nil {
		return nil
	}
	if s.Ref != "" {
		s = w.reg.SchemaFromRef(s.Ref)
	}
	if len(s.Enum) > 0 {
		return s.Enum[0]
	}
	switch s.Type {
	case "object":
		m := map[string]any{}
		for _, k := range s.Required {
			m[k] = w.sample(s.Properties[k], rid)
		}
		return m
	case "array":
		out := []any{}
		if s.MinItems != nil {
			for range *s.MinItems {
				out = append(out, w.sample(s.Items, rid))
			}
		}
		return out
	case "string":
		switch {
		case s.Format == "uuid":
			return rid
		case s.Format == "date-time":
			return time.Now().UTC().Format(time.RFC3339)
		case s.Pattern != "":
			return "fake:DEMO"
		}
		n := 1
		if s.MinLength != nil {
			n = max(n, *s.MinLength)
		}
		return strings.Repeat("x", n)
	case "integer", "number":
		if s.Minimum != nil {
			return *s.Minimum
		}
		return 1
	case "boolean":
		return false
	}
	return map[string]any{}
}

// request makes a request for op on resource rid: its path and query
// parameters, and a body its schema accepts.
func (w *authzWorld) request(op *huma.Operation, rid, user string) (string, any) {
	path := op.Path
	var query []string
	for _, p := range op.Parameters {
		v := fmt.Sprint(w.sample(p.Schema, rid))
		switch {
		case p.Name == "key" || p.Name == "instrument":
			v = "fake:DEMO"
		case p.Name == "user":
			v = user
		case p.Name == "id" && kindOf(op.Path) == "" && strings.HasPrefix(op.Path, "/api/v1/users/"):
			v = w.ids["cy"]
		case p.Name == "id" && strings.HasPrefix(op.Path, "/api/v1/indicators/"):
			v = "sma"
		}
		switch p.In {
		case "path":
			path = strings.ReplaceAll(path, "{"+p.Name+"}", v)
		case "query":
			if p.Required {
				query = append(query, p.Name+"="+v)
			}
		}
	}
	if len(query) > 0 {
		path += "?" + strings.Join(query, "&")
	}
	if body, ok := authzBodies[op.Method+" "+op.Path]; ok {
		return path, body(rid)
	}
	if op.RequestBody == nil {
		return path, nil
	}
	mt := op.RequestBody.Content["application/json"]
	if mt == nil {
		mt = op.RequestBody.Content["application/merge-patch+json"]
	}
	if mt == nil {
		return path, map[string]any{}
	}
	return path, w.sample(mt.Schema, rid)
}

// answer classifies a status as the matrix does: the denials 401, 403 and 404
// as themselves, and every other answer below 500 as "ok", as it let the
// request through to the operation.
func answer(code int) string {
	switch {
	case code == http.StatusUnauthorized || code == http.StatusForbidden || code == http.StatusNotFound:
		return strconv.Itoa(code)
	case code >= 500:
		return "5xx:" + strconv.Itoa(code)
	}
	return "ok"
}

func (w *authzWorld) do(c *client, op *huma.Operation, rid, user string) string {
	path, body := w.request(op, rid, user)
	ct := "application/json"
	if op.Method == http.MethodPatch {
		ct = "application/merge-patch+json"
	}
	code, _ := c.do(op.Method, path, body, "Content-Type", ct, "If-Match", `"1"`)
	return answer(code)
}

// TestEveryOperationAgainstEveryPrincipalAndResource is the authorization
// matrix of M3: each operation the API registers, hidden ones included, for
// anonymous, member and admin callers, on their own resource, one shared with
// them read-only or to edit, and someone else's. An operation missing from
// authz_matrix_test.go fails it. WICKFRAME_AUTHZ_PRINT=1 logs the answers as
// matrix lines instead, with -v.
func TestEveryOperationAgainstEveryPrincipalAndResource(t *testing.T) {
	w := newAuthzWorld(t)
	want := parseMatrix(t, authzMatrix)
	record := os.Getenv("WICKFRAME_AUTHZ_PRINT") != ""
	seen := map[string]bool{}
	for _, op := range w.ops {
		key := op.Method + " " + op.Path
		seen[key] = true
		row, listed := want[key]
		if !listed && !record {
			t.Errorf("%s is not in the authorization matrix: add its row to authz_matrix_test.go", key)
			continue
		}
		anon := w.s.client(t)
		got := authzRow{anon: w.do(anon, op, newID(), w.ids["bob"])}
		kind := kindOf(op.Path)
		var fx map[string]map[string]string
		if kind != "" {
			fx = w.fixtures(kind)
		}
		for p, c := range map[string]*client{"member": w.bob, "admin": w.root} {
			var cells []string
			if kind == "" {
				cells = []string{w.do(w.fresh(c), op, newID(), w.ids["cy"])}
			} else {
				for _, r := range resources {
					rid := fx[p][r]
					if rid == "-" {
						cells = append(cells, "-")
						continue
					}
					user := w.ids[w.names[c]]
					if r == "own" {
						user = w.ids["ann"]
					}
					cells = append(cells, w.do(w.fresh(c), op, rid, user))
				}
			}
			if p == "member" {
				got.member = cells
			} else {
				got.admin = cells
			}
		}
		if record {
			t.Logf("%-7s %-50s %s | %s | %s", op.Method, op.Path, got.anon, strings.Join(got.member, " "), strings.Join(got.admin, " "))
			continue
		}
		if got.anon != row.anon || !slices.Equal(got.member, row.member) || !slices.Equal(got.admin, row.admin) {
			t.Errorf("%s = %s | %s | %s, want %s | %s | %s", key,
				got.anon, strings.Join(got.member, " "), strings.Join(got.admin, " "),
				row.anon, strings.Join(row.member, " "), strings.Join(row.admin, " "))
		}
	}
	for key := range want {
		if !seen[key] {
			t.Errorf("the matrix lists %s, which the API does not register", key)
		}
	}
	if len(seen) < 80 {
		t.Errorf("checked %d operations, want them all", len(seen))
	}
}

// TestEveryWebSocketChannelAgainstEveryPrincipalAndResource is the matrix's
// WebSocket part: who may subscribe to each channel, and to which layouts.
// No channel is admin-only. A connection lasts only while the session or
// token it opened with signs it in: signing out, a new password or role, or
// a revoked token closes it with 1008, which
// TestEndingASessionClosesItsWebSocketsAtOnce checks.
func TestEveryWebSocketChannelAgainstEveryPrincipalAndResource(t *testing.T) {
	w := newAuthzWorld(t)
	if _, res, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(w.s.base, "http")+"/api/v1/ws", //nolint:bodyclose // closed below
		&websocket.DialOptions{Subprotocols: []string{"wickframe.v1"}, HTTPHeader: http.Header{"Origin": {w.s.base}}}); err == nil || res == nil || res.StatusCode != http.StatusUnauthorized {
		t.Errorf("an anonymous WebSocket = %v, want 401", err)
	} else {
		_ = res.Body.Close()
	}
	fx := w.fixtures("layout")
	subscribe := map[string]string{
		"candles": `{"type":"subscribe","sub":"s","channel":"candles","instrument":"fake:DEMO","tf":"1m"}`,
		"summary": `{"type":"subscribe","sub":"s","channel":"summary","instruments":["fake:DEMO"]}`,
	}
	for p, c := range map[string]*client{"member": w.bob, "admin": w.root} {
		for channel, msg := range subscribe {
			conn := c.dial()
			send(t, conn, msg)
			if m := next(t, conn); m.Type != "subscribed" {
				t.Errorf("%s subscribing to %s = %+v, want subscribed", p, channel, m)
			}
		}
		for _, r := range resources {
			want := "subscribed"
			if r == "other" {
				want = "error not_found"
			}
			conn := c.dial()
			send(t, conn, `{"type":"subscribe","sub":"s","channel":"layout","layout":"`+fx[p][r]+`"}`)
			m := next(t, conn)
			if got := strings.TrimSpace(m.Type + " " + m.Code); got != want {
				t.Errorf("%s subscribing to the layout channel of a %s layout = %q, want %q", p, r, got, want)
			}
		}
	}
}
