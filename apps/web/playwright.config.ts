import { defineConfig } from "@playwright/test"
import fs from "node:fs"

const hasSystemChrome = fs.existsSync("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
const channel = process.env.MOTE_PW_CHANNEL || (hasSystemChrome ? "chrome" : undefined)

export default defineConfig({
  testDir: "./e2e",
  timeout: 90_000,
  retries: 0,
  workers: 1,
  reporter: [["list"]],
  use: {
    headless: true,
    viewport: { width: 1440, height: 900 },
    ...(channel ? { channel } : {})
  }
})
