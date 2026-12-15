# wa-hub site: design contract

What's specific to `apps/site`. The shared rules are in `docs/style/ui.md` and `docs/style/writing.md`; this file only adds what they leave to each product.

## Audience and task

Engineers who land on wa-hub.zakiego.com: people who run more than one WhatsApp number and want the chats in one place, people who want their agents to read WhatsApp over MCP, and people curious about what Zakiego built. Nobody here is buying anything.

Primary task: understand in one screen what wa-hub does, then read the docs.
How it works (the processes, storage, pairing, the pace rules) lives in the docs, and the landing page links there instead of repeating it.

## Category default and its opposite

- Default: a WhatsApp automation or CRM landing. "Send bulk messages", a chatbot builder, green gradients, a phone mockup full of bubbles, pricing tiers.
- Predictable opposite: a README rendered as a page.
- Neither. wa-hub's own idea is a quiet archive with a person in charge: it reads every number, sends only what someone wrote, and keeps the phone looking like an idle WhatsApp Web tab. The first screen is a still drawing of the dashboard (numbers down the side, one number's unanswered chats, a chat with two reply drafts and the picked one in the message box), under a headline, one sentence and the docs button.

## Landing page shape

- Hero: the Experimental tag, headline, one sentence, "Read the docs" (primary) and "Quickstart", then the inbox drawing in a framed stage. At 390 wide it shows the numbers and the chat list only, so it fits in the first screen with its caption.
- Two middle sections, each a two-tone heading and three cards (an icon, a title and one line), each linking to the docs page that explains it: what it does, then why it stays quiet.
- A closing line with the docs button and the quickstart, the one place a button is 44px tall.
- The footer: the domain, the credit, then Docs, Changelog, GitHub and `llms.txt`.
- No paragraphs about internals, no code blocks, no stack table, and no library names in any visible copy.

## Content rules

- No signup, no pricing, no customers, no testimonials, no invented numbers. The only call to action is the docs.
- Every claim comes from the repo: README, `docs/deploy.md`, `docs/adr/` and the code. Numbers that appear (40 to 100 seconds between requests, 20 sends a minute, 2 hours to count as late) are the code's own values.
- Names and numbers in the drawing and the docs are plainly made up, in the `62800000xxxx` test range.
- No secrets, home-directory paths of a real machine, internal hostnames, keys or IPs, here or in the docs. Examples use `wa-hub.example.com`.
- WhatsApp shows as its real logo (Simple Icons, `components/brand-icons.tsx`), never as a chat bubble.

## Look

Follows `docs/style/ui.md`. Specific to wa-hub:

- The landing (`components/landing/landing.css`, tokens `--wh-*`): always dark, a near-black page with a faint green cast (`#0a0c0b`, panels `#101312` and `#151918`), Inter at 510 with -0.022em tracking on headings, Geist Mono for machine values, pill buttons.
- One accent hue: the green the dashboard's thread uses for Send (`#21c063`), for the focus ring, text selection, unread badges, the picked draft and the live dot.
- The inbox drawing borrows the dashboard's thread look: a dotted wallpaper and grey incoming bubbles.
- Radius scale: 4, 6, 8 and 12px for panels, full for buttons and nav pills. Middle-section cards are separate boxes with 12px gaps.
- The closing line sits over the mark's hub drawn huge and faint: six spokes and a dashed ring, masked to a circle.
- The landing is dark only.

## Docs

- The docs use the dashboard's faces and neutrals: Inter, the dashboard's greys in light and dark, and its indigo (`#5e6ad2`) for the primary fill and the focus ring.
- The docs follow the system theme, with a toggle.
- Diagrams are drawn with `components/diagram/` (How it works, the send path), never ASCII.

## States and sizes

- Static page, so no loading or error states of its own.
- Works at 390, 768, 1024 and 1440 wide. Code samples and wide tables scroll inside their block, never the page.

## Motion

- The headline clears word by word and the stage rises once, on load. The demo dot breathes. `prefers-reduced-motion` gets the final state.
