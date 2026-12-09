# sublinear (Antigravity plugin)

Bundles the `sublinear` Linear MCP proxy configuration (`sublinear serve --app agy`), identity-routing guidance, and skills (`write-issue`, `work-issue`) so Antigravity acts as a dedicated Linear OAuth app rather than your personal account.

## Prerequisites and Setup

1. Install the `sublinear` CLI binary onto `PATH`.
2. Configure `[apps.agy]` in `$XDG_CONFIG_HOME/sublinear/config.toml` and mint an app token with `sublinear token refresh --app agy`. See the root [README.md](../../README.md) for OAuth app setup details.

## Install

```sh
agy plugin install https://github.com/Nagato-Yuzuru/sublinear/tree/main/plugins/agy
# or from a local checkout:
agy plugin install ./plugins/agy
```
