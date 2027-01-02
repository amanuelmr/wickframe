// SPDX-License-Identifier: AGPL-3.0-only

package config

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/knadh/koanf/maps"
	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/v2"
)

// Config is Wickframe's configuration (13-deployment §2.2).
type Config struct {
	Mode     string   `koanf:"mode"`
	Server   Server   `koanf:"server"`
	DataDir  string   `koanf:"dataDir"`
	Database Database `koanf:"database"`
	// Sources are the connectors of the data sources stored on the first start.
	Sources  []string `koanf:"sources"`
	Security Security `koanf:"security"`
	Auth     Auth     `koanf:"auth"`
	Log      Log      `koanf:"log"`
	Notify   Notify   `koanf:"notify"`
	Scripts  Scripts  `koanf:"scripts"`
}

// Server is where the server listens and what it is called.
type Server struct {
	Listen    string `koanf:"listen"`
	PublicURL string `koanf:"publicURL"`
	// TrustedProxies are the CIDRs of the reverse proxies whose
	// X-Forwarded-For names the client.
	TrustedProxies []string `koanf:"trustedProxies"`
	// ShutdownDelay is how long /readyz answers 503 on shutdown before the
	// listener closes, so a load balancer stops sending requests first.
	ShutdownDelay string `koanf:"shutdownDelay"`
	// MaxImportMB caps a candle file uploaded in server mode, in MiB.
	MaxImportMB string `koanf:"maxImportMB"`
	// MaxExportBars caps the bars of one candle export.
	MaxExportBars string `koanf:"maxExportBars"`
	Admin         struct {
		Listen string `koanf:"listen"`
	} `koanf:"admin"`
}

// Database is the store and how it is migrated.
type Database struct {
	Driver  string `koanf:"driver"`
	Migrate bool   `koanf:"migrate"`
	SQLite  struct {
		Path string `koanf:"path"`
	} `koanf:"sqlite"`
	Postgres struct {
		DSN string `koanf:"dsn"`
	} `koanf:"postgres"`
}

// Security holds the master key that seals stored credentials.
type Security struct {
	SecretKey     string `koanf:"secretKey"`
	SecretKeyFile string `koanf:"secretKeyFile"`
}

// Auth is how server mode signs users in (ADR-0014).
type Auth struct {
	Session struct {
		IdleTimeout string `koanf:"idleTimeout"`
		Lifetime    string `koanf:"lifetime"`
	} `koanf:"session"`
	OIDC struct {
		Issuer       string   `koanf:"issuer"`
		ClientID     string   `koanf:"clientID"`
		ClientSecret string   `koanf:"clientSecret"`
		Name         string   `koanf:"name"`
		Scopes       []string `koanf:"scopes"`
		// RedirectURLs are the only callback URLs sent to the issuer.
		RedirectURLs   []string `koanf:"redirectURLs"`
		CreateUsers    bool     `koanf:"createUsers"`
		AllowedDomains []string `koanf:"allowedDomains"`
	} `koanf:"oidc"`
	Passkeys struct {
		RPID    string   `koanf:"rpID"`
		Origins []string `koanf:"origins"`
	} `koanf:"passkeys"`
}

// OIDCCallback is the path of the OpenID Connect redirect URL.
const OIDCCallback = "/api/v1/session/oidc/callback"

// RedirectURLs returns auth.oidc.redirectURLs, or the callback at
// server.publicURL when none are set.
func (c Config) RedirectURLs() []string {
	if len(c.Auth.OIDC.RedirectURLs) > 0 || c.Server.PublicURL == "" {
		return c.Auth.OIDC.RedirectURLs
	}
	return []string{strings.TrimSuffix(c.Server.PublicURL, "/") + OIDCCallback}
}

// Passkeys returns the WebAuthn relying party ID and origins: those set, or
// else server.publicURL's host and origin. An empty ID turns passkeys off.
func (c Config) Passkeys() (string, []string) {
	rpID, origins := c.Auth.Passkeys.RPID, c.Auth.Passkeys.Origins
	if u, err := url.Parse(c.Server.PublicURL); err == nil && u.Host != "" {
		if net.ParseIP(u.Hostname()) == nil { // a relying party ID is a domain
			rpID = cmp.Or(rpID, u.Hostname())
		}
		if len(origins) == 0 {
			origins = []string{u.Scheme + "://" + u.Host}
		}
	}
	if c.Mode != ModeServer || len(origins) == 0 {
		return "", nil
	}
	return rpID, origins
}

// Notify configures notification delivery.
type Notify struct {
	AllowPrivateHosts []string `koanf:"allowPrivateHosts"`
}

// Scripts bounds users' scripts (ADR-0018), in whole numbers.
type Scripts struct {
	StepsPerBar     string `koanf:"stepsPerBar"`
	StepsPerHistory string `koanf:"stepsPerHistory"`
	MaxStateValues  string `koanf:"maxStateValues"`
	WorkerMemoryMB  string `koanf:"workerMemoryMB"`
}

// Log is how the server logs.
type Log struct {
	Level  string `koanf:"level"`
	Format string `koanf:"format"`
}

// MaxShutdownDelay is the most server.shutdownDelay may be, leaving the rest
// of the 30 s shutdown budget (NFR-REL-04) to draining and stopping.
const MaxShutdownDelay = 15 * time.Second

// ShutdownDelayDuration returns server.shutdownDelay, which validation has
// checked.
func (c Config) ShutdownDelayDuration() time.Duration {
	d, _ := time.ParseDuration(c.Server.ShutdownDelay)
	return d
}

// Modes.
const (
	ModePersonal = "personal"
	ModeServer   = "server"
)

// A key is one setting. Its environment variable is Env(name).
type key struct {
	name   string
	def    any    // a string, bool or []string, which is the key's type
	flag   string // the serve flag that sets it, if any
	secret bool   // never printed
	file   bool   // also read from the file named by Env(name)+"_FILE"
	doc    string // one sentence for the configuration reference
}

var keys = []key{
	{name: "mode", def: ModePersonal, doc: "`personal` or `server`; server mode requires a secret key."},
	{name: "server.listen", def: "127.0.0.1:7317", flag: "addr", doc: "The address to listen on; a loopback address in personal mode, which has no sign-in."},
	{name: "server.publicURL", def: "", flag: "public-url", doc: "The URL browsers use, such as behind a reverse proxy; the only `Host` answered and `Origin` allowed."},
	{name: "server.trustedProxies", def: []string{}, doc: "The CIDRs of reverse proxies, comma-separated, such as `172.16.0.0/12`: a request from one is from the client its `X-Forwarded-For` names, so each client has its own sign-in limit."},
	{name: "server.shutdownDelay", def: "0s", doc: "Up to `15s`: on SIGTERM, `/readyz` answers 503 this long before the listener closes, so a load balancer stops first."},
	{name: "server.maxImportMB", def: "1024", doc: "Server mode: the largest candle file an admin may upload to import, in MiB; personal mode takes any size."},
	{name: "server.maxExportBars", def: "5000000", doc: "The most bars one candle export may hold, in CSV or Parquet; a larger range is refused before anything is sent."},
	{name: "server.admin.listen", def: "", doc: "A second address, such as `127.0.0.1:7318`, that then serves `/metrics` instead of the main listener."},
	{name: "dataDir", def: "", flag: "data-dir", doc: "The data directory; by default `$XDG_DATA_HOME/wickframe`, `~/Library/Application Support/Wickframe` or `%LocalAppData%\\Wickframe`."},
	{name: "database.driver", def: "sqlite", doc: "`sqlite` or `postgres`."},
	{name: "database.migrate", def: true, doc: "Migrates the schema at start; `false` refuses to start if the schema is not the binary's."},
	{name: "database.sqlite.path", def: "", doc: "The SQLite file; by default `wickframe.db` in the data directory."},
	{name: "database.postgres.dsn", def: "", secret: true, file: true, doc: "The PostgreSQL connection string."},
	{name: "sources", def: []string{"binance"}, flag: "sources", doc: "The connectors stored as data sources on the first start, comma-separated; ignored once sources are stored."},
	{name: "security.secretKey", def: "", secret: true, doc: "The base64 key that seals data source credentials; personal mode generates one in the data directory if no key is set."},
	{name: "security.secretKeyFile", def: "", doc: "A file holding the secret key, instead of `security.secretKey`."},
	{name: "auth.session.idleTimeout", def: "168h", doc: "Server mode: a session unused this long ends."},
	{name: "auth.session.lifetime", def: "720h", doc: "Server mode: a session ends this long after sign-in, used or not."},
	{name: "auth.oidc.issuer", def: "", doc: "Server mode: the URL of the OpenID Connect issuer to offer single sign-on with, exactly as its ID tokens name it; none turns it off."},
	{name: "auth.oidc.clientID", def: "", doc: "The client ID registered at the issuer."},
	{name: "auth.oidc.clientSecret", def: "", secret: true, file: true, doc: "The client secret registered at the issuer."},
	{name: "auth.oidc.name", def: "single sign-on", doc: "What the sign-in button calls the issuer, such as `Google`."},
	{name: "auth.oidc.scopes", def: []string{"openid", "email", "profile"}, doc: "The scopes asked for, comma-separated; `openid` is always asked for."},
	{name: "auth.oidc.redirectURLs", def: []string{}, doc: "The callback URLs registered at the issuer, comma-separated, each ending in `" + OIDCCallback + "`; by default the one at `server.publicURL`. A sign-in uses the one of the request's origin, exactly."},
	{name: "auth.oidc.createUsers", def: false, doc: "Makes a member on the first sign-in of an identity linked to no user; otherwise an admin or the user links it."},
	{name: "auth.oidc.allowedDomains", def: []string{}, doc: "With `auth.oidc.createUsers`, makes members only of verified emails at these domains, comma-separated."},
	{name: "auth.passkeys.rpID", def: "", doc: "Server mode: the WebAuthn relying party ID, a domain; by default the host of `server.publicURL`. Passkeys stay off without one."},
	{name: "auth.passkeys.origins", def: []string{}, doc: "The origins passkeys are used from, comma-separated; by default that of `server.publicURL`."},
	{name: "notify.allowPrivateHosts", def: []string{}, doc: "The CIDRs, comma-separated, such as `192.168.1.20/32`, that notification channels may reach though they are not public; cloud metadata addresses never."},
	{name: "scripts.stepsPerBar", def: "100000", doc: "The most Starlark steps a script may take on one bar; past it, the script is disabled."},
	{name: "scripts.stepsPerHistory", def: "2000000000", doc: "The most steps a script may take computing one history range."},
	{name: "scripts.maxStateValues", def: "10000", doc: "The most values a script's state may hold after a bar."},
	{name: "scripts.workerMemoryMB", def: "512", doc: "The memory of each user's script worker, in MiB: past half of it the running script is stopped, and past all of it the worker ends."},
	{name: "log.level", def: "info", doc: "`debug`, `info`, `warn` or `error`."},
	{name: "log.format", def: "auto", doc: "`json`, `text`, or `auto`: text on a terminal, JSON otherwise."},
}

// TestEnvPrefix starts the environment variables reserved for tests, which
// the server ignores.
const TestEnvPrefix = "WICKFRAME_TEST_"

// ConfigEnv names the config file, like the --config flag.
const ConfigEnv = "WICKFRAME_CONFIG"

// Env returns a key's environment variable: WICKFRAME_ and the key in upper
// case, with _ for each dot and before each word of a camelCase name, so
// server.publicURL is WICKFRAME_SERVER_PUBLIC_URL.
func Env(name string) string {
	var b strings.Builder
	b.WriteString("WICKFRAME_")
	prev := rune(0)
	for _, r := range name {
		switch {
		case r == '.':
			b.WriteByte('_')
		case unicode.IsUpper(r) && unicode.IsLower(prev):
			b.WriteByte('_')
			b.WriteRune(r)
		default:
			b.WriteRune(unicode.ToUpper(r))
		}
		prev = r
	}
	return b.String()
}

// Flags maps each serve flag to its key.
func Flags() map[string]string {
	m := map[string]string{}
	for _, k := range keys {
		if k.flag != "" {
			m[k.flag] = k.name
		}
	}
	return m
}

// Origins says, for each key, its value and where it came from: "default",
// a file, an environment variable or a flag.
type Origins struct {
	values map[string]any
	from   map[string]string
}

// From returns where a key's value came from.
func (o Origins) From(name string) string { return o.from[name] }

// Load merges the defaults, the config file (if file is not ""), the
// WICKFRAME_ variables in environ and the flags set, each over the one
// before, and validates the result. Flags are keyed by key name.
func Load(file string, environ []string, flags map[string]any) (Config, Origins, error) {
	layers := []layer{{"default", defaults()}}
	if file != "" {
		l, err := fileLayer(file)
		if err != nil {
			return Config{}, Origins{}, err
		}
		layers = append(layers, l)
	}
	env, err := envLayers(environ)
	if err != nil {
		return Config{}, Origins{}, err
	}
	layers = append(layers, env...)
	for name, v := range flags {
		layers = append(layers, layer{"--" + byName(name).flag, map[string]any{name: v}})
	}

	k := koanf.New(".")
	o := Origins{from: map[string]string{}}
	for _, l := range layers {
		if err := l.check(); err != nil {
			return Config{}, Origins{}, err
		}
		if err := k.Load(confmap.Provider(l.values, "."), nil); err != nil {
			return Config{}, Origins{}, fmt.Errorf("config from %s: %w", l.origin, err)
		}
		for name := range l.values {
			o.from[name] = l.origin
		}
	}
	if k.String("dataDir") == "" {
		dir, err := DefaultDataDir()
		if err != nil {
			return Config{}, Origins{}, err
		}
		_ = k.Set("dataDir", dir)
	}
	var c Config
	if err := k.Unmarshal("", &c); err != nil {
		return Config{}, Origins{}, fmt.Errorf("config: %w", err)
	}
	o.values = k.All()
	return c, o, c.validate(o)
}

// A layer is the values one origin sets, by key name.
type layer struct {
	origin string
	values map[string]any
}

func defaults() map[string]any {
	m := map[string]any{}
	for _, k := range keys {
		m[k.name] = k.def
	}
	return m
}

func fileLayer(file string) (layer, error) {
	b, err := os.ReadFile(file) //nolint:gosec // the config file the operator named
	if err != nil {
		return layer{}, fmt.Errorf("config file: %w", err)
	}
	nested, err := yaml.Parser().Unmarshal(b)
	if err != nil {
		return layer{}, fmt.Errorf("config file %s: %w", file, err)
	}
	flat, _ := maps.Flatten(nested, nil, ".")
	return layer{file, flat}, nil
}

// envLayers returns a layer for each WICKFRAME_ variable, refusing one that
// names no key.
func envLayers(environ []string) ([]layer, error) {
	byEnv := map[string]key{}
	for _, k := range keys {
		byEnv[Env(k.name)] = k
	}
	var out []layer
	for _, kv := range environ {
		name, v, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(name, "WICKFRAME_") || strings.HasPrefix(name, TestEnvPrefix) || name == ConfigEnv {
			continue
		}
		if k, ok := byEnv[name]; ok {
			out = append(out, layer{name, map[string]any{k.name: envValue(k, v)}})
			continue
		}
		if k, ok := byEnv[strings.TrimSuffix(name, "_FILE")]; ok && k.file {
			b, err := os.ReadFile(v) //nolint:gosec // the secret file the operator named
			if err != nil {
				return nil, fmt.Errorf("%s (from %s): %w", k.name, name, err)
			}
			out = append(out, layer{name, map[string]any{k.name: strings.TrimSpace(string(b))}})
			continue
		}
		return nil, fmt.Errorf("%s is not a Wickframe setting: see 13-deployment §2.2 for the variables (%s… is reserved for tests)", name, TestEnvPrefix)
	}
	return out, nil
}

func envValue(k key, v string) any {
	if _, ok := k.def.([]string); ok {
		return strings.Split(v, ",")
	}
	return v
}

func byName(name string) key {
	i := slices.IndexFunc(keys, func(k key) bool { return k.name == name })
	if i < 0 {
		return key{name: name}
	}
	return keys[i]
}

// check refuses a key the layer sets that does not exist, or a value of the
// wrong type, converting strings from the environment to the key's type.
func (l layer) check() error {
	for name, v := range l.values {
		k := byName(name)
		if k.def == nil {
			return fmt.Errorf("%s (from %s) is not a Wickframe setting", name, l.origin)
		}
		var ok bool
		switch k.def.(type) {
		case string:
			_, ok = v.(string)
		case bool:
			if s, isString := v.(string); isString {
				b, err := strconv.ParseBool(s)
				if err == nil {
					l.values[name] = b
				}
				ok = err == nil
			} else {
				_, ok = v.(bool)
			}
		case []string:
			switch vs := v.(type) {
			case []string:
				ok = true
			case []any:
				out := make([]string, len(vs))
				ok = true // an empty list stores no data sources
				for i, e := range vs {
					out[i], ok = e.(string)
					if !ok {
						break
					}
				}
				l.values[name] = out
			}
		}
		if !ok {
			return fmt.Errorf("%s %v (from %s): want %s", name, v, l.origin, typeName(k.def))
		}
	}
	return nil
}

func typeName(v any) string {
	switch v.(type) {
	case bool:
		return "true or false"
	case []string:
		return "a list of strings"
	}
	return "a string"
}

func (c Config) validate(o Origins) error {
	bad := func(name string, v any, problem string) error {
		return fmt.Errorf("%s %q (from %s): %s", name, fmt.Sprint(v), o.from[name], problem)
	}
	var errs []error
	if c.Mode != ModePersonal && c.Mode != ModeServer {
		errs = append(errs, bad("mode", c.Mode, "want personal or server"))
	}
	for _, name := range []string{"server.listen", "server.admin.listen"} {
		a := o.values[name].(string) //nolint:forcetypeassert // checked by layer.check
		if name == "server.admin.listen" && a == "" {
			continue
		}
		host, _, err := net.SplitHostPort(a)
		if name == "server.listen" && c.Mode == ModeServer {
			if err != nil {
				errs = append(errs, bad(name, a, "want a host:port, such as 0.0.0.0:7317"))
			}
			continue
		}
		if ip := net.ParseIP(host); err == nil && host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			err = errors.New("not loopback")
		}
		if err != nil {
			why := "personal mode has no sign-in, so it listens only on loopback; server mode listens anywhere"
			if name == "server.admin.listen" {
				why = "it has no sign-in, so it listens only on loopback"
			}
			errs = append(errs, bad(name, a, "want a loopback host:port, such as 127.0.0.1:7317 or localhost:7317: "+why))
		}
	}
	if u := c.Server.PublicURL; u != "" {
		if p, err := url.Parse(u); err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
			errs = append(errs, bad("server.publicURL", u, "want an http or https URL"))
		}
	}
	for _, p := range c.Server.TrustedProxies {
		if _, err := netip.ParsePrefix(p); err != nil {
			errs = append(errs, bad("server.trustedProxies", p, "want a CIDR, such as 10.0.0.0/8 or ::1/128"))
		}
	}
	for _, p := range c.Notify.AllowPrivateHosts {
		if _, err := netip.ParsePrefix(p); err != nil {
			errs = append(errs, bad("notify.allowPrivateHosts", p, "want a CIDR, such as 192.168.1.20/32"))
		}
	}
	if n, err := strconv.ParseInt(c.Server.MaxImportMB, 10, 32); err != nil || n <= 0 {
		errs = append(errs, bad("server.maxImportMB", c.Server.MaxImportMB, "want a whole number of MiB, such as 1024"))
	}
	if n, err := strconv.ParseInt(c.Server.MaxExportBars, 10, 32); err != nil || n <= 0 {
		errs = append(errs, bad("server.maxExportBars", c.Server.MaxExportBars, "want a whole number of bars, such as 5000000"))
	}
	for _, k := range []struct {
		name, v string
		least   int64
	}{
		{"scripts.stepsPerBar", c.Scripts.StepsPerBar, 1},
		{"scripts.stepsPerHistory", c.Scripts.StepsPerHistory, 1},
		{"scripts.maxStateValues", c.Scripts.MaxStateValues, 1},
		{"scripts.workerMemoryMB", c.Scripts.WorkerMemoryMB, 64},
	} {
		if n, err := strconv.ParseInt(k.v, 10, 64); err != nil || n < k.least {
			errs = append(errs, bad(k.name, k.v, fmt.Sprintf("want a whole number of at least %d", k.least)))
		}
	}
	if d, err := time.ParseDuration(c.Server.ShutdownDelay); err != nil || d < 0 || d > MaxShutdownDelay {
		errs = append(errs, bad("server.shutdownDelay", c.Server.ShutdownDelay, "want a duration from 0s to "+MaxShutdownDelay.String()+", such as 5s"))
	}
	idle, errIdle := time.ParseDuration(c.Auth.Session.IdleTimeout)
	if errIdle != nil || idle <= 0 {
		errs = append(errs, bad("auth.session.idleTimeout", c.Auth.Session.IdleTimeout, "want a positive duration, such as 168h"))
	}
	if life, err := time.ParseDuration(c.Auth.Session.Lifetime); err != nil || life <= 0 || errIdle == nil && life < idle {
		errs = append(errs, bad("auth.session.lifetime", c.Auth.Session.Lifetime, "want a positive duration no shorter than auth.session.idleTimeout, such as 720h"))
	}
	if oc := c.Auth.OIDC; oc.Issuer != "" {
		if c.Mode != ModeServer {
			errs = append(errs, bad("auth.oidc.issuer", oc.Issuer, "server mode only: personal mode has no sign-in"))
		}
		if !webURL(oc.Issuer, true) {
			errs = append(errs, bad("auth.oidc.issuer", oc.Issuer, "want an https URL"))
		}
		if oc.ClientID == "" {
			errs = append(errs, fmt.Errorf("auth.oidc.clientID (from %s): required with auth.oidc.issuer", o.from["auth.oidc.clientID"]))
		}
		urls := c.RedirectURLs()
		if len(urls) == 0 {
			errs = append(errs, fmt.Errorf("auth.oidc.redirectURLs (from %s): required with auth.oidc.issuer when server.publicURL is not set", o.from["auth.oidc.redirectURLs"]))
		}
		for _, u := range urls {
			if p, err := url.Parse(u); err != nil || !webURL(u, false) || p.Path != OIDCCallback || p.RawQuery != "" || p.Fragment != "" {
				errs = append(errs, bad("auth.oidc.redirectURLs", u, "want an http or https URL ending in "+OIDCCallback))
			}
		}
	}
	switch c.Database.Driver {
	case "sqlite":
	case "postgres":
		if c.Database.Postgres.DSN == "" {
			errs = append(errs, fmt.Errorf("database.postgres.dsn (from %s): required with database.driver postgres", o.from["database.postgres.dsn"]))
		}
	default:
		errs = append(errs, bad("database.driver", c.Database.Driver, "want sqlite or postgres"))
	}
	if !slices.Contains([]string{"debug", "info", "warn", "error"}, c.Log.Level) {
		errs = append(errs, bad("log.level", c.Log.Level, "want debug, info, warn or error"))
	}
	if !slices.Contains([]string{"auto", "text", "json"}, c.Log.Format) {
		errs = append(errs, bad("log.format", c.Log.Format, "want auto, text or json"))
	}
	return errors.Join(errs...)
}

// webURL reports whether u is an absolute http or https URL without
// credentials; if secure, http only for a loopback host.
func webURL(u string, secure bool) bool {
	p, err := url.Parse(u)
	if err != nil || p.Host == "" || p.User != nil {
		return false
	}
	ip := net.ParseIP(p.Hostname())
	return p.Scheme == "https" || p.Scheme == "http" && (!secure || p.Hostname() == "localhost" || ip != nil && ip.IsLoopback())
}

// Reference returns the configuration reference page, in Markdown, which
// `wickframe config docs` prints and docs/guide/configuration.md holds.
func Reference() string {
	var b strings.Builder
	b.WriteString(`# Configuration reference

<!-- Generated by wickframe config docs from internal/config; edit the keys there and run make generate. -->

Wickframe needs no configuration file. Each key below can be set in the file
named by ` + "`--config`" + ` or ` + "`WICKFRAME_CONFIG`" + ` (YAML, keys nested at their dots), by its
environment variable, or by its flag. A flag beats the environment, which beats
the file, which beats the default ([deployment §2.1](../architecture/13-deployment.md#21-sources-and-precedence)).
Lists are comma-separated in the environment. An unknown key is an error.
` + "`wickframe config validate`" + ` checks a configuration, and ` + "`wickframe config print`" + `
shows each value and where it came from, but never a secret's value.

| Key | Environment variable | Flag | Default | |
|---|---|---|---|---|
`)
	for _, k := range keys {
		env := "`" + Env(k.name) + "`"
		if k.file {
			env += ", or a file named by `" + Env(k.name) + "_FILE`"
		}
		flag := ""
		if k.flag != "" {
			flag = "`--" + k.flag + "`"
		}
		def := fmt.Sprint(k.def)
		if vs, ok := k.def.([]string); ok {
			def = strings.Join(vs, ",")
		}
		if def != "" {
			def = "`" + def + "`"
		}
		doc := k.doc
		if k.secret {
			doc += " Secret: never printed."
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s | %s |\n", k.name, env, flag, def, doc)
	}
	return b.String()
}

// Print returns each key, its value and its origin, one per line, showing
// only whether a secret is set.
func (o Origins) Print() string {
	var b strings.Builder
	for _, k := range keys {
		v := o.values[k.name]
		if k.secret && v != "" {
			v = "(set)"
		}
		if vs, ok := v.([]string); ok {
			v = strings.Join(vs, ",")
		}
		fmt.Fprintf(&b, "%s: %v  # %s\n", k.name, v, o.from[k.name])
	}
	return b.String()
}
