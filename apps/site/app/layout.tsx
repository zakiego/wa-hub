import type { Metadata, Viewport } from "next"
import { GeistMono } from "geist/font/mono"
import { Provider } from "@/components/provider"
import { inter } from "@/lib/landing-fonts"
import { appName, headline, siteDescription, siteImage, siteUrl } from "@/lib/shared"
import "./global.css"

export const metadata: Metadata = {
  metadataBase: new URL(siteUrl),
  title: { default: `${appName}: ${headline}`, template: `%s · ${appName}` },
  description: siteDescription,
  applicationName: appName,
  authors: [{ name: "Zakiego", url: "https://zakiego.com" }],
  openGraph: { type: "website", siteName: appName, locale: "en_US", images: [siteImage] },
  twitter: { card: "summary_large_image", images: [siteImage] },
}

export const viewport: Viewport = {
  themeColor: [
    { media: "(prefers-color-scheme: light)", color: "#fafafa" },
    { media: "(prefers-color-scheme: dark)", color: "#0f0f11" },
  ],
}

export default function Layout({ children }: LayoutProps<"/">) {
  return (
    <html lang="en" className={`${inter.variable} ${GeistMono.variable}`} suppressHydrationWarning>
      <body className="flex min-h-screen flex-col">
        <Provider>{children}</Provider>
      </body>
    </html>
  )
}
