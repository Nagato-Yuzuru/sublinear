# sublinear (Claude Code plugin)

Bundles the `sublinear` Linear MCP proxy configuration (`sublinear serve --app claude`), identity-routing guidance, and skills (`write-issue`, `work-issue`) so Claude Code acts as a dedicated Linear OAuth app rather than your personal account.

## Prerequisites and Setup

1. Install the `sublinear` CLI binary onto `PATH`.
2. Configure `[apps.claude]` in `$XDG_CONFIG_HOME/sublinear/config.toml` and mint an app token with `sublinear token refresh --app claude`. See the root [README.md](../../README.md) for OAuth app setup details.

## Install

```sh
/plugin install sublinear --marketplace Nagato-Yuzuru/sublinear
```
