# 0011: Removing the reply advisor

Date: 2026-12-17. Status: accepted. Changes 0009 (the reply advisor and its MCP servers are gone; sending and write access stay).

## Context

0009 added a reply advisor to the dashboard: a model that drafted replies in the owner's voice and could read other MCP servers for context. It wasn't used enough to justify what it carried: a model gateway key, chat content leaving the mini, a second MCP client with stored auth headers, and the AI SDK and its UI in the dashboard bundle.

## Decision

The advisor is removed, along with everything that existed only for it.

- `internal/advisor` and its routes (`/app/api/accounts/{account}/chats/{id}/advisor`, `/app/api/accounts/{account}/advisor/style`) are gone, and so are the MCP server routes (`/app/api/servers`). Those paths answer 404.
- The dashboard's thread panel shows only Info. The Koneksi page has two sections, Aplikasi and API key.
- `policy.advisor` is no longer read. An `accounts.json` or added-accounts file that still sets it loads as before, and the key is ignored.
- `hub.db` keeps only API keys. On open it drops `mcp_servers`, `advisor_threads` and `advisor_styles`, so stored auth headers don't outlive the feature.
- The `advisor-key` secret and the `ADVISOR_*` settings are no longer read, and `compose.yaml` no longer mounts the secret.

Sending, the `send` scope and the rest of 0009 are unchanged.

## Consequences

No chat content goes to a model provider anymore. Saved advisor threads, learned styles and MCP server entries are deleted on the first start after the upgrade and can't be brought back.

The dashboard no longer ships the AI SDK, AI Elements or a markdown renderer, and the server no longer depends on the Anthropic SDK.

Update (2026-12-19): accounts live in `hub.db` now (0012), so an old `accounts.json` or `accounts.added.json` is only read by `wa-hub accounts import`. The `advisor` key is still ignored there.
