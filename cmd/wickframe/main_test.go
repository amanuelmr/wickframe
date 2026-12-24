// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"testing"

	"github.com/amanuelmr/wickframe/internal/app"
)

func TestVersionCommand(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    string
		wantErr bool
	}{
		{name: "prints version", args: []string{"version"}, want: "wickframe dev " + app.Commit() + " " + runtime.Version() + "\n"},
		{name: "rejects arguments", args: []string{"version", "extra"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			cmd := newRootCmd()
			cmd.SetOut(&out)
			cmd.SetErr(&bytes.Buffer{})
			cmd.SetArgs(tt.args)

			err := cmd.ExecuteContext(t.Context())
			if (err != nil) != tt.wantErr {
				t.Fatalf("Execute() error = %v, wantErr %v", err, tt.wantErr)
			}
			if got := out.String(); !tt.wantErr && got != tt.want {
				t.Errorf("output = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHealthcheckAsksLivezOnLoopbackForAnUnspecifiedAddress(t *testing.T) {
	asked := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.Host + r.URL.Path
		if r.URL.Path != "/livez" {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	port := strconv.Itoa(srv.Listener.Addr().(*net.TCPAddr).Port)
	for _, listen := range []string{"127.0.0.1:" + port, "0.0.0.0:" + port, ":" + port} {
		if err := probe(t.Context(), listen); err != nil || asked != "127.0.0.1:"+port+"/livez" {
			t.Errorf("probe(%s) = %v, asked %q; want 127.0.0.1:%s/livez answered", listen, err, asked, port)
		}
	}
	srv.Close()
	if err := probe(t.Context(), "127.0.0.1:"+port); err == nil {
		t.Error("probe of a stopped server = nil, want an error")
	}
}

func TestHealthcheckCommandFailsWhenNothingListens(t *testing.T) {
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	cmd := newRootCmd()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"healthcheck", "--addr", addr})
	if err := cmd.ExecuteContext(t.Context()); err == nil {
		t.Error("healthcheck with nothing listening = nil, want an error")
	}
}
