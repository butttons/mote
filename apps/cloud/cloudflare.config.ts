import { bindings, defineConfig } from "cf/config";

export default defineConfig({
	worker: {
		name: "mote-cloud",
		entrypoint: "./src/index.ts",
		compatibilityDate: "2025-09-06",
		compatibilityFlags: ["nodejs_compat"],
		workersDev: false,
		previewUrls: false,
		observability: { enabled: true },
		domains: ["cloud.mote.now"],
		env: {
			DB: bindings.d1({ name: "doccast-db" }),
			REPLAYS_BUCKET: bindings.r2({ name: "mote-cloud-replays" }),
			// Share links point at the viewer, not this API origin.
			PUBLIC_BASE_URL: bindings.text("https://mote.now"),
		},
	},
});
