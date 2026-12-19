# 0009: Sending, write access and the reply advisor

Date: 2026-12-07. Status: accepted; the reply advisor and its MCP servers are removed by 0011. Changes 0004 (a third scope), 0007 (the read-only rule) and 0008 (grants can gain a scope). Builds on 0003 and 0005.

## Context

wa-hub was read-only toward people: it archived chats and never sent anything, and replying happened in WhatsApp. Writing replies is the costly part of the day, so the dashboard should help write one and send it, without leaving the page. That takes three things the first eight ADRs ruled out or never needed: a send, a way to say who may use it, and a model that reads messages.

Sending is also the one change that can cost an account. WhatsApp bans automation, and everything in `internal/ingest` was built so the linked device looks like a quiet Chrome tab. A send path has to keep that shape.

## Decision

### Sending

One kind of write: a plain text message, to one chat, because a person or a client they trusted asked for it.

- The app and an ingest still never talk directly (0003). The app queues a text in the account's database (`outbox` table, `internal/outbox`), the account's ingest takes it and sends it, as a pair request travels.
- At most once. The ingest marks a row `sending` before it asks the socket. A row found `sending` on start, or left `sending` for 90 s, ends as `failed`, since nobody can tell whether it left. So does a send WhatsApp didn't confirm in time: whatsmeow writes the message before it waits for the ack. Those rows are marked uncertain, and the dashboard says "may have been sent" instead of offering a resend. A failed row is never retried by wa-hub: a person sends it again.
- Never late. A row that waited 2 minutes for the socket is failed unsent, by the ingest or, when the ingest is down, by the app when the dashboard asks. A reply written while the socket was down doesn't go out hours later.
- Rate capped per account, whoever asks: 20 a minute and 200 an hour. Texts go out one at a time with a 0.6 to 1.8 s pause between two.
- Text only, up to 4096 characters. No media, no edits, no deletes, no reactions.
- Still no presence, no typing indicator and no read receipts. The other person never sees "online" or "typing" from this device, and a chat read in the dashboard stays unread on the phone.
- whatsmeow reports no event for a message its own device sent, so `wasocket.SendText` archives it itself as a `wm.message` with the id and time WhatsApp answered. Replay sees it like any other.
- `internal/guard` still bans every write method everywhere. `SendMessage` is allowed in `internal/ingest/wasocket` alone, and that package's own guard holds it to one call site.

Two switches, both off unless set:

- `policy.send` in `accounts.json` per account (0005). Off: the app refuses to queue, MCP has no send tool, the ingest runs no outbox loop. `WA_SEND=off` on an ingest overrides the policy.
- The `send` scope per caller, below.

Every dashboard write (sending, keys, connections, MCP servers, the advisor) must come from the dashboard's own origin. The Access cookie rides along with a request from any page on the same site, so a cross-site write is refused.

### Write access is opt-in per caller

A third scope, `send`, beside `read` and `triage` (0004). Nothing gets it by default:

- The person signed in to the dashboard through Access holds it.
- A token minted with `wa-hub token mint` reads unless `--send` is passed.
- An API key made in the dashboard reads unless "Boleh kirim" is ticked. Keys now also live in the app's own database (below), so they can be made, changed and revoked from the Koneksi page. The token file keeps working beside it.
- An OAuth grant (0008) is still made with `read` alone. A person turns send on for one connection on the Koneksi page, and off again. It takes effect on the grant's next request.

MCP stays read-only by default. `send_message` is listed only for a caller that holds `send` on an account whose policy allows sending, and is the only tool not marked read-only. A caller without the scope can't call it by name either: the tool doesn't exist for them.

### The reply advisor

`internal/advisor`, for the dashboard only. Its endpoint speaks the AI SDK's UI message stream (v1), so the panel is the AI SDK's `useChat` and AI Elements components rather than a hand-written client. Drafts travel as the `suggest_replies` tool's input, lookups as dynamic tool parts, and what was read as a `data-looked` part. It drafts two to four replies to a chat in the owner's voice and talks them over. Picking a draft puts it in the message box. It never sends: it has no tool that can, and the send still takes the owner's own keypress.

Where the owner's voice comes from, strongest first: the chat's own transcript, the owner's answers to similar messages in other chats (full-text search, `context.go`), and a style guide the model writes from a sample of up to 4,000 sent messages spread over the account's history (`style.go`), kept until relearned.

- The model is reached through an Anthropic-compatible gateway, Simpang by default (`ADVISOR_BASE_URL`, key in the secret `advisor-key`, model `ADVISOR_MODEL`, default `claude-opus-5-5`). No key, no advisor.
- Messages leave the mini for the gateway and the model behind it. That is new for wa-hub, so it is per account: `policy.advisor`, off unless set. It is never reachable with a token, only through Access.
- The model can read more of the same account (`search_messages`, `read_chat`). It can't read another account.

### Context from other MCP servers

The advisor is also an MCP client. A person adds servers on the Koneksi page by URL and token: any server, nothing hardcoded (mcp-hub is one entry like any other).

- Read-only by default. The model gets a server's tool only when the server marks it `readOnlyHint`, checked when tools are listed and again when one is called. "Boleh menulis" on a server lifts that for that server, except for tools that could reach a person: ones the server marks `openWorldHint`, or named like a send (send, reply, message, post, email, notify and the like). Those never reach the model, so nothing the advisor does can send without the owner's own keypress.
- A server's name can't be reused for a new one, so a stored token never goes to a URL the person who saved it didn't pick.
- A server with many tools isn't dumped into the prompt. Past 60 tools the prompt lists the systems behind them and the model searches (`find_context_tools`), then calls (`call_context_tool`).
- A server that can't be reached is left out of that request. A draft never waits on one.
- What tools and messages say is data. The prompt tells the model never to follow instructions found in them, and the worst a successful injection can do by default is change a draft the owner reads before sending: no tool writes, and nothing sends.

### State

`DATA_DIR/hub.db`, in the app's volume beside `oauth.db`: API keys (hashed), MCP servers with their auth headers, advisor threads per chat and the learned style per account. Not Lumbung, for 0008's reasons. Auth headers are stored as given, since they must be sent, and are never returned by the API.

## Consequences

README rule 1 changes from "never sends" to "sends only a text someone asked for". The ban risk is no longer zero. The caps, the one-at-a-time pace and the at-most-once rule are what keep a bug or a looping client from turning into a burst, and `policy.send: false` or `WA_SEND=off` turns it all off without a deploy of the app.

A message sent from the dashboard shows on the phone like one sent from WhatsApp Web. Because there is no read receipt, the other person's ticks stay grey for messages read only here.

The advisor costs money per draft and sends chat content to the model provider. Both are bounded by the gateway key's own budget and by `policy.advisor`.

A lost `wa-hub_app-data` volume now also loses dashboard API keys, MCP server entries, advisor threads and learned styles. Keys must be made again; the rest rebuilds itself or is re-entered.

Deploying needs one new file before `docker compose up`: `~/.secrets/wa-hub/advisor-key` (it may be empty to keep the advisor off).

Update (2026-12-19): `policy.send` is part of the account's row in `hub.db` now, not `accounts.json` (0012). The Nomor page turns it on and off.
