# 0013: Download links for attachments

Date: 2026-12-27. Status: accepted. Adds one route to 0004's list of what answers without a bearer token.

## Context

`get_media` reads an attachment for a model: an image as an image, a document as text. It never hands over the file. A PDF someone sends on WhatsApp often has to be filed in another system, and an MCP client can't carry it there: megabytes of base64 would go through the model, and some clients (code sandboxes) have no network at all. What works is a URL the other system fetches itself.

`GET /v1/accounts/{account}/media/<key>` serves the bytes, but only with a bearer token, and a bearer token opens a whole account.

## Decision

- `get_media_link` makes a link to one stored attachment, after the same account check as every read tool. `GET /v1/media-link?t=<token>` serves it with no other credential.
- One download, within 10 minutes. The token is used up before the bucket is asked. Used, expired and unknown read the same: 404.
- Links live in the app's memory, by hash, at most 1,000 at once. There is no signing secret to deploy and nothing to clean up. A restart drops them, which costs a second call.
- The token is 32 random bytes in the query string. The app logs paths only. The edge Worker's logs may hold the full URL, and by then the link is used.
- The file always goes out as an attachment, sandboxed and never cached.

## Consequences

- A token revoked after making a link doesn't take that link back. It has at most 10 minutes left.
- A download that breaks halfway needs a new link.
- Two app processes would not share links. There is one (`compose.yaml`).
