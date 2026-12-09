package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Nagato-Yuzuru/sublinear/internal/config"
)

func agy(t *testing.T) config.AppName {
	t.Helper()
	app, err := config.ParseAppName("agy")
	if err != nil {
		t.Fatalf("ParseAppName: %v", err)
	}
	return app
}

func write(t *testing.T, content string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return file
}

func TestExposes(t *testing.T) {
	t.Parallel()

	cfg, err := config.Load(config.Source{App: agy(t), File: write(t, `
[tools]
deny  = ["save_project", "merge_*"]
allow = ["delete_comment"]
`)})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	tests := map[string]bool{
		"save_issue":        true,
		"save_project":      false, // configured denial
		"merge_diff":        false, // configured pattern
		"delete_attachment": false, // built-in denial
		"delete_comment":    true,  // allow outranks the built-in denial
	}
	for name, want := range tests {
		if got := cfg.Tools.Exposes(name); got != want {
			t.Errorf("Exposes(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestLoadMissingFileIsDefault(t *testing.T) {
	t.Parallel()

	cfg, err := config.Load(config.Source{App: agy(t), File: filepath.Join(t.TempDir(), "absent.toml")})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Tools.Exposes("save_issue") || cfg.Tools.Exposes("delete_comment") {
		t.Errorf("default config does not apply the built-in rules")
	}
}

func TestLoadRejects(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"syntax error":         `[tools`,
		"unknown key":          "[tools]\ndenny = [\"x\"]\n",
		"top-level client_id":  "client_id = \"nope\"\n",
		"secret in app config": "[apps.agy]\nclient_secret = \"nope\"\n",
		"invalid app name":     "[apps.Bad]\nclient_id = \"x\"\n",
		"malformed pattern":    "[tools]\ndeny = [\"[\"]\n",
		"upstream not a URL":   "upstream = \"mcp.linear.app\"\n",
		"upstream not http":    "upstream = \"file:///etc/passwd\"\n",
	}
	for name, content := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := config.Load(config.Source{App: agy(t), File: write(t, content)}); !errors.Is(err, config.ErrInvalid) {
				t.Errorf("err = %v, want ErrInvalid", err)
			}
		})
	}
}

// dirs resolves base directories from a fixed environment with home /home/u.
func dirs(t *testing.T, env map[string]string) config.Dirs {
	t.Helper()
	d, err := config.ResolveDirs(func(k string) string { return env[k] }, func() (string, error) { return "/home/u", nil })
	if err != nil {
		t.Fatalf("ResolveDirs: %v", err)
	}
	return d
}

func TestResolveDirsFollowsXDG(t *testing.T) {
	t.Parallel()

	d := dirs(t, map[string]string{"XDG_CONFIG_HOME": "/x/config", "XDG_STATE_HOME": "relative/ignored"})
	if got := d.ConfigFile(); got != "/x/config/sublinear/config.toml" {
		t.Errorf("ConfigFile = %q", got)
	}
	if got := d.TokenFile(agy(t)); got != "/home/u/.local/state/sublinear/agy.token" {
		t.Errorf("TokenFile = %q", got)
	}
	if got := d.TokenDir(); got != "/home/u/.local/state/sublinear" {
		t.Errorf("TokenDir = %q", got)
	}
}

func TestResolveDirsNeedsHomeOnlyForDefaults(t *testing.T) {
	t.Parallel()

	errHome := errors.New("no home")
	noHome := func() (string, error) { return "", errHome }
	env := map[string]string{"XDG_CONFIG_HOME": "/c", "XDG_STATE_HOME": "/s"}

	if _, err := config.ResolveDirs(func(k string) string { return env[k] }, noHome); err != nil {
		t.Errorf("ResolveDirs with both bases set = %v, want success without a home directory", err)
	}
	if _, err := config.ResolveDirs(func(string) string { return "" }, noHome); !errors.Is(err, config.ErrNoHome) {
		t.Errorf("ResolveDirs without bases or home = %v, want ErrNoHome", err)
	}
}

func TestLoadLayers(t *testing.T) {
	t.Parallel()
	state := dirs(t, map[string]string{"XDG_STATE_HOME": "/state"})

	file := write(t, "upstream = \"https://file.example/mcp\"\n[tools]\ndeny = [\"from_file\"]\n")

	tests := []struct {
		name string
		src  config.Source
		want struct{ Upstream, TokenFile string }
	}{
		{
			name: "defaults",
			src:  config.Source{App: agy(t), Dirs: state, File: "/absent.toml"},
			want: struct{ Upstream, TokenFile string }{Upstream: config.DefaultUpstream, TokenFile: "/state/sublinear/agy.token"},
		},
		{
			name: "file overrides defaults",
			src:  config.Source{App: agy(t), Dirs: state, File: file},
			want: struct{ Upstream, TokenFile string }{Upstream: "https://file.example/mcp", TokenFile: "/state/sublinear/agy.token"},
		},
		{
			name: "environment overrides file and ignores non-settings",
			src: config.Source{App: agy(t), Dirs: state, File: file, Environ: []string{
				"SUBLINEAR_UPSTREAM=https://env.example/mcp",
				"SUBLINEAR_TOOLS_DENY=a,b_*",
				"SUBLINEAR_CLIENT_SECRET=never-a-setting",
			}},
			want: struct{ Upstream, TokenFile string }{Upstream: "https://env.example/mcp", TokenFile: "/state/sublinear/agy.token"},
		},
		{
			name: "flags override environment",
			src: config.Source{
				App: agy(t), File: file,
				Environ:   []string{"SUBLINEAR_UPSTREAM=https://env.example/mcp"},
				Overrides: config.Overrides{Upstream: "https://flag.example/mcp", TokenFile: "/t"},
			},
			want: struct{ Upstream, TokenFile string }{Upstream: "https://flag.example/mcp", TokenFile: "/t"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := config.Load(tc.src)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got.Upstream.String() != tc.want.Upstream || got.TokenFile != tc.want.TokenFile {
				t.Errorf("Load = %+v, want upstream %q and token file %q", got, tc.want.Upstream, tc.want.TokenFile)
			}
		})
	}

	got, err := config.Load(tests[2].src)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Tools.Exposes("a") || got.Tools.Exposes("b_x") || !got.Tools.Exposes("from_file") {
		t.Errorf("SUBLINEAR_TOOLS_DENY did not replace the file's denials: %+v", got.Tools)
	}
}

func TestParseAppName(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"agy", "claude-code", "pi.2", "a_b"} {
		if app, err := config.ParseAppName(name); err != nil || app.String() != name {
			t.Errorf("ParseAppName(%q) = %q, %v", name, app, err)
		}
	}
	// A name is a file stem: nothing that could leave the token directory.
	for _, name := range []string{"", "../agy", "a/b", ".hidden", "-x", "Agy", "a b"} {
		if _, err := config.ParseAppName(name); !errors.Is(err, config.ErrInvalid) {
			t.Errorf("ParseAppName(%q) error = %v, want ErrInvalid", name, err)
		}
	}
}

func TestLoadClientID(t *testing.T) {
	t.Parallel()

	file := write(t, `
[apps.agy]
client_id = "from-file"

[apps."pi.2"]
client_id = "dotted-app"
`)
	pi2, err := config.ParseAppName("pi.2")
	if err != nil {
		t.Fatalf("ParseAppName: %v", err)
	}
	other, err := config.ParseAppName("other")
	if err != nil {
		t.Fatalf("ParseAppName: %v", err)
	}

	tests := []struct {
		name string
		src  config.Source
		want string
	}{
		{
			name: "from app table",
			src:  config.Source{App: agy(t), File: file},
			want: "from-file",
		},
		{
			name: "dotted app name",
			src:  config.Source{App: pi2, File: file},
			want: "dotted-app",
		},
		{
			name: "unconfigured app gets empty client_id",
			src:  config.Source{App: other, File: file},
			want: "",
		},
		{
			name: "environment overrides file",
			src: config.Source{
				App:     agy(t),
				File:    file,
				Environ: []string{"SUBLINEAR_CLIENT_ID=from-env"},
			},
			want: "from-env",
		},
		{
			name: "flag overrides environment",
			src: config.Source{
				App:       agy(t),
				File:      file,
				Environ:   []string{"SUBLINEAR_CLIENT_ID=from-env"},
				Overrides: config.Overrides{ClientID: "from-flag"},
			},
			want: "from-flag",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := config.Load(tc.src)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got.ClientID != tc.want {
				t.Errorf("ClientID = %q, want %q", got.ClientID, tc.want)
			}
		})
	}
}
