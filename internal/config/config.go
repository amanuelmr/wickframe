// SPDX-License-Identifier: AGPL-3.0-only

package config

import (
	"errors"
	"fmt"
	"net"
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
	Log      Log      `koanf:"log"`
}

// Server is where the server listens and what it is called.
type Server struct {
	Listen    string `koanf:"listen"`
	PublicURL string `koanf:"publicURL"`
	// AllowRemote lifts the loopback rule for Listen, for a container whose
	// port is published on the host's loopback (11-security T1).
	AllowRemote bool `koanf:"allowRemote"`
	// ShutdownDelay is how long /readyz answers 503 on shutdown before the
	// listener closes, so a load balancer stops sending requests first.
	ShutdownDelay string `koanf:"shutdownDelay"`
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
}

var keys = []key{
	{name: "mode", def: ModePersonal},
	{name: "server.listen", def: "127.0.0.1:7317", flag: "addr"},
	{name: "server.publicURL", def: "", flag: "public-url"},
	{name: "server.allowRemote", def: false},
	{name: "server.shutdownDelay", def: "0s"},
	{name: "server.admin.listen", def: ""},
	{name: "dataDir", def: "", flag: "data-dir"},
	{name: "database.driver", def: "sqlite"},
	{name: "database.migrate", def: true},
	{name: "database.sqlite.path", def: ""},
	{name: "database.postgres.dsn", def: "", secret: true, file: true},
	{name: "sources", def: []string{"binance"}, flag: "sources"},
	{name: "security.secretKey", def: "", secret: true},
	{name: "security.secretKeyFile", def: ""},
	{name: "log.level", def: "info"},
	{name: "log.format", def: "auto"},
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
		if name == "server.listen" && c.Server.AllowRemote {
			if err != nil {
				errs = append(errs, bad(name, a, "want a host:port, such as 0.0.0.0:7317"))
			}
			continue
		}
		if ip := net.ParseIP(host); err == nil && host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			err = errors.New("not loopback")
		}
		if err != nil {
			errs = append(errs, bad(name, a, "want a loopback host:port, such as 127.0.0.1:7317 or localhost:7317: until Wickframe has sign-in it listens only on loopback"))
		}
	}
	if u := c.Server.PublicURL; u != "" {
		if p, err := url.Parse(u); err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
			errs = append(errs, bad("server.publicURL", u, "want an http or https URL"))
		}
	}
	if d, err := time.ParseDuration(c.Server.ShutdownDelay); err != nil || d < 0 || d > MaxShutdownDelay {
		errs = append(errs, bad("server.shutdownDelay", c.Server.ShutdownDelay, "want a duration from 0s to "+MaxShutdownDelay.String()+", such as 5s"))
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
