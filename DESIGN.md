# Dashboard design

The dashboard's look since 2026-12-16: ElevenLabs-style neutrals (ui.elevenlabs.io), built from shadcn on the ui-sdk base. The thread keeps WhatsApp's look.

## Visual system

- Color: one achromatic ramp in `apps/app/src/styles.css`. The page and sidebar are one `canvas` plane; white `base` cards sit on it. The primary action is near-black (`bg-brand text-on-brand`, white in dark mode). Never indigo, never gradients. Status hues (`ok`, `warn`, `bad`, each with `-text` and `-tint`) only in dots, small icons and short tinted notes. WhatsApp green (`send`) marks what WhatsApp would mark: Send, sent bubbles, unread counts.
- Surfaces: cards are `rounded-2xl bg-base card-edge` (a hairline ring plus a soft two-layer shadow). Inputs and selects are `rounded-xl`. Menus and popovers `rounded-xl`, dialogs `rounded-2xl`.
- Buttons: pills (`rounded-full`), 32px tall (`md`) or 26px (`sm`), one primary per view. Icon buttons stay rounded squares (`rounded-lg`).
- Type: Inter, 14px body, 13px secondary lines, 12px labels, 600 for titles, never 700. Page titles live in the 52px page header.
- Spacing: cards 20 to 24px padding, rows 16px vertical, 24px between groups.
- Motion: popups fade and scale from 0.95 in 150ms; steps enter with a 4px rise; waiting text uses ShimmeringText (ElevenLabs). Respect reduced motion everywhere.
- Components: shadcn `@/components/ui/*` first, then the local `src/ui/*` wrappers, then ElevenLabs registry pieces ported to the ui-sdk base (`components/ui/shimmering-text.tsx`).

## Information architecture

- Sidebar: the number switcher (mark, name, health) on top, then search (⌘K), then the number's pages (Inbox, Statistik, Status), then Pengaturan (Nomor, Koneksi), then Tambah nomor and the theme at the bottom.
- Phones: a five-tab bottom bar (Inbox, Statistik, Status, Nomor, Koneksi); the mark at the top left opens the number sheet, which also adds a number.
- Adding a number: one dialog in three steps (Nama, Tautkan, Selesai), reachable from the switcher, the sidebar, the palette, the sheet and the Nomor page. A wa-hub with no number opens on the welcome screen with the same flow.

## Decisions

- 2026-11-19, inbox: Open the inbox on the "Semua" tab, listed first, with "Belum dibalas" after it. Why: "Default tab is semua".
- 2026-11-19, mobile shell: Below 1024px the pages live in a bottom tab bar (Inbox, Statistik, Status) and the account mark at the top left opens an account and theme sheet. The hamburger drawer is gone. The bar hides while a chat fills a phone screen. Why: the user asked for a much better phone experience and allowed breaking changes; three pages behind a hamburger cost two taps each.
- 2026-12-07, thread: The thread wears WhatsApp desktop's look: a quiet wallpaper, green bubbles with a tail for what you sent, a rounded message box with a round green Send. The rest of the app keeps its own palette. Why: "It will look like the real desktop WhatsApp", with "of course there is a send button".
- 2026-12-07, reply advisor: Reply drafts live in the panel on the right of the thread, never inside the thread itself, as a tab beside Info. A draft is shown as a sent bubble and picking it only fills the message box. Why: "for the recommendation, how to reply, we just put it on the right side".
- 2026-12-07, mobile shell: The bottom tab bar has a fourth page, Koneksi.
- 2026-12-07, Koneksi: The page has its own section sidebar (Aplikasi, API key, MCP) with each section's rows in a raised card, not stacked sections with the title in a left column. Why: "i dont like this ui, make it sidebar or something", about the stacked layout.
- 2026-12-07, Koneksi: Its section list uses rows the size of the main sidebar's or a little bigger (32px), with a filled active row, not small text with a thin line beside the active one. Why: "Please make the button bigger bro, like shadcn", about the line-style section tabs.
- 2026-12-07, UI kit: New dashboard screens are built from shadcn components on the ui-sdk base (`components.json`, `apps/app/src/components/ui`), with shadcn's color roles pointed at this app's tokens in `styles.css`. Older screens keep the local `web/src/ui` wrappers until they're moved. Why: "please shadcn with ui sdk".
- 2026-12-07, Koneksi: The section for the servers the advisor reads is called "MCP", not "Sumber penasihat". Why: "Not sumber penasihat, but MCP".
- 2026-12-07, reply advisor: The advisor panel is the AI SDK's `useChat` over the server's AI SDK stream, drawn with AI Elements (Conversation, Message, Suggestions, Sources, PromptInput, Shimmer, Loader) adapted to the ui-sdk base and Phosphor icons. Drafts show on the owner's side as the green bubble they would be. Why: "for ai chat, please use ai sdk with on shadcn with ui sdk base, dont build by ourslef. use as much as compoentns from ai sdk".
- 2026-12-07, thread: The side panel (Saran, Info) is never a sheet. With room for it (a thread at least 640px wide) it sits beside the chat and is shown or hidden with the panel button, remembered across chats. Without room it takes the chat's place, no overlay, and a back arrow returns to the chat. Why: "dont put as sheet, put as like normal that can collapse and hide".
- 2026-12-07, reply advisor: The "Sarankan balasan" button is neutral dark (the text color, inverted in dark mode), not the indigo brand fill. Picked from green, neutral dark and outlined when asked to change its color.
- 2026-12-16, whole dashboard: Redesigned in ElevenLabs' component style: neutral palette with a black primary, pill buttons, rounded-2xl white cards on a light canvas, ShimmeringText for waiting states. Indigo is gone. Why: "Redesign the whole ui... implement component style like from elevenlabs".
- 2026-12-16, numbers: A number is added from the dashboard (Nama, then a pairing code, then done), never through the CLI. The Nomor page lists every number with its state and links or removes it. Why: "user must be can add new number from dashboard, no need via cli".
- 2026-12-16, inbox: The dashboard works like WhatsApp Web, not a triage tool. No Tunda, Selesai or Buka lagi, no Ditunda tab, no waiting clocks; a row shows the last message time and an unread count. The info panel shows only who the chat is with; notes and refs are API only. Why: "hapus semua tunda selesai dll, sekarang wa hub itu fungsinya sebagai semacam wa web, bukan manage tunda dll", then "yes remove both" about notes and references.
