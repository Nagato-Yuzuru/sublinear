package plugin_test

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Nagato-Yuzuru/sublinear/internal/plugin"
)

func TestSync(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	mustWrite(t, filepath.Join(root, ".release-please-manifest.json"), `{"." : "1.2.3"}`)
	mustWrite(t, filepath.Join(root, "skills", "work-issue", "SKILL.md"), "---\nname: work-issue\ndescription: Work.\n---\nBody\n")
	mustWrite(t, filepath.Join(root, "skills", "work-issue", "references", "detail.md"), "detail\n")
	// Seed a stale skill in both target plugin trees to prove Sync removes sediment.
	mustWrite(t, filepath.Join(root, "plugins", "agy", "skills", "obsolete", "SKILL.md"), "stale")
	mustWrite(t, filepath.Join(root, "plugins", "claude", "skills", "obsolete", "SKILL.md"), "stale")

	if err := plugin.Sync(root); err != nil {
		t.Fatalf("Sync() = %v, want nil", err)
	}

	checkAGYBundle(t, root)
	checkClaudeBundle(t, root)
	checkMarketplace(t, root)
}

func checkAGYBundle(t *testing.T, root string) {
	t.Helper()
	var m struct {
		Name    string `json:"name"`
		Version string `json:"version"`
		License string `json:"license"`
	}
	mustReadJSON(t, filepath.Join(root, "plugins", "agy", "plugin.json"), &m)
	if m.Name != "sublinear" || m.Version != "1.2.3" || m.License != "WTFPL" {
		t.Errorf("agy plugin.json = %+v, want sublinear 1.2.3 WTFPL", m)
	}

	checkMCPApp(t, filepath.Join(root, "plugins", "agy", "mcp_config.json"), "agy")

	rule := mustRead(t, filepath.Join(root, "plugins", "agy", "rules", "AGENTS.md"))
	if !strings.Contains(rule, "`sublinear`") || !strings.Contains(rule, "`linear`") {
		t.Errorf("agy rules/AGENTS.md missing routing guidance: %q", rule)
	}

	if got := mustRead(t, filepath.Join(root, "plugins", "agy", "skills", "work-issue", "references", "detail.md")); got != "detail\n" {
		t.Errorf("nested skill reference = %q, want %q", got, "detail\n")
	}
	if _, err := os.Stat(filepath.Join(root, "plugins", "agy", "skills", "obsolete")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stale agy skill still exists: err = %v", err)
	}
}

func checkClaudeBundle(t *testing.T, root string) {
	t.Helper()
	var m struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	mustReadJSON(t, filepath.Join(root, "plugins", "claude", ".claude-plugin", "plugin.json"), &m)
	if m.Name != "sublinear" || m.Version != "1.2.3" {
		t.Errorf("claude plugin.json = %+v, want sublinear 1.2.3", m)
	}

	checkMCPApp(t, filepath.Join(root, "plugins", "claude", ".mcp.json"), "claude")

	scriptPath := filepath.Join(root, "plugins", "claude", "hooks", "session-start.sh")
	info, err := os.Stat(scriptPath)
	if err != nil {
		t.Fatalf("stat session-start.sh: %v", err)
	}
	if info.Mode()&0o111 == 0 {
		t.Errorf("session-start.sh mode = %v, want executable bit set", info.Mode())
	}
	out, err := exec.CommandContext(t.Context(), "/bin/sh", scriptPath).Output()
	if err != nil {
		t.Fatalf("execute session-start.sh: %v", err)
	}
	var hookOut struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out, &hookOut); err != nil {
		t.Fatalf("parse session-start.sh stdout: %v\nstdout: %s", err, out)
	}
	agyRule := strings.TrimSpace(mustRead(t, filepath.Join(root, "plugins", "agy", "rules", "AGENTS.md")))
	if hookOut.HookSpecificOutput.HookEventName != "SessionStart" {
		t.Errorf("hookEventName = %q, want SessionStart", hookOut.HookSpecificOutput.HookEventName)
	}
	if hookOut.HookSpecificOutput.AdditionalContext != agyRule {
		t.Errorf("claude SessionStart context diverged from agy rules/AGENTS.md")
	}

	if _, err := os.Stat(filepath.Join(root, "plugins", "claude", "skills", "obsolete")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stale claude skill still exists: err = %v", err)
	}
}

func checkMarketplace(t *testing.T, root string) {
	t.Helper()
	var cat struct {
		Name    string `json:"name"`
		Plugins []struct {
			Name    string `json:"name"`
			Source  string `json:"source"`
			Version string `json:"version"`
		} `json:"plugins"`
	}
	mustReadJSON(t, filepath.Join(root, ".claude-plugin", "marketplace.json"), &cat)
	if len(cat.Plugins) != 1 || cat.Plugins[0].Source != "./plugins/claude" || cat.Plugins[0].Version != "1.2.3" {
		t.Errorf("marketplace.json = %+v, want single ./plugins/claude entry at 1.2.3", cat)
	}
}

func checkMCPApp(t *testing.T, path, wantApp string) {
	t.Helper()
	var cfg struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	mustReadJSON(t, path, &cfg)
	srv := cfg.MCPServers["sublinear"]
	wantArgs := []string{"serve", "--app", wantApp}
	if srv.Command != "sublinear" || !slices.Equal(srv.Args, wantArgs) {
		t.Errorf("%s server = %+v, want sublinear %v", path, srv, wantArgs)
	}
}

func TestSyncRejectsInvalidSources(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		setup func(t *testing.T, root string)
	}{
		{
			name:  "missing release manifest",
			setup: func(*testing.T, string) {},
		},
		{
			name: "malformed release manifest",
			setup: func(t *testing.T, root string) {
				t.Helper()
				mustWrite(t, filepath.Join(root, ".release-please-manifest.json"), `{not json`)
			},
		},
		{
			name: "empty root version in release manifest",
			setup: func(t *testing.T, root string) {
				t.Helper()
				mustWrite(t, filepath.Join(root, ".release-please-manifest.json"), `{"." : "  "}`)
			},
		},
		{
			name: "missing skills directory",
			setup: func(t *testing.T, root string) {
				t.Helper()
				mustWrite(t, filepath.Join(root, ".release-please-manifest.json"), `{"." : "0.1.0"}`)
			},
		},
		{
			name: "empty skills directory",
			setup: func(t *testing.T, root string) {
				t.Helper()
				mustWrite(t, filepath.Join(root, ".release-please-manifest.json"), `{"." : "0.1.0"}`)
				if err := os.MkdirAll(filepath.Join(root, "skills"), 0o755); err != nil {
					t.Fatalf("mkdir skills: %v", err)
				}
			},
		},
		{
			name: "skill directory missing SKILL.md",
			setup: func(t *testing.T, root string) {
				t.Helper()
				mustWrite(t, filepath.Join(root, ".release-please-manifest.json"), `{"." : "0.1.0"}`)
				mustWrite(t, filepath.Join(root, "skills", "broken", "README.md"), "no SKILL.md here")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			tc.setup(t, root)
			err := plugin.Sync(root)
			if !errors.Is(err, plugin.ErrInvalid) {
				t.Fatalf("Sync() = %v, want errors.Is(_, ErrInvalid)", err)
			}
		})
	}
}

func TestRepositoryBundlesAreInSync(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..")
	staging := t.TempDir()
	copyTree(t, filepath.Join(repoRoot, "skills"), filepath.Join(staging, "skills"))
	mustWrite(t, filepath.Join(staging, ".release-please-manifest.json"),
		mustRead(t, filepath.Join(repoRoot, ".release-please-manifest.json")))

	if err := plugin.Sync(staging); err != nil {
		t.Fatalf("Sync(staging) = %v", err)
	}

	for _, rel := range []string{"plugins/agy", "plugins/claude", ".claude-plugin/marketplace.json"} {
		assertTreesMatch(t, filepath.Join(staging, rel), filepath.Join(repoRoot, rel))
	}
}

func TestReleasePleaseTracksPluginVersions(t *testing.T) {
	t.Parallel()

	type extraFile struct {
		Type     string `json:"type"`
		Path     string `json:"path"`
		JSONPath string `json:"jsonpath"`
	}
	var cfg struct {
		Packages map[string]struct {
			ExtraFiles []extraFile `json:"extra-files"`
		} `json:"packages"`
	}
	mustReadJSON(t, filepath.Join("..", "..", "release-please-config.json"), &cfg)

	want := []extraFile{
		{Type: "json", Path: "plugins/agy/plugin.json", JSONPath: "$.version"},
		{Type: "json", Path: "plugins/claude/.claude-plugin/plugin.json", JSONPath: "$.version"},
		{Type: "json", Path: ".claude-plugin/marketplace.json", JSONPath: "$.plugins[0].version"},
	}
	got := cfg.Packages["."].ExtraFiles
	if !slices.Equal(got, want) {
		t.Errorf("release-please extra-files = %+v, want %+v", got, want)
	}
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		mustWrite(t, filepath.Join(dst, rel), string(data))
		return nil
	})
	if err != nil {
		t.Fatalf("copyTree(%s): %v", src, err)
	}
}

func assertTreesMatch(t *testing.T, wantRoot, gotRoot string) {
	t.Helper()
	wantFiles := collectFiles(t, wantRoot)
	gotFiles := collectFiles(t, gotRoot)

	var wantKeys, gotKeys []string
	for k := range wantFiles {
		wantKeys = append(wantKeys, k)
	}
	for k := range gotFiles {
		gotKeys = append(gotKeys, k)
	}
	slices.Sort(wantKeys)
	slices.Sort(gotKeys)
	if !slices.Equal(wantKeys, gotKeys) {
		t.Fatalf("files under %s = %v, want %v (run `go generate ./...`)", gotRoot, gotKeys, wantKeys)
	}
	for _, k := range wantKeys {
		if !bytes.Equal(gotFiles[k], wantFiles[k]) {
			t.Errorf("%s/%s differs from generated output (run `go generate ./...`)", gotRoot, k)
		}
	}
}

func collectFiles(t *testing.T, root string) map[string][]byte {
	t.Helper()
	info, err := os.Stat(root)
	if err != nil {
		t.Fatalf("stat %s: %v (run `go generate ./...`)", root, err)
	}
	if !info.IsDir() {
		data, err := os.ReadFile(root)
		if err != nil {
			t.Fatalf("read %s: %v", root, err)
		}
		return map[string][]byte{".": data}
	}
	files := map[string][]byte{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[rel] = data
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return files
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func mustReadJSON(t *testing.T, path string, out any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatalf("unmarshal %s: %v", path, err)
	}
}
