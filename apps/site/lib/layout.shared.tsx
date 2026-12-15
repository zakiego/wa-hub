import type { BaseLayoutProps } from "fumadocs-ui/layouts/shared"
import { appName, githubUrl } from "./shared"

// The mark: a hub with three numbers tied to it, on a rounded tile. The same
// drawing is in app/icon.svg and the social cards (lib/og.tsx).
export const MARK_SPOKES = [
  [16, 6],
  [24.66, 21],
  [7.34, 21],
] as const

export function HubMark() {
  return (
    <svg viewBox="0 0 32 32" aria-hidden="true" className="size-6 shrink-0">
      <rect width="32" height="32" rx="8" className="fill-foreground" />
      {MARK_SPOKES.map(([x, y]) => (
        <line key={`${x}-${y}`} x1="16" y1="16" x2={x} y2={y} strokeWidth="2" strokeLinecap="round" className="stroke-background" />
      ))}
      {MARK_SPOKES.map(([x, y]) => (
        <circle key={`d${x}-${y}`} cx={x} cy={y} r="2.4" className="fill-background" />
      ))}
      <circle cx="16" cy="16" r="3.6" className="fill-background" />
    </svg>
  )
}

export function baseOptions(): BaseLayoutProps {
  return {
    nav: {
      title: (
        <span className="flex items-center gap-2 font-semibold tracking-tight">
          <HubMark />
          {appName}
        </span>
      ),
    },
    githubUrl,
    links: [{ text: "Docs", url: "/docs", active: "nested-url" }],
  }
}
