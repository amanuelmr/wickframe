// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"net/http"
	"slices"
	"testing"
)

const (
	sharedLayout    = "019b4a6e-0000-7000-8000-00000000a001"
	sharedWatchlist = "019b4a6e-0000-7000-8000-00000000a002"
	sharedDrawing   = "019b4a6e-0000-7000-8000-00000000a003"
)

// shareSetUp has admin add the members ann, bob and cy, and ann make a layout
// and a watchlist, and returns the clients of ann, bob and cy and bob's ID.
func shareSetUp(t *testing.T, s server) (admin, ann, bob, cy *client, bobID string) {
	t.Helper()
	admin = s.setUp(t)
	addAnn(admin)
	var u apiUser
	admin.must(http.StatusCreated, http.MethodPost, "/api/v1/users", map[string]string{"username": "bob", "password": "bob password", "role": "member"}, &u)
	admin.must(http.StatusCreated, http.MethodPost, "/api/v1/users", map[string]string{"username": "cy", "password": "cy password!", "role": "member"}, nil)
	ann, bob, cy = s.signIn(t, "ann", "ann password"), s.signIn(t, "bob", "bob password"), s.signIn(t, "cy", "cy password!")
	ann.must(http.StatusCreated, http.MethodPost, "/api/v1/layouts", map[string]any{"id": sharedLayout, "name": "Majors", "doc": layoutDocBody}, nil)
	ann.must(http.StatusCreated, http.MethodPost, "/api/v1/watchlists", map[string]any{"id": sharedWatchlist, "name": "Crypto"}, nil)
	return admin, ann, bob, cy, u.ID
}

var layoutDocBody = map[string]any{"panes": []map[string]any{{"instrument": "fake:DEMO", "tf": "1m", "type": "candles", "volume": true, "indicators": []any{}}}}

func drawingBatch(version int32) map[string]any {
	return map[string]any{"layout": sharedLayout, "instrument": "fake:DEMO", "upserts": []map[string]any{{
		"id": sharedDrawing, "tool": "horizontal_line", "anchors": []map[string]any{{"t": 1_700_000_000_000, "p": 100}},
		"style": map[string]any{"color": "ink", "width": 1, "dash": false}, "v": 1, "z": 0, "locked": false, "hidden": false, "version": version,
	}}}
}

func TestSharingFRUSER05(t *testing.T) {
	s := startServer(t, nil)
	admin, ann, bob, cy, bobID := shareSetUp(t, s)
	layout, watchlist := "/api/v1/layouts/"+sharedLayout, "/api/v1/watchlists/"+sharedWatchlist

	for _, path := range []string{layout, watchlist} {
		if code, _ := bob.do(http.MethodGet, path, nil); code != http.StatusNotFound {
			t.Errorf("bob reads %s before it is shared = %d, want 404", path, code)
		}
	}
	if code, body := ann.do(http.MethodPost, layout+"/shares", map[string]string{"username": "nobody", "access": "read"}); code != http.StatusUnprocessableEntity {
		t.Errorf("sharing with no such user = %d %s, want 422", code, body)
	}
	if code, body := ann.do(http.MethodPost, layout+"/shares", map[string]string{"username": "ann", "access": "read"}); code != http.StatusUnprocessableEntity {
		t.Errorf("sharing with the owner = %d %s, want 422", code, body)
	}
	if code, _ := bob.do(http.MethodPost, layout+"/shares", map[string]string{"username": "bob", "access": "edit"}); code != http.StatusNotFound {
		t.Errorf("bob sharing ann's layout with himself = %d, want 404", code)
	}
	if code, _ := bob.do(http.MethodPost, layout+"/shares", map[string]string{"username": "nobody", "access": "edit"}); code != http.StatusNotFound {
		t.Errorf("bob sharing ann's layout with no such user = %d, want 404, which tells him nothing of usernames", code)
	}

	// Read-only.
	ann.must(http.StatusOK, http.MethodPost, layout+"/shares", map[string]string{"username": "bob", "access": "read"}, nil)
	ann.must(http.StatusOK, http.MethodPost, watchlist+"/shares", map[string]string{"username": "bob", "access": "read"}, nil)
	var shared struct {
		Items []struct {
			Kind   string `json:"kind"`
			Name   string `json:"name"`
			Owner  string `json:"owner"`
			Access string `json:"access"`
		} `json:"items"`
	}
	bob.must(http.StatusOK, http.MethodGet, "/api/v1/shared", nil, &shared)
	if len(shared.Items) != 2 || shared.Items[0].Name != "Crypto" || shared.Items[1].Name != "Majors" || shared.Items[1].Owner != "ann" || shared.Items[1].Access != "read" {
		t.Errorf("shared with bob = %+v, want ann's watchlist and layout, read-only", shared.Items)
	}
	var got struct {
		Access  string `json:"access"`
		Default bool   `json:"default"`
		Version int32  `json:"version"`
	}
	bob.must(http.StatusOK, http.MethodGet, layout, nil, &got)
	if got.Access != "read" || got.Default {
		t.Errorf("bob's view of the layout = %+v, want read access and not his default", got)
	}
	bob.must(http.StatusOK, http.MethodGet, "/api/v1/drawings?layout="+sharedLayout+"&instrument=fake:DEMO", nil, nil)
	for _, r := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPatch, layout, map[string]any{"name": "Mine"}},
		{http.MethodPost, "/api/v1/drawings:batchUpdate", drawingBatch(0)},
		{http.MethodPut, watchlist + "/items", map[string]any{"sections": []any{}}},
		{http.MethodDelete, layout, nil},
		{http.MethodDelete, watchlist, nil},
		{http.MethodGet, layout + "/shares", nil},
		{http.MethodPost, layout + "/shares", map[string]string{"username": "cy", "access": "read"}},
		{http.MethodDelete, layout + "/shares/" + bobID, nil},
	} {
		if code, body := bob.do(r.method, r.path, r.body, "If-Match", `"1"`); code != http.StatusForbidden {
			t.Errorf("bob, read-only: %s %s = %d %s, want 403", r.method, r.path, code, body)
		}
	}

	// Editing goes through the same versions as the owner's changes.
	ann.must(http.StatusOK, http.MethodPost, layout+"/shares", map[string]string{"username": "bob", "access": "edit"}, nil)
	bob.must(http.StatusOK, http.MethodPatch, layout, map[string]any{"name": "Majors, by bob"}, &got, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json")
	if got.Version != 2 || got.Access != "edit" {
		t.Errorf("bob's change = %+v, want version 2 with edit access", got)
	}
	if code, _ := ann.do(http.MethodPatch, layout, map[string]any{"name": "stale"}, "If-Match", `"1"`, "Content-Type", "application/merge-patch+json"); code != http.StatusPreconditionFailed {
		t.Errorf("ann's change to the version bob replaced = %d, want 412", code)
	}
	if code, _ := bob.do(http.MethodPatch, layout, map[string]any{"default": true}, "If-Match", `"2"`, "Content-Type", "application/merge-patch+json"); code != http.StatusForbidden {
		t.Errorf("bob making ann's layout a default = %d, want 403", code)
	}
	bob.must(http.StatusOK, http.MethodPost, "/api/v1/drawings:batchUpdate", drawingBatch(0), nil)
	var drawings struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	ann.must(http.StatusOK, http.MethodGet, "/api/v1/drawings?layout="+sharedLayout+"&instrument=fake:DEMO", nil, &drawings)
	if len(drawings.Items) != 1 || drawings.Items[0].ID != sharedDrawing {
		t.Errorf("ann's drawings after bob drew = %+v, want his", drawings.Items)
	}
	for _, r := range [][2]string{{http.MethodDelete, layout}, {http.MethodPost, layout + "/shares"}} {
		if code, _ := bob.do(r[0], r[1], map[string]string{"username": "cy", "access": "read"}); code != http.StatusForbidden {
			t.Errorf("bob, editor: %s %s = %d, want 403: only the owner deletes or shares", r[0], r[1], code)
		}
	}
	for _, path := range []string{layout, watchlist, "/api/v1/drawings?layout=" + sharedLayout + "&instrument=fake:DEMO"} {
		if code, _ := cy.do(http.MethodGet, path, nil); code != http.StatusNotFound {
			t.Errorf("cy, shared nothing, reads %s = %d, want 404", path, code)
		}
	}
	var list struct {
		Items []struct {
			Username string `json:"username"`
			Access   string `json:"access"`
		} `json:"items"`
	}
	ann.must(http.StatusOK, http.MethodGet, layout+"/shares", nil, &list)
	if len(list.Items) != 1 || list.Items[0].Username != "bob" || list.Items[0].Access != "edit" {
		t.Errorf("the layout's shares = %+v, want bob's, to edit", list.Items)
	}

	// Revoking takes effect at once.
	ann.must(http.StatusNoContent, http.MethodDelete, layout+"/shares/"+bobID, nil, nil)
	for _, path := range []string{layout, "/api/v1/drawings?layout=" + sharedLayout + "&instrument=fake:DEMO"} {
		if code, _ := bob.do(http.MethodGet, path, nil); code != http.StatusNotFound {
			t.Errorf("bob reads %s after it is unshared = %d, want 404", path, code)
		}
	}
	if code, _ := ann.do(http.MethodDelete, layout+"/shares/"+bobID, nil); code != http.StatusNotFound {
		t.Errorf("unsharing again = %d, want 404", code)
	}

	// Deleting the watchlist ends its share.
	ann.must(http.StatusNoContent, http.MethodDelete, watchlist, nil, nil)
	bob.must(http.StatusOK, http.MethodGet, "/api/v1/shared", nil, &shared)
	if len(shared.Items) != 0 {
		t.Errorf("shared with bob after the unshare and delete = %+v, want nothing", shared.Items)
	}

	var entries struct {
		Items []struct {
			Action string            `json:"action"`
			Target string            `json:"target"`
			Detail map[string]string `json:"detail"`
		} `json:"items"`
	}
	admin.must(http.StatusOK, http.MethodGet, "/api/v1/audit", nil, &entries)
	var actions []string
	for _, e := range entries.Items {
		if e.Action == "share" || e.Action == "unshare" {
			actions = append(actions, e.Action+" "+e.Target+" "+e.Detail["access"])
		}
	}
	want := []string{
		"unshare layout:" + sharedLayout + " ",
		"share layout:" + sharedLayout + " edit",
		"share watchlist:" + sharedWatchlist + " read",
		"share layout:" + sharedLayout + " read",
	}
	if !slices.Equal(actions, want) {
		t.Errorf("audited shares, newest first = %q, want %q", actions, want)
	}
}

func TestPersonalModeHasNoSharing(t *testing.T) {
	base, _, _ := runServer(t, map[string]any{"mode": "personal"})
	c := &client{t: t, base: base}
	var l struct {
		Items []struct {
			ID     string `json:"id"`
			Access string `json:"access"`
		} `json:"items"`
	}
	c.must(http.StatusOK, http.MethodGet, "/api/v1/layouts", nil, &l)
	if len(l.Items) != 1 || l.Items[0].Access != "owner" {
		t.Fatalf("layouts = %+v, want the owner's first", l.Items)
	}
	if code, body := c.do(http.MethodPost, "/api/v1/layouts/"+l.Items[0].ID+"/shares", map[string]string{"username": "owner", "access": "read"}); code != http.StatusForbidden {
		t.Errorf("sharing in personal mode = %d %s, want 403", code, body)
	}
	c.must(http.StatusOK, http.MethodGet, "/api/v1/shared", nil, nil)
}
