# Security policy

wa-hub stores private WhatsApp chats, so security reports get priority.

## Reporting a vulnerability

Please don't open a public issue. Report it privately through GitHub: go to the [Security tab](https://github.com/zakiego/wa-hub/security/advisories/new) and choose "Report a vulnerability". Only the maintainer sees the report.

Include what you found, how to reproduce it, and what an attacker could do with it. A proof of concept helps but isn't required.

Please don't test against https://wa-hub.zakiego.com beyond what's needed to show the problem, and never read or change data that isn't yours.

You'll get a reply within 7 days. Once a fix ships, the advisory is published with credit to you, unless you'd rather stay anonymous.

## Supported versions

Only the latest release gets security fixes. Until the first release is tagged, that's the latest commit on `main`.

## Scope

In scope:

- The Go server and the ingest (`apps/server`)
- The dashboard (`apps/app`)
- The site and docs (`apps/site`)

Out of scope:

- WhatsApp itself and the linked-device protocol
- The storage server, the model gateway and the MCP servers you point wa-hub at
- Reports that need a compromised host or a malicious admin of the same instance

## How wa-hub protects data

- Every REST and MCP request needs a bearer token or an OAuth grant, scoped to the accounts it may read. Only a token with the `send` scope can queue a message, and only for an account whose policy allows sending.
- The dashboard sits behind an identity proxy (Cloudflare Access in the reference deploy) and checks the signed identity on every request.
- The only write wa-hub makes to WhatsApp is a text a person asked it to send. No read receipts, presence or typing. A test fails the build if any other write appears.
- Tokens are stored hashed. The WhatsApp pairing lives only in the ingest container's own volume.
