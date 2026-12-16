import { Inter } from "next/font/google"

// Inter with its optical-size axis, the dashboard's face. The landing and the
// docs both use it; Geist Mono, from the root layout, stays the mono.
export const inter = Inter({
  subsets: ["latin"],
  axes: ["opsz"],
  variable: "--font-inter",
  display: "swap",
})
