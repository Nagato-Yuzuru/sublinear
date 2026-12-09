# sublinear

`sublinear` is a local MCP stdio proxy in front of Linear's hosted MCP server (`https://mcp.linear.app/mcp`) that lets a coding agent act as a Linear OAuth app instead of acting as you.

- **App-only identity.** Refuses personal tokens (`whoami` must end in `@oauthapp.linear.app`).
- **Write provenance.** Appends `*<host> · <repo>@<branch>*` to new issues and comments (`<repo>` comes from `git config sublinear.repo`, then `upstream`, then `origin`), and attaches `agent` plus any existing `repo:<repo>` label to new issues.
- **Human acceptance gate.** Hides `delete_*` tools by default, requires incremental `addLabels` / `removeLabels` on updates, and blocks top-level issue completion and `agent` label removal.
- **Live token rotation.** Reads `$XDG_STATE_HOME/sublinear/<app>.token` on each request, and stays alive with a `sublinear_unavailable` reconnect tool when the token is missing or expired.

## Install CLI

Download a release archive from GitHub Releases onto `PATH`, or install with Go:

```sh
go install github.com/Nagato-Yuzuru/sublinear/cmd/sublinear@latest
```

## Configure Linear OAuth Apps

Create one OAuth application per harness in **Linear Settings -> API -> OAuth Applications** and enable **Client credentials tokens** (`actor=app`, scopes `read,write,app:assignable,app:mentionable`).

Add each app's Client ID (and optional tool filter overrides) in `$XDG_CONFIG_HOME/sublinear/config.toml` (default `~/.config/sublinear/config.toml`):

```toml
[apps.agy]
client_id = "<antigravity-app-client-id>"

[apps.claude]
client_id = "<claude-app-client-id>"

[tools]
deny = []   # added on top of built-in ["delete_*"]
allow = []  # exposes matching tools even when denied
```

Check the resolved settings and mint a 30-day access token into `$XDG_STATE_HOME/sublinear/<app>.token` (`0600`):

```sh
sublinear config check --app agy
sublinear token refresh --app agy
```

`token refresh` reads the Client Secret from `--client-secret-file` (`-` for stdin), `SUBLINEAR_CLIENT_SECRET`, or an interactive terminal prompt without echo. It writes the new token atomically before revoking the replaced token.

## Harness Plugins

Each plugin configures `sublinear serve --app <harness>`, identity-routing guidance, and two skills (`write-issue` and `work-issue`). When keeping a personal `linear` MCP server alongside `sublinear` for explicit human actions, configure that personal server with `ask` permissions in the harness.

### Antigravity (`--app agy`)

```sh
agy plugin install https://github.com/Nagato-Yuzuru/sublinear/tree/main/plugins/agy
# or from a local checkout:
agy plugin install ./plugins/agy
```

### Claude Code (`--app claude`)

```sh
/plugin install sublinear --marketplace Nagato-Yuzuru/sublinear
```

## Development

Canonical skills live in `skills/`. Regenerate both plugin bundles after editing `skills/` or `internal/plugin`:

```sh
go generate ./...
go test -race -count=1 ./...
```
