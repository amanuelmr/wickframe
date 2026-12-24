// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"sync/atomic"
	"time"
)

// health answers the probes (12-observability §5). Neither depends on data
// sources: a source outage is degraded, not unready.
type health struct {
	state atomic.Value // a string: "starting", "ready" or "shutting down"
	ping  atomic.Pointer[func(context.Context) error]
}

func newHealth() *health {
	h := &health{}
	h.state.Store("starting")
	return h
}

// started records that the database is migrated and every component runs,
// with ping to check the database.
func (h *health) started(ping func(context.Context) error) {
	h.ping.Store(&ping)
	h.state.Store("ready")
}

func (h *health) stopping() { h.state.Store("shutting down") }

// live answers while the process serves HTTP.
func (h *health) live(w http.ResponseWriter, _ *http.Request) {
	reply(w, http.StatusOK, "live")
}

// ready answers 200 once started and until shutdown, while the database
// answers.
func (h *health) ready(w http.ResponseWriter, r *http.Request) {
	state, _ := h.state.Load().(string)
	if state != "ready" {
		reply(w, http.StatusServiceUnavailable, state)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := (*h.ping.Load())(ctx); err != nil {
		reply(w, http.StatusServiceUnavailable, "database: "+err.Error())
		return
	}
	reply(w, http.StatusOK, state)
}

func reply(w http.ResponseWriter, code int, status string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.MarshalWrite(w, map[string]string{"status": status})
}
