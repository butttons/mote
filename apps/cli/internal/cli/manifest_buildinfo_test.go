package cli

import "testing"

func TestParseEasBuildListReadsBuildIdentity(t *testing.T) {
	raw := []byte(`[{"id":"6f4f","gitCommitHash":"bc86b2dcaa03","appVersion":"1.8.0","appBuildVersion":"42","buildProfile":"preview-simulator","channel":"preview","artifacts":{"buildUrl":"https://expo.dev/a.apk"}}]`)
	got := parseEasBuildList(raw)
	want := EasBuildInfo{URL: "https://expo.dev/a.apk", ID: "6f4f", GitCommit: "bc86b2dcaa03", AppVersion: "1.8.0", BuildVersion: "42", Profile: "preview-simulator", Channel: "preview"}
	if got != want {
		t.Fatalf("parseEasBuildList = %+v, want %+v", got, want)
	}
	if parseEasBuildList([]byte(`[{"id":"x","artifacts":{}}]`)).URL != "" {
		t.Fatal("build without artifact URL should be skipped")
	}
}
