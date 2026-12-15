import { ArrowRightIcon, EyeOffIcon, PenLineIcon, PlugIcon, ServerIcon, SmartphoneIcon, TimerIcon, type LucideIcon } from "lucide-react"
import type { Metadata } from "next"
import Link from "next/link"
import { Fragment } from "react"
import { InboxDemo } from "@/components/landing/inbox-demo"
import { HubMark } from "@/lib/layout.shared"
import { appName, githubUrl, headline, siteDescription, siteImage, siteUrl } from "@/lib/shared"

const homeTitle = `${appName}: ${headline}`

export const metadata: Metadata = {
  title: { absolute: homeTitle },
  alternates: { canonical: "/" },
  // Page-level openGraph replaces the layout's, so it's complete here.
  openGraph: { type: "website", siteName: appName, locale: "en_US", url: "/", title: homeTitle, description: siteDescription, images: [siteImage] },
  twitter: { card: "summary_large_image", title: homeTitle, description: siteDescription, images: [siteImage] },
}

type Point = { href: string; title: string; line: string; icon: LucideIcon }

// Everything deeper lives in the docs. Each card links to the page that
// explains it instead of explaining it here.
const DOES: Point[] = [
  { href: "/docs/how-it-works", title: "One link per number", line: "Each number runs on its own, so trouble on one never reaches the others", icon: SmartphoneIcon },
  { href: "/docs/mcp", title: "Agents read over MCP", line: "Claude and other clients sign in and see only the numbers you pick", icon: PlugIcon },
  { href: "/docs/dashboard", title: "Drafts in your voice", line: "The reply advisor suggests answers from how you wrote before, and you press send", icon: PenLineIcon },
]

const QUIET: Point[] = [
  { href: "/docs/safety", title: "No read receipts or typing", line: "A chat you read here stays unread on the phone, and nobody sees you online", icon: EyeOffIcon },
  { href: "/docs/safety", title: "Paced like a person", line: "Background requests wait 40 to 100 seconds apart and stop in quiet hours", icon: TimerIcon },
  { href: "/docs/self-hosting", title: "On your own machine", line: "Two images you run, with the archive in files or storage you own", icon: ServerIcon },
]

const HEADLINE = headline.split(" ")

const jsonLd = {
  "@context": "https://schema.org",
  "@type": "SoftwareApplication",
  name: appName,
  description: siteDescription,
  url: siteUrl,
  image: `${siteUrl}${siteImage.url}`,
  applicationCategory: "CommunicationApplication",
  operatingSystem: "Linux (Docker)",
  author: { "@type": "Person", name: "Zakiego", url: "https://zakiego.com" },
  sameAs: githubUrl,
}

function Cards({ points }: { points: Point[] }) {
  return (
    <ul className="lp-bento">
      {points.map(({ href, title, line, icon: Icon }) => (
        <li key={title}>
          <Link href={href} className="lp-card">
            <span className="lp-card-icon" aria-hidden="true">
              <Icon />
            </span>
            <div>
              <h3 className="lp-card-title">
                {title}
                <ArrowRightIcon aria-hidden="true" className="lp-card-arrow size-4" />
              </h3>
              <p className="lp-card-text">{line}</p>
            </div>
          </Link>
        </li>
      ))}
    </ul>
  )
}

// The hub behind the closing line: the mark's spokes, drawn huge and faint.
const SPOKES = Array.from({ length: 6 }, (_, i) => {
  const a = (i * Math.PI) / 3 - Math.PI / 2
  return [Math.round(Math.cos(a) * 300), Math.round(Math.sin(a) * 300)] as const
})

export default function HomePage() {
  return (
    <main id="main" className="lp-main">
      <script type="application/ld+json" dangerouslySetInnerHTML={{ __html: JSON.stringify(jsonLd) }} />

      <section className="lp-wrap lp-hero">
        <p className="lp-experimental">Experimental</p>
        <div className="lp-intro">
          <h1 className="lp-h1">
            {HEADLINE.map((word, i) => (
              <Fragment key={i}>
                {i > 0 ? " " : null}
                <span className="lp-word" style={{ animationDelay: `${i * 40}ms` }}>
                  {word}
                </span>
              </Fragment>
            ))}
          </h1>
          <div className="lp-intro-side">
            <p className="lp-lede">It archives every chat on each number and serves them over an API, MCP and a dashboard</p>
            <div className="lp-cta-row">
              <Link href="/docs" className="lp-cta">
                Read the docs
              </Link>
              <Link href="/docs/quickstart" className="lp-cta lp-cta-ghost">
                Quickstart
              </Link>
            </div>
          </div>
        </div>
        <div className="lp-stagebox">
          <div className="lp-stage-bar" aria-hidden="true">
            <span>Fig 0.1 · The inbox</span>
            <span className="lp-live">
              <span className="lp-live-dot" />
              Demo data
            </span>
          </div>
          <div className="lp-stage">
            <span className="lp-cross" data-at="tl" aria-hidden="true" />
            <span className="lp-cross" data-at="tr" aria-hidden="true" />
            <span className="lp-cross" data-at="bl" aria-hidden="true" />
            <span className="lp-cross" data-at="br" aria-hidden="true" />
            <InboxDemo />
          </div>
        </div>
      </section>

      <hr className="lp-rule" />

      <section className="lp-wrap lp-section" aria-labelledby="does">
        <h2 id="does" className="lp-h2">
          One inbox <span className="lp-h2-dim">for every number</span>
        </h2>
        <Cards points={DOES} />
      </section>

      <hr className="lp-rule" />

      <section className="lp-wrap lp-section" aria-labelledby="quiet">
        <h2 id="quiet" className="lp-h2">
          Quiet on purpose <span className="lp-h2-dim">so the number stays safe</span>
        </h2>
        <Cards points={QUIET} />
      </section>

      <hr className="lp-rule" />

      <section className="lp-wrap lp-close" aria-labelledby="close">
        <svg className="lp-close-hub" viewBox="-400 -400 800 800" aria-hidden="true">
          {SPOKES.map(([x, y]) => (
            <Fragment key={`${x},${y}`}>
              <line x1="0" y1="0" x2={x} y2={y} strokeWidth={1} />
              <circle cx={x} cy={y} r={10} strokeWidth={1} />
            </Fragment>
          ))}
          <circle r={150} strokeWidth={1} strokeDasharray="3 9" className="lp-hub-dash" />
        </svg>
        <span className="lp-close-mark" aria-hidden="true">
          <HubMark />
        </span>
        <h2 id="close" className="lp-h2">
          Bring every number into one inbox
        </h2>
        <div className="lp-cta-row">
          <Link href="/docs" className="lp-cta lp-cta-big">
            Read the docs
          </Link>
          <Link href="/docs/quickstart" className="lp-cta lp-cta-ghost lp-cta-big">
            Try it with demo data
          </Link>
        </div>
      </section>

      <hr className="lp-rule" />
    </main>
  )
}
