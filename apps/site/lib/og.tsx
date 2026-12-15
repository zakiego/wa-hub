import { readFile } from "node:fs/promises"
import { join } from "node:path"
import { ImageResponse } from "next/og"
import { MARK_SPOKES } from "./layout.shared"

// Social cards, 1200 x 630, in the landing's dark tokens (see
// components/landing/landing.css): light text on the page color, Geist for
// words, Geist Mono for the domain. Satori can't read CSS variables, so the
// values are copied here.
const INK = "#0a0c0b" // page
const PAPER = "#f4f7f5" // text, and the mark's tile
const MUTED = "#8b948f" // dim text
const RULE = "#222826" // line
const MINT = "#46d49b" // the accent, on the rule's first stretch

export const ogSize = { width: 1200, height: 630 }

async function font(file: string) {
  return readFile(join(process.cwd(), "node_modules/geist/dist/fonts", file))
}

export async function ogImage({ title, description }: { title: string; description: string }) {
  const [semibold, regular, mono] = await Promise.all([
    font("geist-sans/Geist-SemiBold.ttf"),
    font("geist-sans/Geist-Regular.ttf"),
    font("geist-mono/GeistMono-Regular.ttf"),
  ])
  return new ImageResponse(
    <div style={{ display: "flex", flexDirection: "column", width: "100%", height: "100%", padding: 72, background: INK, color: PAPER, fontFamily: "Geist" }}>
      <div style={{ display: "flex", alignItems: "center", gap: 20 }}>
        <svg width="64" height="64" viewBox="0 0 32 32">
          <rect width="32" height="32" rx="8" fill={PAPER} />
          {MARK_SPOKES.map(([x, y]) => (
            <line key={`${x}-${y}`} x1="16" y1="16" x2={x} y2={y} stroke={INK} strokeWidth="2" strokeLinecap="round" />
          ))}
          {MARK_SPOKES.map(([x, y]) => (
            <circle key={`d${x}-${y}`} cx={x} cy={y} r="2.4" fill={INK} />
          ))}
          <circle cx="16" cy="16" r="3.6" fill={INK} />
        </svg>
        <div style={{ display: "flex", fontSize: 40, fontWeight: 600, letterSpacing: "-0.02em" }}>wa-hub</div>
        <div style={{ display: "flex", fontSize: 32, color: MUTED, marginLeft: 8 }}>by Zakiego</div>
      </div>
      <div style={{ display: "flex", flexDirection: "column", gap: 24, marginTop: "auto" }}>
        <div style={{ display: "flex", fontSize: title.length > 40 ? 64 : 76, fontWeight: 600, letterSpacing: "-0.03em", lineHeight: 1.05, maxWidth: 1000 }}>
          {title}
        </div>
        <div style={{ display: "flex", fontSize: 34, color: MUTED, lineHeight: 1.35, maxWidth: 980 }}>{description}</div>
      </div>
      <div style={{ display: "flex", marginTop: 48, paddingTop: 28, borderTop: `2px solid ${RULE}`, fontFamily: "Geist Mono", fontSize: 30, color: MUTED, gap: 16, alignItems: "center" }}>
        <div style={{ display: "flex", width: 12, height: 12, borderRadius: 6, background: MINT }} />
        wa-hub.zakiego.com
      </div>
    </div>,
    {
      ...ogSize,
      fonts: [
        { name: "Geist", data: semibold, weight: 600, style: "normal" },
        { name: "Geist", data: regular, weight: 400, style: "normal" },
        { name: "Geist Mono", data: mono, weight: 400, style: "normal" },
      ],
    },
  )
}
