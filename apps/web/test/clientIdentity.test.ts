import { describe, expect, it } from "vitest"
import { detectClientLabel } from "../src/api/clientIdentity.ts"

describe("detectClientLabel", () => {
  it("names the OS and browser", () => {
    expect(detectClientLabel("Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1", 5)).toBe("iOS · Safari")
    expect(detectClientLabel("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Safari/537.36", 0)).toBe("macOS · Chrome")
    expect(detectClientLabel("Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 Chrome/130.0 Mobile Safari/537.36", 5)).toBe("Android · Chrome")
    expect(detectClientLabel("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Version/18.0 Safari/605.1.15", 5)).toBe("iOS · Safari")
    expect(detectClientLabel("", 0)).toBeNull()
  })
})
