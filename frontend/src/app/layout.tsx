import type { Metadata } from "next";
import localFont from "next/font/local";

import { DevApiStatus } from "@/features/health/dev-api-status";

import "./globals.css";

// Source Sans 3, the design's font (design/screens/), self-hosted in src/fonts (latin and
// latin-ext, SIL OFL; see src/fonts/README.md) so that no build or page reaches Google Fonts.
// It sets --font-source-sans for the rs-font-sans token, which the body uses (globals.css).
const sourceSans = localFont({
  src: [
    { path: "../fonts/SourceSans3-Regular.woff2", weight: "400", style: "normal" },
    { path: "../fonts/SourceSans3-Medium.woff2", weight: "500", style: "normal" },
    { path: "../fonts/SourceSans3-Bold.woff2", weight: "700", style: "normal" },
  ],
  variable: "--font-source-sans",
  display: "swap",
});

export const metadata: Metadata = {
  title: "ResearchSphere",
  description: "Find collaborators, write papers together and choose where to publish.",
};

// The root layout holds only the document. The (public) and (app) route groups add the
// signed-out top bar or the signed-in shell (docs/ui-guidelines.md). The page is white, as
// in design/screens; cards stand out by their border and shadow-card.
export default function RootLayout({ children }: LayoutProps<"/">) {
  return (
    <html lang="en" className={`${sourceSans.variable} h-full antialiased`}>
      <body className="flex min-h-full flex-col bg-rs-surface text-rs-text">
        {children}
        <DevApiStatus />
      </body>
    </html>
  );
}
