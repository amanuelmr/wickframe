// SPDX-License-Identifier: AGPL-3.0-only

package config_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/amanuelmr/wickframe/internal/config"
)

func TestEnvNamesSplitEachWordOfAKey(t *testing.T) {
	for key, want := range map[string]string{ //nolint:gosec // variable names, not credentials
		"mode":                     "WICKFRAME_MODE",
		"server.listen":            "WICKFRAME_SERVER_LISTEN",
		"server.publicURL":         "WICKFRAME_SERVER_PUBLIC_URL",
		"server.admin.listen":      "WICKFRAME_SERVER_ADMIN_LISTEN",
		"server.trustedProxies":    "WICKFRAME_SERVER_TRUSTED_PROXIES",
		"server.shutdownDelay":     "WICKFRAME_SERVER_SHUTDOWN_DELAY",
		"dataDir":                  "WICKFRAME_DATA_DIR",
		"database.driver":          "WICKFRAME_DATABASE_DRIVER",
		"database.migrate":         "WICKFRAME_DATABASE_MIGRATE",
		"database.sqlite.path":     "WICKFRAME_DATABASE_SQLITE_PATH",
		"database.postgres.dsn":    "WICKFRAME_DATABASE_POSTGRES_DSN",
		"sources":                  "WICKFRAME_SOURCES",
		"security.secretKey":       "WICKFRAME_SECURITY_SECRET_KEY",
		"security.secretKeyFile":   "WICKFRAME_SECURITY_SECRET_KEY_FILE",
		"auth.session.idleTimeout": "WICKFRAME_AUTH_SESSION_IDLE_TIMEOUT",
		"auth.session.lifetime":    "WICKFRAME_AUTH_SESSION_LIFETIME",
		"log.level":                "WICKFRAME_LOG_LEVEL",
		"log.format":               "WICKFRAME_LOG_FORMAT",
	} {
		if got := config.Env(key); got != want {
			t.Errorf("Env(%q) = %s, want %s", key, got, want)
		}
		if _, o, err := config.Load("", []string{want + "=" + valueFor(key)}, nil); err != nil || o.From(key) != want {
			t.Errorf("%s=%s: from %q, %v; want the key set from it", want, valueFor(key), o.From(key), err)
		}
	}
}

// valueFor returns a valid value for a key.
func valueFor(key string) string {
	switch key {
	case "mode":
		return "server"
	case "server.listen", "server.admin.listen":
		return "127.0.0.1:1"
	case "server.publicURL":
		return "https://charts.example.com"
	case "database.driver":
		return "sqlite"
	case "database.migrate":
		return "false"
	case "auth.session.idleTimeout", "auth.session.lifetime":
		return "720h"
	case "server.trustedProxies":
		return "10.0.0.0/8,::1/128"
	case "server.shutdownDelay":
		return "5s"
	case "log.level":
		return "debug"
	case "log.format":
		return "json"
	}
	return "x"
}

func writeFile(t *testing.T, content string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "wickframe.yaml")
	if err := os.WriteFile(f, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestFlagsBeatTheEnvironmentWhichBeatsTheFileWhichBeatsTheDefaults(t *testing.T) {
	file := writeFile(t, "server:\n  listen: 127.0.0.1:1\n  publicURL: https://file.example\nlog:\n  level: warn\ndatabase:\n  migrate: false\n")
	c, o, err := config.Load(file, []string{"WICKFRAME_SERVER_LISTEN=127.0.0.1:2", "WICKFRAME_SOURCES=kraken,coinbase", "PATH=/bin"},
		map[string]any{"server.listen": "127.0.0.1:3"})
	if err != nil {
		t.Fatal(err)
	}
	got := []string{c.Server.Listen, c.Server.PublicURL, c.Log.Level, c.Log.Format, strings.Join(c.Sources, " ")}
	want := []string{"127.0.0.1:3", "https://file.example", "warn", "auto", "kraken coinbase"}
	if diff := cmp.Diff(want, got); diff != "" || c.Database.Migrate {
		t.Errorf("config (-want +got):\n%s migrate: %v", diff, c.Database.Migrate)
	}
	for key, want := range map[string]string{"server.listen": "--addr", "server.publicURL": file, "sources": "WICKFRAME_SOURCES", "log.format": "default"} {
		if o.From(key) != want {
			t.Errorf("%s from %q, want %q", key, o.From(key), want)
		}
	}
}

func TestLoadNamesAnUnknownKeyAndWhereItCameFrom(t *testing.T) {
	file := writeFile(t, "server:\n  lisen: 127.0.0.1:1\n")
	for name, c := range map[string]struct {
		file    string
		environ []string
		want    string
	}{
		"file":     {file, nil, "server.lisen (from " + file + ") is not a Wickframe setting"},
		"env":      {"", []string{"WICKFRAME_SERVER_LISTN=:1"}, "WICKFRAME_SERVER_LISTN is not a Wickframe setting"},
		"type":     {"", []string{"WICKFRAME_DATABASE_MIGRATE=maybe"}, "database.migrate maybe (from WICKFRAME_DATABASE_MIGRATE): want true or false"},
		"invalid":  {"", []string{"WICKFRAME_MODE=team"}, `mode "team" (from WICKFRAME_MODE): want personal or server`},
		"postgres": {"", []string{"WICKFRAME_DATABASE_DRIVER=postgres"}, "database.postgres.dsn (from default): required with database.driver postgres"},
		"any":      {"", []string{"WICKFRAME_SERVER_LISTEN=0.0.0.0:7317"}, `server.listen "0.0.0.0:7317" (from WICKFRAME_SERVER_LISTEN): want a loopback host:port`},
		"lan":      {"", []string{"WICKFRAME_SERVER_ADMIN_LISTEN=192.168.1.20:7318"}, `server.admin.listen "192.168.1.20:7318" (from WICKFRAME_SERVER_ADMIN_LISTEN): want a loopback`},
		"no host":  {"", []string{"WICKFRAME_SERVER_LISTEN=:7317"}, "want a loopback"},
	} {
		if _, _, err := config.Load(c.file, c.environ, nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: Load = %v, want an error containing %q", name, err, c.want)
		}
	}
}

func TestLoadAcceptsLoopbackListenAddresses(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:7317", "[::1]:7317", "localhost:7317"} {
		if _, _, err := config.Load("", []string{"WICKFRAME_SERVER_LISTEN=" + addr}, nil); err != nil {
			t.Errorf("server.listen %s: %v, want accepted", addr, err)
		}
	}
}

func TestLoadIgnoresTheVariablesReservedForTests(t *testing.T) {
	if _, _, err := config.Load("", []string{"WICKFRAME_TEST_POSTGRES_IMAGE=postgres:18"}, nil); err != nil {
		t.Errorf("Load with %s set = %v, want nil", config.TestEnvPrefix+"POSTGRES_IMAGE", err)
	}
}

const testDSN = "postgres://wick:hunter2@db/wick" //nolint:gosec // a test password

func TestASecretComesFromAFileAndIsNeverPrinted(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "dsn")
	if err := os.WriteFile(dsn, []byte(testDSN+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, o, err := config.Load("", []string{"WICKFRAME_DATABASE_DRIVER=postgres", "WICKFRAME_DATABASE_POSTGRES_DSN_FILE=" + dsn, "WICKFRAME_SECURITY_SECRET_KEY=c2VjcmV0"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Database.Postgres.DSN != testDSN {
		t.Errorf("dsn = %q, want the file's content", c.Database.Postgres.DSN)
	}
	out := o.Print()
	for _, secret := range []string{"hunter2", "c2VjcmV0"} {
		if strings.Contains(out, secret) {
			t.Errorf("Print shows a secret:\n%s", out)
		}
	}
	for _, want := range []string{"database.postgres.dsn: (set)  # WICKFRAME_DATABASE_POSTGRES_DSN_FILE", "security.secretKey: (set)", "mode: personal  # default"} {
		if !strings.Contains(out, want) {
			t.Errorf("Print lacks %q:\n%s", want, out)
		}
	}
}

func TestAnEmptyListOfSourcesIsAccepted(t *testing.T) {
	c, _, err := config.Load(writeFile(t, "sources: []\n"), nil, nil)
	if err != nil || c.Sources == nil || len(c.Sources) != 0 {
		t.Errorf("Load with sources: [] = %q, %v; want an empty list", c.Sources, err)
	}
}

func TestOnlyServerModeListensOffLoopback(t *testing.T) {
	_, _, err := config.Load("", []string{"WICKFRAME_SERVER_LISTEN=0.0.0.0:7317"}, nil)
	if err == nil || !strings.Contains(err.Error(), "personal mode has no sign-in") {
		t.Errorf("personal mode on 0.0.0.0:7317 = %v, want refused", err)
	}
	c, _, err := config.Load("", []string{"WICKFRAME_MODE=server", "WICKFRAME_SERVER_LISTEN=0.0.0.0:7317"}, nil)
	if err != nil || c.Server.Listen != "0.0.0.0:7317" {
		t.Errorf("server mode on 0.0.0.0:7317 = %+v, %v; want accepted", c.Server, err)
	}
	_, _, err = config.Load("", []string{"WICKFRAME_MODE=server", "WICKFRAME_SERVER_ADMIN_LISTEN=0.0.0.0:7318"}, nil)
	if err == nil || !strings.Contains(err.Error(), "server.admin.listen") {
		t.Errorf("server mode with admin on 0.0.0.0 = %v, want server.admin.listen refused", err)
	}
	_, _, err = config.Load("", []string{"WICKFRAME_MODE=server", "WICKFRAME_SERVER_LISTEN=7317"}, nil)
	if err == nil || !strings.Contains(err.Error(), "want a host:port") {
		t.Errorf("server mode with listen 7317 = %v, want a host:port", err)
	}
	_, _, err = config.Load("", []string{"WICKFRAME_SERVER_ALLOW_REMOTE=true"}, nil)
	if err == nil || !strings.Contains(err.Error(), "WICKFRAME_SERVER_ALLOW_REMOTE") {
		t.Errorf("the removed server.allowRemote = %v, want an unknown key", err)
	}
}

func TestSessionsLastAPositiveTimeNoLongerIdleThanTheirLifetime(t *testing.T) {
	c, _, err := config.Load("", nil, nil)
	if err != nil || c.Auth.Session.IdleTimeout != "168h" || c.Auth.Session.Lifetime != "720h" {
		t.Fatalf("defaults = %+v, %v; want 7 and 30 days", c.Auth.Session, err)
	}
	for _, env := range [][]string{
		{"WICKFRAME_AUTH_SESSION_IDLE_TIMEOUT=0s"},
		{"WICKFRAME_AUTH_SESSION_LIFETIME=-1h"},
		{"WICKFRAME_AUTH_SESSION_LIFETIME=7"},
		{"WICKFRAME_AUTH_SESSION_IDLE_TIMEOUT=2h", "WICKFRAME_AUTH_SESSION_LIFETIME=1h"},
	} {
		if _, _, err := config.Load("", env, nil); err == nil || !strings.Contains(err.Error(), "auth.session") {
			t.Errorf("%q = %v, want an auth.session error", env, err)
		}
	}
	if _, _, err := config.Load("", []string{"WICKFRAME_AUTH_SESSION_IDLE_TIMEOUT=1h", "WICKFRAME_AUTH_SESSION_LIFETIME=1h"}, nil); err != nil {
		t.Errorf("idle and lifetime both 1h = %v", err)
	}
}

func TestShutdownDelayIsADurationOfAtMostFifteenSeconds(t *testing.T) {
	for v, ok := range map[string]bool{"0s": true, "5s": true, "15s": true, "16s": false, "-1s": false, "5": false} {
		c, _, err := config.Load("", []string{"WICKFRAME_SERVER_SHUTDOWN_DELAY=" + v}, nil)
		if (err == nil) != ok {
			t.Errorf("shutdownDelay %s: %v, want accepted: %v", v, err, ok)
		}
		if ok && c.ShutdownDelayDuration().String() != map[string]string{"0s": "0s", "5s": "5s", "15s": "15s"}[v] {
			t.Errorf("shutdownDelay %s = %s", v, c.ShutdownDelayDuration())
		}
	}
}

func TestTheConfigurationReferenceInTheDocsIsUpToDate(t *testing.T) {
	got, err := os.ReadFile(filepath.Join("..", "..", "docs", "guide", "configuration.md"))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(config.Reference(), string(got)); diff != "" {
		t.Errorf("docs/guide/configuration.md is not config.Reference(); run make generate (-want +got):\n%s", diff)
	}
}

func TestTrustedProxiesAreCIDRs(t *testing.T) {
	c, _, err := config.Load("", []string{"WICKFRAME_SERVER_TRUSTED_PROXIES=10.0.0.0/8,::1/128"}, nil)
	if err != nil || !slices.Equal(c.Server.TrustedProxies, []string{"10.0.0.0/8", "::1/128"}) {
		t.Errorf("trusted proxies = %q, %v", c.Server.TrustedProxies, err)
	}
	if c, _, _ := config.Load("", nil, nil); len(c.Server.TrustedProxies) != 0 {
		t.Errorf("default trusted proxies = %q, want none", c.Server.TrustedProxies)
	}
	if _, _, err := config.Load("", []string{"WICKFRAME_SERVER_TRUSTED_PROXIES=10.0.0.1"}, nil); err == nil || !strings.Contains(err.Error(), "want a CIDR") {
		t.Errorf("a bare address = %v, want a CIDR error", err)
	}
}

func TestMaxExportBarsIsAPositiveWholeNumber(t *testing.T) {
	if c, _, err := config.Load("", nil, nil); err != nil || c.Server.MaxExportBars != "5000000" {
		t.Errorf("default = %q, %v, want 5000000", c.Server.MaxExportBars, err)
	}
	for _, v := range []string{"0", "-1", "many"} {
		if _, _, err := config.Load("", []string{"WICKFRAME_SERVER_MAX_EXPORT_BARS=" + v}, nil); err == nil || !strings.Contains(err.Error(), "server.maxExportBars") {
			t.Errorf("%s: err = %v, want it to name server.maxExportBars", v, err)
		}
	}
}

func TestMaxImportMBIsAPositiveWholeNumber(t *testing.T) {
	if c, _, err := config.Load("", nil, nil); err != nil || c.Server.MaxImportMB != "1024" {
		t.Errorf("default = %q, %v, want 1024", c.Server.MaxImportMB, err)
	}
	for _, v := range []string{"0", "1.5", "1GiB"} {
		if _, _, err := config.Load("", []string{"WICKFRAME_SERVER_MAX_IMPORT_MB=" + v}, nil); err == nil || !strings.Contains(err.Error(), "server.maxImportMB") {
			t.Errorf("%s: %v, want refused", v, err)
		}
	}
}

func TestOIDCIsServerModeOnlyWithAnHTTPSIssuerAndExactCallbacks(t *testing.T) {
	server := []string{"WICKFRAME_MODE=server", "WICKFRAME_SECURITY_SECRET_KEY=x", "WICKFRAME_SERVER_LISTEN=0.0.0.0:7317", "WICKFRAME_SERVER_PUBLIC_URL=https://charts.example.com", "WICKFRAME_AUTH_OIDC_CLIENT_ID=wf"}
	c, _, err := config.Load("", append(server, "WICKFRAME_AUTH_OIDC_ISSUER=https://idp.example.com"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.RedirectURLs(); !slices.Equal(got, []string{"https://charts.example.com" + config.OIDCCallback}) {
		t.Errorf("default redirect URLs = %q", got)
	}
	if c.Auth.OIDC.CreateUsers {
		t.Error("users are made on first sign-in by default")
	}
	for _, env := range [][]string{
		{"WICKFRAME_AUTH_OIDC_ISSUER=https://idp.example.com", "WICKFRAME_AUTH_OIDC_CLIENT_ID=wf"},
		append(server, "WICKFRAME_AUTH_OIDC_ISSUER=http://idp.example.com"),
		append(server, "WICKFRAME_AUTH_OIDC_ISSUER=https://idp.example.com", "WICKFRAME_AUTH_OIDC_CLIENT_ID="),
		append(server, "WICKFRAME_AUTH_OIDC_ISSUER=https://idp.example.com", "WICKFRAME_AUTH_OIDC_REDIRECT_URLS=https://charts.example.com/callback"),
		append(server, "WICKFRAME_AUTH_OIDC_ISSUER=https://idp.example.com", "WICKFRAME_AUTH_OIDC_REDIRECT_URLS=https://charts.example.com"+config.OIDCCallback+"?next=x"),
		append(server[:3:3], "WICKFRAME_AUTH_OIDC_ISSUER=https://idp.example.com", "WICKFRAME_AUTH_OIDC_CLIENT_ID=wf"),
	} {
		if _, _, err := config.Load("", env, nil); err == nil || !strings.Contains(err.Error(), "auth.oidc") {
			t.Errorf("%q = %v, want an auth.oidc error", env, err)
		}
	}
}

func TestPasskeysDefaultToThePublicURLInServerMode(t *testing.T) {
	c, _, err := config.Load("", []string{"WICKFRAME_MODE=server", "WICKFRAME_SECURITY_SECRET_KEY=x", "WICKFRAME_SERVER_LISTEN=0.0.0.0:7317", "WICKFRAME_SERVER_PUBLIC_URL=https://charts.example.com:8443"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rp, origins := c.Passkeys(); rp != "charts.example.com" || !slices.Equal(origins, []string{"https://charts.example.com:8443"}) {
		t.Errorf("Passkeys = %q, %q", rp, origins)
	}
	c.Mode = config.ModePersonal
	if rp, _ := c.Passkeys(); rp != "" {
		t.Errorf("personal mode passkeys = %q, want off", rp)
	}
	c.Mode, c.Server.PublicURL = config.ModeServer, "https://192.0.2.1"
	if rp, _ := c.Passkeys(); rp != "" {
		t.Errorf("passkeys at an IP address = %q, want off", rp)
	}
}
