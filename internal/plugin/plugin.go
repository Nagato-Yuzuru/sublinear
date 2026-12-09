// Package plugin materialises the Antigravity and Claude Code plugin bundles
// from the repository's canonical skill definitions and release manifest.
package plugin

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ErrInvalid marks a repository root whose canonical plugin inputs are missing
// or malformed.
var ErrInvalid = errors.New("invalid plugin source")

// ErrWrite marks a failure to encode or write generated plugin files.
var ErrWrite = errors.New("write plugin bundle")

const (
	pluginName        = "sublinear"
	pluginDescription = "Linear MCP proxy that lets a coding agent act as a Linear app, not as you"
	pluginAuthor      = "Nagato-Yuzuru"
	pluginAuthorURL   = "https://github.com/Nagato-Yuzuru"
	pluginRepoURL     = "https://github.com/Nagato-Yuzuru/sublinear"
	pluginLicense     = "WTFPL"

	appAGY    = "agy"
	appClaude = "claude"

	routingRule = `# Linear via sublinear

- Route all Linear reads and writes through the **` + "`sublinear`" + `** MCP server (OAuth app identity). Call a separate **` + "`linear`" + `** MCP server (` + "`ask`" + `-gated personal identity) only when the person explicitly asks you to act as them (such as closing a top-level issue to ` + "`Done`" + ` and removing ` + "`agent`" + `, creating labels, or deleting items). When ` + "`sublinear`" + ` offers ` + "`sublinear_unavailable`" + ` or rejects a call, report its message to the person and stay on ` + "`sublinear`" + ` (call ` + "`sublinear_unavailable`" + ` to reconnect in place once fixed).
- The **` + "`agent`" + `** label marks any unconfirmed agent write (including drafted specs and RFCs); the person removes ` + "`agent`" + ` to mark it verified. Owned repositories belong to their Linear ` + "`project`" + `, while external OSS repositories use existing ` + "`repo:*`" + ` and ` + "`kind:*`" + ` labels.
`
)

type author struct {
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

type manifest struct {
	Name        string         `json:"name"`
	Version     string         `json:"version"`
	Description string         `json:"description"`
	Author      author         `json:"author"`
	Repository  string         `json:"repository"`
	License     string         `json:"license"`
	Network     *claudeNetwork `json:"network,omitempty"`
}

type claudeNetwork struct {
	Hosts []string `json:"hosts"`
}

type mcpConfig struct {
	MCPServers map[string]mcpServer `json:"mcpServers"`
}

type mcpServer struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

type marketplace struct {
	Name        string             `json:"name"`
	Description string             `json:"description"`
	Owner       author             `json:"owner"`
	Plugins     []marketplaceEntry `json:"plugins"`
}

type marketplaceEntry struct {
	Name        string `json:"name"`
	Source      string `json:"source"`
	Version     string `json:"version"`
	Description string `json:"description"`
	License     string `json:"license"`
}

type claudeHooksFile struct {
	Hooks claudeHookEvents `json:"hooks"`
}

type claudeHookEvents struct {
	SessionStart []claudeHookGroup `json:"SessionStart"`
}

type claudeHookGroup struct {
	Matcher string              `json:"matcher"`
	Hooks   []claudeHookCommand `json:"hooks"`
}

type claudeHookCommand struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

type sessionStartPayload struct {
	HookSpecificOutput sessionStartOutput `json:"hookSpecificOutput"`
}

type sessionStartOutput struct {
	HookEventName     string `json:"hookEventName"`
	AdditionalContext string `json:"additionalContext"`
}

type skillFile struct {
	rel  string
	data []byte
}

// Sync generates the Antigravity plugin (plugins/agy), the Claude Code plugin
// (plugins/claude), and the Claude Code marketplace index
// (.claude-plugin/marketplace.json) under root.
//
// Input validation errors wrap [ErrInvalid]; output failures wrap [ErrWrite].
func Sync(root string) error {
	version, err := readVersion(filepath.Join(root, ".release-please-manifest.json"))
	if err != nil {
		return err
	}
	skills, err := readSkills(filepath.Join(root, "skills"))
	if err != nil {
		return err
	}

	if err := writeAGY(filepath.Join(root, "plugins", "agy"), version, skills); err != nil {
		return err
	}
	if err := writeClaude(filepath.Join(root, "plugins", "claude"), version, skills); err != nil {
		return err
	}
	cat := marketplace{
		Name:        pluginName,
		Description: pluginDescription,
		Owner:       author{Name: pluginAuthor},
		Plugins: []marketplaceEntry{{
			Name:        pluginName,
			Source:      "./plugins/claude",
			Version:     version,
			Description: pluginDescription,
			License:     pluginLicense,
		}},
	}
	return writeJSON(filepath.Join(root, ".claude-plugin", "marketplace.json"), cat)
}

func readVersion(manifestPath string) (string, error) {
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return "", fmt.Errorf("%w: read %s: %v", ErrInvalid, manifestPath, err)
	}
	var versions map[string]string
	if err := json.Unmarshal(raw, &versions); err != nil {
		return "", fmt.Errorf("%w: parse %s: %v", ErrInvalid, manifestPath, err)
	}
	v := strings.TrimSpace(versions["."])
	if v == "" {
		return "", fmt.Errorf("%w: %s has no root version", ErrInvalid, manifestPath)
	}
	return v, nil
}

func readSkills(skillsDir string) ([]skillFile, error) {
	entries, err := os.ReadDir(skillsDir)
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %v", ErrInvalid, skillsDir, err)
	}
	var files []skillFile
	skillCount := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		skillCount++
		collected, err := collectSkillDir(skillsDir, entry.Name())
		if err != nil {
			return nil, err
		}
		files = append(files, collected...)
	}
	if skillCount == 0 {
		return nil, fmt.Errorf("%w: %s holds no skills", ErrInvalid, skillsDir)
	}
	return files, nil
}

func collectSkillDir(skillsDir, name string) ([]skillFile, error) {
	dir := filepath.Join(skillsDir, name)
	entryPoint := filepath.Join(dir, "SKILL.md")
	if info, err := os.Stat(entryPoint); err != nil || info.IsDir() {
		return nil, fmt.Errorf("%w: skill %q is missing SKILL.md", ErrInvalid, name)
	}
	var out []skillFile
	walkErr := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(skillsDir, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out = append(out, skillFile{rel: rel, data: data})
		return nil
	})
	if walkErr != nil {
		return nil, fmt.Errorf("%w: read skill %q: %v", ErrInvalid, name, walkErr)
	}
	return out, nil
}

func writeAGY(dir, version string, skills []skillFile) error {
	if err := writeJSON(filepath.Join(dir, "plugin.json"), pluginManifest(version, nil)); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(dir, "mcp_config.json"), serverConfig(appAGY)); err != nil {
		return err
	}
	if err := writeBytes(filepath.Join(dir, "rules", "AGENTS.md"), []byte(routingRule), 0o644); err != nil {
		return err
	}
	if err := writeBytes(filepath.Join(dir, "README.md"), []byte(pluginReadme("Antigravity", appAGY, "agy plugin install https://github.com/Nagato-Yuzuru/sublinear/tree/main/plugins/agy\n# or from a local checkout:\nagy plugin install ./plugins/agy")), 0o644); err != nil {
		return err
	}
	return syncSkillTree(filepath.Join(dir, "skills"), skills)
}

func writeClaude(dir, version string, skills []skillFile) error {
	net := &claudeNetwork{Hosts: []string{"mcp.linear.app"}}
	if err := writeJSON(filepath.Join(dir, ".claude-plugin", "plugin.json"), pluginManifest(version, net)); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(dir, ".mcp.json"), serverConfig(appClaude)); err != nil {
		return err
	}
	hooks := claudeHooksFile{
		Hooks: claudeHookEvents{
			SessionStart: []claudeHookGroup{{
				Matcher: "",
				Hooks: []claudeHookCommand{{
					Type:    "command",
					Command: `"${CLAUDE_PLUGIN_ROOT}/hooks/session-start.sh"`,
				}},
			}},
		},
	}
	if err := writeJSON(filepath.Join(dir, "hooks", "hooks.json"), hooks); err != nil {
		return err
	}
	script, err := sessionStartScript()
	if err != nil {
		return err
	}
	if err := writeBytes(filepath.Join(dir, "hooks", "session-start.sh"), script, 0o755); err != nil {
		return err
	}
	if err := writeBytes(filepath.Join(dir, "README.md"), []byte(pluginReadme("Claude Code", appClaude, "/plugin install sublinear --marketplace Nagato-Yuzuru/sublinear")), 0o644); err != nil {
		return err
	}
	return syncSkillTree(filepath.Join(dir, "skills"), skills)
}

func pluginManifest(version string, net *claudeNetwork) manifest {
	return manifest{
		Name:        pluginName,
		Version:     version,
		Description: pluginDescription,
		Author:      author{Name: pluginAuthor, URL: pluginAuthorURL},
		Repository:  pluginRepoURL,
		License:     pluginLicense,
		Network:     net,
	}
}

func pluginReadme(harness, app, installCmd string) string {
	return fmt.Sprintf(`# sublinear (%s plugin)

Bundles the `+"`sublinear`"+` Linear MCP proxy configuration (`+"`sublinear serve --app %s`"+`), identity-routing guidance, and skills (`+"`write-issue`"+`, `+"`work-issue`"+`) so %s acts as a dedicated Linear OAuth app rather than your personal account.

## Prerequisites and Setup

1. Install the `+"`sublinear`"+` CLI binary onto `+"`PATH`"+`.
2. Configure `+"`[apps.%s]`"+` in `+"`$XDG_CONFIG_HOME/sublinear/config.toml`"+` and mint an app token with `+"`sublinear token refresh --app %s`"+`. See the root [README.md](../../README.md) for OAuth app setup details.

## Install

`+"```sh\n%s\n```\n", harness, app, harness, app, app, installCmd)
}

func serverConfig(app string) mcpConfig {
	return mcpConfig{
		MCPServers: map[string]mcpServer{
			pluginName: {
				Command: "sublinear",
				Args:    []string{"serve", "--app", app},
			},
		},
	}
}

func sessionStartScript() ([]byte, error) {
	payload := sessionStartPayload{
		HookSpecificOutput: sessionStartOutput{
			HookEventName:     "SessionStart",
			AdditionalContext: strings.TrimSpace(routingRule),
		},
	}
	encoded, err := json.Marshal(payload, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("%w: encode SessionStart payload: %v", ErrWrite, err)
	}
	script := "#!/bin/sh\ncat <<'EOF'\n" + string(encoded) + "\nEOF\n"
	return []byte(script), nil
}

func syncSkillTree(destDir string, skills []skillFile) error {
	if err := os.RemoveAll(destDir); err != nil {
		return fmt.Errorf("%w: reset %s: %v", ErrWrite, destDir, err)
	}
	for _, f := range skills {
		if err := writeBytes(filepath.Join(destDir, f.rel), f.data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func writeJSON(path string, v any) error {
	encoded, err := json.Marshal(v, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return fmt.Errorf("%w: encode %s: %v", ErrWrite, path, err)
	}
	encoded = append(encoded, '\n')
	return writeBytes(path, encoded, 0o644)
}

func writeBytes(path string, data []byte, perm fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("%w: create directory for %s: %v", ErrWrite, path, err)
	}
	if err := os.WriteFile(path, data, perm); err != nil {
		return fmt.Errorf("%w: write %s: %v", ErrWrite, path, err)
	}
	// os.WriteFile preserves the mode of an existing file; chmod ensures executable hooks stay executable.
	if err := os.Chmod(path, perm); err != nil {
		return fmt.Errorf("%w: chmod %s: %v", ErrWrite, path, err)
	}
	return nil
}
