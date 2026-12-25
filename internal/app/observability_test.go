// SPDX-License-Identifier: AGPL-3.0-only

package app

import (
	"encoding/json/v2"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

// registeredMetrics returns the names the server registers: those its code
// names, in a metric's options or a Desc, and those of the runtime collectors.
func registeredMetrics(t *testing.T) map[string]bool {
	t.Helper()
	known := map[string]bool{"up": true} // Prometheus's own, per target
	named := regexp.MustCompile(`(?:Name:\s*|NewDesc\()"(wickframe_[a-z0-9_]+)"`)
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		b, err := os.ReadFile(path) //nolint:gosec // G304: the repository's own source
		for _, m := range named.FindAllSubmatch(b, -1) {
			known[string(m[1])] = true
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	fqName := regexp.MustCompile(`fqName: "([^"]+)"`)
	for _, c := range []prometheus.Collector{collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{})} {
		descs := make(chan *prometheus.Desc, 256)
		c.Describe(descs)
		close(descs)
		for d := range descs {
			if m := fqName.FindStringSubmatch(d.String()); m != nil {
				known[m[1]] = true
			}
		}
	}
	return known
}

func TestTheDashboardsAndAlertRulesUseOnlyMetricsTheServerRegisters(t *testing.T) {
	known := registeredMetrics(t)
	used := regexp.MustCompile(`\b(?:up|(?:wickframe|go|process)_[a-z0-9_]+)\b`)
	files, err := filepath.Glob("../../deploy/observability/grafana/dashboards/*.json")
	if err != nil || len(files) != 4 {
		t.Fatalf("dashboards %q, %v; want the four", files, err)
	}
	files = append(files, "../../deploy/observability/rules.yml")
	for _, file := range files {
		b, err := os.ReadFile(file) //nolint:gosec // G304: the repository's own deploy files
		if err != nil {
			t.Fatal(err)
		}
		var exprs []string
		if strings.HasSuffix(file, ".json") {
			exprs = dashboardExprs(t, file, b)
		} else {
			for line := range strings.Lines(string(b)) {
				if e, ok := strings.CutPrefix(strings.TrimSpace(line), "expr: "); ok {
					exprs = append(exprs, e)
				}
			}
		}
		if len(exprs) == 0 {
			t.Errorf("%s has no expressions", file)
		}
		for _, e := range exprs {
			for _, name := range used.FindAllString(e, -1) {
				base := name
				for _, suffix := range []string{"_bucket", "_sum", "_count"} {
					if b, ok := strings.CutSuffix(name, suffix); ok && known[b] {
						base = b
					}
				}
				if !known[base] {
					t.Errorf("%s uses %s, which the server does not register, in %s", filepath.Base(file), name, e)
				}
			}
		}
	}
}

// dashboardExprs checks a dashboard's shape and returns its queries: a
// unique uid, and every panel on the provisioned Prometheus with a query.
func dashboardExprs(t *testing.T, file string, b []byte) []string {
	t.Helper()
	var d struct {
		UID    string `json:"uid"`
		Title  string `json:"title"`
		Panels []struct {
			Type       string `json:"type"`
			Title      string `json:"title"`
			Datasource struct {
				UID string `json:"uid"`
			} `json:"datasource"`
			Targets []struct {
				Expr string `json:"expr"`
			} `json:"targets"`
		} `json:"panels"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	if want := "wickframe-" + strings.TrimSuffix(filepath.Base(file), ".json"); d.UID != want || d.Title == "" {
		t.Errorf("%s: uid %q, title %q; want uid %s and a title", file, d.UID, d.Title, want)
	}
	var exprs []string
	for _, p := range d.Panels {
		if p.Type == "row" {
			continue
		}
		ok := p.Datasource.UID == "prometheus" && len(p.Targets) > 0
		for _, q := range p.Targets {
			ok = ok && q.Expr != ""
			exprs = append(exprs, q.Expr)
		}
		if !ok {
			t.Errorf("%s: panel %q has datasource %q and queries %+v; want the provisioned Prometheus and a query each", file, p.Title, p.Datasource.UID, p.Targets)
		}
	}
	return exprs
}
