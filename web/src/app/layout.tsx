import "./globals.css";
import type { Metadata, Viewport } from "next";
import local from "next/font/local";
import type { ReactNode } from "react";

// Loaded first, and stood in for by a font of the same width, so that no line breaks anew when they arrive.
const poster = local({ src: "../../node_modules/@fontsource/league-gothic/files/league-gothic-latin-400-normal.woff2", variable: "--font-poster" });
const body = local({ src: "../../node_modules/@fontsource-variable/archivo/files/archivo-latin-wght-normal.woff2", weight: "100 900", variable: "--font-body" });
const mono = local({ src: [{ path: "../../node_modules/@fontsource/ibm-plex-mono/files/ibm-plex-mono-latin-400-normal.woff2", weight: "400" }, { path: "../../node_modules/@fontsource/ibm-plex-mono/files/ibm-plex-mono-latin-500-normal.woff2", weight: "500" }],
  variable: "--font-mono", adjustFontFallback: false, fallback: ["ui-monospace", "monospace"] });

export const metadata: Metadata = {
  title: "RUSH: two buyers, one seat",
  description: "Two buyers try to book the same seat. Watch the race, then see which order survives.",
};
export const viewport: Viewport = { width: "device-width", initialScale: 1, themeColor: "#101315" };

// Runs before anything is drawn. Whatever happens afterwards, the page is there after two seconds.
const arriving = `if(/[?&]tour=/.test(location.search)){var c=document.documentElement.classList;c.add("arriving");setTimeout(function(){c.remove("arriving")},2000)}`;

export default function Layout({ children }: { children: ReactNode }) {
  return (
    <html lang="en" className={`${poster.variable} ${body.variable} ${mono.variable}`} suppressHydrationWarning>
      <head><script dangerouslySetInnerHTML={{ __html: arriving }} /></head>
      <body>{children}</body>
    </html>
  );
}
