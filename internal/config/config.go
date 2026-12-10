// Package config locates and loads sublinear's configuration and state files.
package config

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-viper/mapstructure/v2"
	"github.com/knadh/koanf/parsers/toml/v2"
	"github.com/knadh/koanf/providers/env/v2"
	"github.com/knadh/koanf/providers/rawbytes"
	"github.com/knadh/koanf/v2"
)

// ErrInvalid marks a configuration file that exists but cannot be used.
var ErrInvalid = errors.New("invalid config")

// ErrNoHome is returned when a default location is needed and the home
// directory cannot be determined.
var ErrNoHome = errors.New("home directory unknown")

const appDir = "sublinear"

// DefaultUpstream is Linear's hosted MCP endpoint.
const DefaultUpstream = "https://mcp.linear.app/mcp"

// AppName names a Linear app on this machine. It is the stem of the app's
// token file, so it is restricted to characters that cannot leave the
// directory.
type AppName struct{ name string }

// ParseAppName accepts a name made of lower-case letters, digits, '-', '_',
// and '.', starting with a letter or digit. Anything else is [ErrInvalid].
func ParseAppName(s string) (AppName, error) {
	for i, r := range s {
		letterOrDigit := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if !letterOrDigit && (i == 0 || !strings.ContainsRune("-_.", r)) {
			return AppName{}, fmt.Errorf("%w: app name %q: use lower-case letters, digits, '-', '_', '.'", ErrInvalid, s)
		}
	}
	if s == "" {
		return AppName{}, fmt.Errorf("%w: app name is empty", ErrInvalid)
	}
	return AppName{name: s}, nil
}

func (a AppName) String() string { return a.name }

// Pattern is a valid [path.Match] pattern over tool names.
type Pattern struct{ glob string }

// ParsePattern checks the pattern's syntax. A malformed one is [ErrInvalid].
func ParsePattern(s string) (Pattern, error) {
	if _, err := path.Match(s, ""); err != nil {
		return Pattern{}, fmt.Errorf("%w: pattern %q: %v", ErrInvalid, s, err)
	}
	return Pattern{glob: s}, nil
}

// Matches reports whether the pattern matches the tool name.
func (p Pattern) Matches(tool string) bool {
	ok, _ := path.Match(p.glob, tool) //nolint:errcheck // the only error is a malformed pattern, which ParsePattern excludes
	return ok
}

func (p Pattern) String() string { return p.glob }

// Config is the effective configuration, as [Load] produces it.
type Config struct {
	// Upstream is the MCP endpoint the proxy forwards to.
	Upstream *url.URL
	// TokenFile holds the access token of the Linear app the proxy acts as.
	TokenFile string
	// ClientID is the OAuth client ID of the selected Linear app, if configured.
	ClientID string
	Tools    Tools
}

// Tools selects which upstream tools the proxy exposes: the person's own
// rules first, then sublinear's catalog. A tool neither knows is hidden.
type Tools struct {
	// Deny hides the matching tools.
	Deny []Pattern
	// Allow exposes the matching tools, even when a denial matches them.
	Allow []Pattern
}

// Exposes reports whether the tool called name is offered to the harness.
func (t Tools) Exposes(name string) bool {
	matches := func(p Pattern) bool { return p.Matches(name) }
	switch {
	case slices.ContainsFunc(t.Allow, matches):
		return true
	case slices.ContainsFunc(t.Deny, matches):
		return false
	default:
		exposed, _ := catalogDecision(name) // false for a tool the catalog has not reviewed
		return exposed
	}
}

// Reviewed reports whether someone has decided about the tool called name:
// it is in the catalog, or one of the person's rules names it.
func (t Tools) Reviewed(name string) bool {
	matches := func(p Pattern) bool { return p.Matches(name) }
	_, inCatalog := catalogDecision(name)
	return inCatalog || slices.ContainsFunc(t.Allow, matches) || slices.ContainsFunc(t.Deny, matches)
}

// Overrides are the settings given on the command line. Empty fields
// override nothing.
type Overrides struct {
	Upstream  string
	TokenFile string
	ClientID  string
}

// Source says where a session's configuration comes from.
type Source struct {
	// File is the TOML configuration file. It may be absent.
	File string
	// App names the Linear app whose token is used. It selects the default
	// token file and nothing else: the identity itself is whatever Linear
	// says the token belongs to.
	App AppName
	// Environ is the process environment, as [os.Environ] returns it.
	Environ []string
	// Overrides outrank the file and the environment.
	Overrides Overrides
	// Dirs locates the default token file.
	Dirs Dirs
}

type appSettings struct {
	ClientID string `koanf:"client_id"`
}

// settings is the shape of the configuration before it is parsed: what the
// file, the environment, and the command line may say.
type settings struct {
	Upstream  string `koanf:"upstream"`
	TokenFile string `koanf:"token_file"`
	Tools     struct {
		Deny  []string `koanf:"deny"`
		Allow []string `koanf:"allow"`
	} `koanf:"tools"`
	Apps map[string]appSettings `koanf:"apps"`
}

// envKeys maps the environment variables that carry settings to their keys.
// Other SUBLINEAR_ variables are not settings and are ignored.
func envKeys() map[string]string {
	return map[string]string{
		"SUBLINEAR_UPSTREAM":    "upstream",
		"SUBLINEAR_TOKEN_FILE":  "token_file",
		"SUBLINEAR_TOOLS_DENY":  "tools.deny",
		"SUBLINEAR_TOOLS_ALLOW": "tools.allow",
	}
}

// Load merges defaults, the file, the environment, and the command line, each
// overriding the one before, and parses the result. Every failure is
// [ErrInvalid]: an unreadable or malformed file, an unknown key, a malformed
// pattern, an upstream that is not an http(s) URL. A misspelled denial must
// not silently expose a tool.
func Load(src Source) (Config, error) {
	raw, err := gather(src)
	if err != nil {
		return Config{}, err
	}

	var cfg Config
	if cfg.Upstream, err = parseUpstream(cmp.Or(raw.Upstream, DefaultUpstream)); err != nil {
		return Config{}, err
	}
	if cfg.Tools.Deny, err = parsePatterns(raw.Tools.Deny); err != nil {
		return Config{}, err
	}
	if cfg.Tools.Allow, err = parsePatterns(raw.Tools.Allow); err != nil {
		return Config{}, err
	}
	for name := range raw.Apps {
		if _, err := ParseAppName(name); err != nil {
			return Config{}, err
		}
	}
	cfg.TokenFile = cmp.Or(raw.TokenFile, src.Dirs.TokenFile(src.App))
	cfg.ClientID = cmp.Or(
		strings.TrimSpace(src.Overrides.ClientID),
		strings.TrimSpace(lookupEnv(src.Environ, "SUBLINEAR_CLIENT_ID")),
		strings.TrimSpace(raw.Apps[src.App.String()].ClientID),
	)
	return cfg, nil
}

func lookupEnv(environ []string, key string) string {
	prefix := key + "="
	for _, entry := range environ {
		if val, ok := strings.CutPrefix(entry, prefix); ok {
			return val
		}
	}
	return ""
}

// gather collects the settings from every layer, without interpreting them.
func gather(src Source) (settings, error) {
	k := koanf.New(".")

	content, err := os.ReadFile(src.File)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return settings{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	default:
		if err := k.Load(rawbytes.Provider(content), toml.Parser()); err != nil {
			return settings{}, fmt.Errorf("%w: %s: %v", ErrInvalid, src.File, err)
		}
	}

	keys := envKeys()
	fromEnv := env.Provider(".", env.Opt{
		Prefix:      "SUBLINEAR_",
		EnvironFunc: func() []string { return src.Environ },
		TransformFunc: func(name, value string) (string, any) {
			key := keys[name]
			if strings.HasPrefix(key, "tools.") {
				return key, strings.Split(value, ",")
			}
			return key, value
		},
	})
	if err := k.Load(fromEnv, nil); err != nil {
		return settings{}, fmt.Errorf("%w: environment: %v", ErrInvalid, err)
	}
	for key, value := range map[string]string{"upstream": src.Overrides.Upstream, "token_file": src.Overrides.TokenFile} {
		if value == "" {
			continue
		}
		if err := k.Set(key, value); err != nil {
			return settings{}, fmt.Errorf("%w: flag %s: %v", ErrInvalid, key, err)
		}
	}

	var raw settings
	strict := koanf.UnmarshalConf{DecoderConfig: &mapstructure.DecoderConfig{
		Result:      &raw,
		TagName:     "koanf",
		ErrorUnused: true,
	}}
	if err := k.UnmarshalWithConf("", &raw, strict); err != nil {
		return settings{}, fmt.Errorf("%w: %s: %v", ErrInvalid, src.File, err)
	}
	return raw, nil
}

func parseUpstream(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("%w: upstream %q: %v", ErrInvalid, s, err)
	}
	if (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("%w: upstream %q: want an http(s) URL", ErrInvalid, s)
	}
	return u, nil
}

func parsePatterns(globs []string) ([]Pattern, error) {
	patterns := make([]Pattern, 0, len(globs))
	for _, g := range globs {
		p, err := ParsePattern(g)
		if err != nil {
			return nil, err
		}
		patterns = append(patterns, p)
	}
	return patterns, nil
}

// Dirs are the base directories the program keeps its files under, following
// the XDG Base Directory specification on every platform.
type Dirs struct {
	config string
	state  string
}

// ResolveDirs works out the base directories from the environment: getenv
// looks a variable up and home returns the home directory. An absolute
// XDG_CONFIG_HOME or XDG_STATE_HOME is used as is; the specification ignores
// relative values, and those fall back to the defaults under the home
// directory. The error is [ErrNoHome] when a default is needed and home fails.
func ResolveDirs(getenv func(string) string, home func() (string, error)) (Dirs, error) {
	base := func(env, fallback string) (string, error) {
		if dir := getenv(env); filepath.IsAbs(dir) {
			return dir, nil
		}
		h, err := home()
		if err != nil {
			return "", fmt.Errorf("%w: %v", ErrNoHome, err)
		}
		return filepath.Join(h, fallback), nil
	}
	cfg, err := base("XDG_CONFIG_HOME", ".config")
	if err != nil {
		return Dirs{}, err
	}
	state, err := base("XDG_STATE_HOME", filepath.Join(".local", "state"))
	if err != nil {
		return Dirs{}, err
	}
	return Dirs{config: filepath.Join(cfg, appDir), state: filepath.Join(state, appDir)}, nil
}

// ConfigFile is the default configuration file, sublinear/config.toml under
// the configuration base.
func (d Dirs) ConfigFile() string { return filepath.Join(d.config, "config.toml") }

// TokenDir is where the default token files live, sublinear under the state base.
func (d Dirs) TokenDir() string { return d.state }

// TokenFile is the default access-token file for app, <app>.token in [Dirs.TokenDir].
func (d Dirs) TokenFile(app AppName) string {
	return filepath.Join(d.state, app.String()+".token")
}
