# wa-hub

wa-hub archives WhatsApp chats from several accounts and serves them to other apps over REST and MCP, plus a dashboard to read and answer them, like WhatsApp Web for every number. It reads everything and writes one thing: a text message a person asked it to send (ADR 0009). An account sends only when its policy says so, and a key or connection only when a person gave it the `send` scope.

The dashboard's reply advisor drafts replies in the owner's voice, learned from what they sent before, and can read other MCP servers for context. It never sends: the owner picks a draft, edits it and sends it.

## Users

The person who runs it, for their own WhatsApp accounts (a business number and a personal one, say), and the apps and agents they give a token to.

## Surfaces

- Dashboard (behind an identity proxy, under `/app`): Inbox (Semua, Belum dibalas), the thread with its side panel (Saran, Info), Statistik, Status (health and pairing), Nomor (add, link and remove numbers) and Koneksi (API keys and the MCP servers the advisor reads). `DESIGN.md` has the decisions.
- REST under `/v1/accounts/:account/...`, the changes feed under `/api/v1/changes`, and MCP at `/mcp`, all on the same tokens or OAuth.
- Public site (`apps/site`): the landing page at `/` and the docs under `/docs`. See `docs/site-contract.md`.

## Product truth

- One ingest process per account, each with its own WhatsApp pairing, linked as "Chrome (Mac OS)".
- One database and one bucket per account.
- Every request the socket makes on its own is paced like a person, with quiet hours. A full backfill takes days.
- Media downloads follow the account's policy: all, on demand, or none, with kinds that are never downloaded.

## Visual authority

The thread wears WhatsApp desktop's look. The rest of the dashboard keeps its own palette, built from shadcn components on the ui-sdk base. The public site follows `docs/style/ui.md`.
