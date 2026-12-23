import { defineConfig } from "cf/config";

export default defineConfig({
	worker: {
		name: "mote",
		workersDev: false,
		previewUrls: false,
		compatibilityDate: "2026-12-01",
		assets: {
			notFoundHandling: "single-page-application",
		},
		domains: [
			"mote.now",
		],
	},
});
