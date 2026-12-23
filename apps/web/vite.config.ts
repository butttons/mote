import { DevToolsVite } from "@effect/ui-devtools/node"
import { defineConfig, type Plugin } from "vite"
import releasesJson from "../../releases.json" with { type: "json" }

// Where `vite dev` forwards `/api` (REST + the `/api/ws` WebSocket and the
// `/api/sessions/:id/stream` MJPEG feed). Point it at your mote daemon:
//
//   MOTE_API_URL=http://127.0.0.1:6080 pnpm --filter @mote/web dev
//
// If nothing answers `/api/health`, the viewer falls back to onboarding.
const apiTarget = process.env.MOTE_API_URL ?? "http://127.0.0.1:6080"
const appVersion = (releasesJson as ReadonlyArray<{ readonly version: string }>)[0]?.version ?? "0.0.0"
const buildId = process.env.MOTE_BUILD_ID ?? `${Date.now()}`

/** Writes `version.json` next to the bundle so open tabs can detect new deploys. */
const versionManifestPlugin = (version: string, id: string): Plugin => ({
  name: "mote-version-manifest",
  apply: "build",
  generateBundle() {
    this.emitFile({
      type: "asset",
      fileName: "version.json",
      source: `${JSON.stringify({ version, buildId: id })}\n`
    })
  }
})

export default defineConfig({
  define: {
    __MOTE_BUILD_ID__: JSON.stringify(buildId)
  },
  plugins: [
    versionManifestPlugin(appVersion, buildId),
    // Effect UI DevTools overlay + MCP server. Only active during `vite dev`;
    // builds, previews and Vitest runs are untouched.
    DevToolsVite.plugin({
      overlay: { position: "BottomLeft", exclude: ["Ticked"] }
    })
  ],
  server: {
    proxy: {
      "/api": { target: apiTarget, changeOrigin: true, ws: true }
    }
  },
  preview: {
    proxy: {
      "/api": { target: apiTarget, changeOrigin: true, ws: true }
    }
  },
  build: {
    target: "es2023",
    sourcemap: true,
    rolldownOptions: {
      output: {
        codeSplitting: {
          groups: [
            {
              name: "effect-ui",
              test: /[\\/]node_modules[\\/].*effect[\\/]dist[\\/]ui[\\/]/,
              includeDependenciesRecursively: false,
              priority: 20
            },
            {
              name: "effect-core",
              test: /[\\/]node_modules[\\/].*effect[\\/]/,
              includeDependenciesRecursively: false,
              priority: 10
            }
          ]
        }
      }
    }
  }
})