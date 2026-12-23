import { bindings, defineConfig } from "cf/config";

export default defineConfig({
	worker: {
		name: "mote-telemetry",
		entrypoint: "./src/index.ts",
		compatibilityDate: "2026-12-18",
		workersDev: false,
		previewUrls: false,
		domains: ["t.mote.now"],
		env: {
			TELEMETRY: bindings.analyticsEngineDataset({ name: "mote_telemetry" }),
			WEB_ANALYTICS: bindings.analyticsEngineDataset({ name: "mote_web_analytics" }),
		},
	},
});
