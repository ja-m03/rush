import { defineConfig } from "@playwright/test";

// Addresses come from `rush e2e`. The live project needs the running service.
// The replay project runs after that service has been stopped.
export default defineConfig({
  testDir: "e2e",
  timeout: 40_000,
  fullyParallel: true,
  workers: 4,
  forbidOnly: true,
  reporter: [["list"]],
  use: { browserName: "chromium", screenshot: "only-on-failure" },
  projects: [
    // One scenario runs at a time by design, so these take turns.
    { name: "live", testMatch: ["live.spec.ts", "crowd.live.spec.ts", "drills.live.spec.ts", "operations.live.spec.ts", "rehearsal.spec.ts"], workers: 1, use: { baseURL: process.env.RUSH_LIVE_URL } },
    { name: "replay", testMatch: "replay.spec.ts", use: { baseURL: process.env.RUSH_REPLAY_URL } },
    { name: "recovery", testMatch: "recovery.spec.ts", use: { baseURL: process.env.RUSH_REPLAY_URL } },
    { name: "line", testMatch: "line.spec.ts", use: { baseURL: process.env.RUSH_REPLAY_URL } },
    { name: "room", testMatch: "room.spec.ts", use: { baseURL: process.env.RUSH_REPLAY_URL } },
    { name: "drills", testMatch: "drills.spec.ts", use: { baseURL: process.env.RUSH_REPLAY_URL } },
    { name: "recording", testMatch: "recording.spec.ts", use: { baseURL: process.env.RUSH_REPLAY_URL } },
    { name: "site", testMatch: "site.spec.ts", use: { baseURL: process.env.RUSH_REPLAY_URL } },
    { name: "operations", testMatch: "operations.spec.ts", use: { baseURL: process.env.RUSH_REPLAY_URL } },
    { name: "dashboards", testMatch: "dashboards.spec.ts", workers: 1, use: { baseURL: process.env.RUSH_GRAFANA_URL } },
    // The review of P17, in all three engines. Two pages at a time, because each holds a thousand seats.
    { name: "design", testMatch: "design.spec.ts", use: { baseURL: process.env.RUSH_REPLAY_URL } },
    { name: "design-firefox", testMatch: "design.spec.ts", use: { baseURL: process.env.RUSH_REPLAY_URL, browserName: "firefox", launchOptions: { executablePath: process.env.RUSH_FIREFOX || undefined } } },
    { name: "design-webkit", testMatch: "design.spec.ts", use: { baseURL: process.env.RUSH_REPLAY_URL, browserName: "webkit" } },
    { name: "crowd", testMatch: "crowd.spec.ts", use: { baseURL: process.env.RUSH_REPLAY_URL } },
  ],
});
