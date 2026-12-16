# UI style

The look the public site shares with the maintainer's other projects: the same frame, type and controls around each product's own mark, hero visual and copy. The same file ships in each of those projects, so change it in all of them or not at all. What is specific to this product is in `docs/site-contract.md` and, when there is a dashboard, `docs/ui-contract.md`.

The reference is linear.app for public pages. It is a source for type, spacing, controls and motion, never a page to copy.

## What is shared and what is not

Shared: the tokens below, the type scale, the header, the footer, the button and link styles, the section order of the landing page, the social card layout, and the page metadata.

Per product: the mark, the hero visual, every word of copy, what the middle sections show, and the dashboard's look.

## Tokens

The landing page is always dark. Neutrals do all the work.

| Role | Value | Use |
| --- | --- | --- |
| page | `#08090a` | page background, text on a light button |
| surface | `#0f1011` | panels, tiles |
| raised | `#141516` | hover plates, code, popovers |
| line | `#23252a` | borders |
| line strong | `#34343a` | the border of a chip or a ghost control |
| hairline | `rgb(255 255 255 / 0.08)` | rules between sections, the header border |
| hairline strong | `rgb(255 255 255 / 0.14)` | the ring of a ghost button |
| text | `#f7f8f8` | headings, body |
| soft | `#d0d6e0` | long-form body, second tier |
| dim | `#8a8f98` | the sentence under a headline, nav, footer |
| faint | `#62666d` | ornaments only, never text someone has to read |
| button | `#e5e5e6`, hover `#ffffff` | anything you press |
| accent | `#5e6ad2` | the focus ring and text selection, nothing bigger |
| success | `#27a644` fill, `#4cb782` text and dots | status only |

- One accent hue. No violet or purple, no colored glow, no gradient text. A gradient only fades a hairline or lights the top of a frame, in white at a low alpha.
- A status color appears only where it carries status.
- Each site keeps its own token names. The values are what must match.

## Type

- Sans: Inter, the variable font with its optical size axis, with `font-feature-settings: "cv01", "ss03"`.
- Mono: Geist Mono, for anything a machine wrote (ids, routes, timestamps, JSON), with tabular numbers. A product whose dashboard uses another mono keeps that one on its site.
- Weights: 400 for body, 510 for headings and buttons, 590 for the brand name and docs titles. Never 700.
- Tracking: -0.022em on anything 32px and up.

| Piece | Size | Notes |
| --- | --- | --- |
| Headline (h1) | `clamp(2.375rem, 1.4rem + 4vw, 4rem)` | 510, line height 1.05, balanced, text color only |
| Sentence under it | 15px, 17px from 768px | dim, one sentence |
| Section title (h2) | 28px to 48px | 510, the second half may be dim |
| Closing title | 32px to 64px | 510, centered |
| Card title | 17px to 20px | 510 |
| Body | 15px | line height 1.6 |
| Nav, buttons, footer | 13px | |

## Radius

4 for inline code, 6 for small rows, 8 for code blocks and inputs, 12 for panels and stage frames, 9999 for every button and nav pill.

## Buttons and links

- Primary: a pill 32px tall with `0 12px` padding, 13px at 510, the button color with page-color text. Hover goes to white.
- Secondary: the same pill with no fill, text-color label and a 1px inset hairline-strong ring.
- The closing section is the one place a pill is 44px tall, with `0 20px` padding and a 16px label.
- A pill carries no arrow. A text link inside the site ends with "→", and one that leaves it with "↗".
- Press scales a pill to 0.97. Hover changes color only, in 100 to 150ms.
- Focus is a 1px accent outline, offset 2px.

## Landing page

One page, in this order:

1. A skip link.
2. The header.
3. Hero: the "Experimental" tag while the project is experimental (`writing.md`, Project status), the headline, one sentence, one or two pills, then the hero visual in a framed stage. Only that tag sits above the headline. The primary pill goes to the docs. The tag is a pill with a small amber dot and the one word "Experimental", nothing more.
4. One to three middle sections, each split from the next by a full-width hairline. Each has a name, and every card in it links to the docs page that explains it.
5. Closing: a centered title and two 44px pills, the docs first.
6. The footer.

Rules for the whole page:

- The headline is one plain sentence with no period. So is the sentence under it.
- No sign-up, no pricing, no testimonials, no logo wall, no invented numbers.
- Anything that explains lives in the docs. The page links there instead of repeating it.
- It works at 390, 768, 1024 and 1440 wide. On a phone the copy comes first and the hero visual fits in one screen with its caption.
- The content container is 1200px at most, with 16px side padding under 640px, 24px from 640px and 32px from 1024px.

## Header

- Sticky, 56px tall under 640px and 64px from there, with a 1px hairline under it.
- Background is the page color at 0.8 alpha behind `backdrop-filter: blur(20px)`, and solid when the reader asks for reduced transparency.
- Left: the mark at 24px and the product name at 15px, weight 590, linking home.
- Right: nav pills, 32px tall, 13px, dim text that turns to text color on a hairline plate on hover. `Docs` first, then `GitHub ↗` (hidden under 640px). A product may add one more item after them.

## Footer

One row inside the container, under a hairline, 13px, dim, with 40px above and below.

- Left: the site's domain in mono, " · ", then "built by Zakiego", linking to zakiego.com.
- Right: `Docs`, `Changelog`, `GitHub ↗`, then anything the product needs (a brand page, legal pages, `llms.txt`).
- Links turn to text color on hover. The row wraps on a phone.

## Motion

- Everything that moves sits behind `prefers-reduced-motion: no-preference`. With reduced motion, a demo shows its finished frame.
- A looping demo starts from its first step, never the finished picture, and holds while it is offscreen or the tab is hidden.
- Hover never moves layout.
- A dark page is dark on the first frame. The script that sets the theme runs before paint and carries `data-cfasync="false"`.

## Docs

- The docs use the dashboard's faces and neutrals when the product has a dashboard, so the product reads as one thing. Otherwise they use the tokens above.
- The sidebar ends with the changelog.
- Code blocks sit on a surface one step lighter than the page with a hairline border, no header bar and no language label. Long lines wrap. The copy button shows on hover.
- Every docs page has its own social card, and the site serves `llms.txt`.

## Social card

1200 by 630, the page color, 72px padding, Inter.

- Top row: the mark, the product name at weight 600, then "by Zakiego" in dim. A docs page shows the section name there instead.
- Middle: the page's title at weight 500 with -0.022em tracking, up to three lines, then one line in dim.
- Bottom: the domain in dim.
- The product may add one ornament from its hero visual.
- The image URL carries a `?v=` number. Bump it when the card changes.

## Page metadata

- Home title: `<Product>: <the headline, lowercase first letter>`. Other pages: `<Page> · <Product>`.
- Every page has a description, a canonical URL, Open Graph and Twitter tags, and the social card with its size and alt text.
- The home page carries JSON-LD of type `SoftwareApplication` with `name`, `description`, `url`, `image`, `applicationCategory`, `operatingSystem`, `author` (a `Person` named Zakiego at zakiego.com) and `sameAs` (the GitHub repo).
- The site ships a favicon set, a web manifest, `robots.txt` and a sitemap.

## Screenshots

- They live in `docs/screenshots/`, named `<surface>-<page>-<width>.<ext>`: `app-chats-desktop.png`, `app-chats-390.png`. The surface is `app`, `site` or `docs`. Add `-dark` or `-light` only when both exist.
- They come from a local build with sample data, never from a live instance, and show no real names or content.
- Every image has width, height and real alt text.
- A PR that changes something visible shows a before and after pair in its body. Those aren't committed.
