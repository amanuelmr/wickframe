// SPDX-License-Identifier: AGPL-3.0-only

package notify

import (
	"errors"
	"strings"
	"testing"
	"time"
)

var t0 = time.UnixMilli(1_767_225_600_000)

func message() Message {
	m := Message{Instrument: "fake:DEMO", Timeframe: "1m", Price: 101.5, Time: t0}
	return m
}

func TestTemplatesRenderTheDataAndRefuseLoops(t *testing.T) {
	m := message()
	m.Alert.Name = "RSI"
	m.Values = map[string]float64{"rsi": 71.234}
	for src, want := range map[string]string{
		"": "RSI: fake:DEMO 1m at 101.5",
		`{{fixed 1 .Values.rsi}} {{.Values.none}}`:          "71.2 0",
		`{{if .Late}}late{{else}}live{{end}} {{utc .Time}}`: "live 2026-01-01 00:00 UTC",
	} {
		m.Template = src
		if got, err := m.Text(); err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", src, got, err, want)
		}
	}
	for _, src := range []string{`{{range 1000000000}}{{end}}`, `{{define "x"}}{{end}}`, `{{template "message" .}}`, `{{.Nope}`, strings.Repeat("x", maxTemplate+1)} {
		if err := ParseTemplate(src); err == nil {
			t.Errorf("ParseTemplate(%.30q) passed", src)
		}
	}
	m.Template, m.Alert.Name = `{{.Alert.Name}}`, strings.Repeat("x", maxOutput+1)
	if _, err := m.Text(); !errors.Is(err, errTooLong) {
		t.Errorf("a long message: %v, want it refused", err)
	}
}
