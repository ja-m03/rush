import type { NextConfig } from "next";
import { fileURLToPath } from "node:url";

const config: NextConfig = {
  output: "export",
  trailingSlash: true,
  reactStrictMode: true,
  // Set RUSH_BASE_PATH=/name to build for hosting below a subpath.
  basePath: process.env.RUSH_BASE_PATH ?? "",
  env: { NEXT_PUBLIC_BASE_PATH: process.env.RUSH_BASE_PATH ?? "" },
  turbopack: { root: fileURLToPath(new URL(".", import.meta.url)) },
};
export default config;
