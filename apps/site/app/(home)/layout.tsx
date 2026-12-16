import type { Viewport } from "next"
import Link from "next/link"
import "@/components/landing/landing.css"
import { inter } from "@/lib/landing-fonts"
import { HubMark } from "@/lib/layout.shared"
import { appName, githubUrl } from "@/lib/shared"

// The landing: always dark, whatever theme the docs use (see
// components/landing/landing.css). The docs keep fumadocs' own chrome.
export const viewport: Viewport = {
  themeColor: "#0a0c0b",
  colorScheme: "dark",
}

const FOOTER_LINKS = [
  { href: "/docs", text: "Docs" },
  { href: "/docs/changelog", text: "Changelog" },
  { href: githubUrl, text: "GitHub", external: true },
  { href: "/llms.txt", text: "llms.txt", plain: true },
]

export default function Layout({ children }: LayoutProps<"/">) {
  return (
    <div className={`${inter.variable} dark lp-root`}>
      <a href="#main" className="lp-skip">
        Skip to content
      </a>
      <header className="lp-header">
        <div className="lp-header-in">
          <Link href="/" className="lp-brand">
            <HubMark />
            {appName}
          </Link>
          <nav aria-label="Main" className="lp-navs">
            <Link href="/docs" className="lp-nav">
              Docs
            </Link>
            <a href={githubUrl} className="lp-nav lp-nav-out">
              GitHub <span aria-hidden="true">↗</span>
            </a>
          </nav>
        </div>
      </header>
      {children}
      <footer className="lp-footer">
        <p>
          <span className="font-mono">wa-hub.zakiego.com</span>
          <span aria-hidden="true"> · </span>
          built by{" "}
          <a href="https://zakiego.com">Zakiego</a>
        </p>
        <nav aria-label="Footer">
          {FOOTER_LINKS.map((l) =>
            l.external ? (
              <a key={l.href} href={l.href}>
                {l.text} <span aria-hidden="true">↗</span>
              </a>
            ) : l.plain ? (
              // A file, not a page of the app, so no client-side routing.
              <a key={l.href} href={l.href}>
                {l.text}
              </a>
            ) : (
              <Link key={l.href} href={l.href}>
                {l.text}
              </Link>
            ),
          )}
        </nav>
      </footer>
    </div>
  )
}
