package daemon

import "testing"

func TestParseAndroidPackageVersion(t *testing.T) {
	name, code := ParseAndroidPackageVersion("Packages:\n  Package [com.example.application]\n    versionCode=42 minSdk=24 targetSdk=35\n    versionName=1.8.0\n")
	if name != "1.8.0" || code != "42" {
		t.Fatalf("got %q %q", name, code)
	}
}

func TestParseIosListAppsReadsVersions(t *testing.T) {
	_, all := ParseIosListApps(`{"com.example.application":{"CFBundleIdentifier":"com.example.application","ApplicationType":"User","CFBundleDisplayName":"Example","CFBundleShortVersionString":"1.8.0","CFBundleVersion":"42"}}`)
	if len(all) != 1 || all[0].Version != "1.8.0" || all[0].Build != "42" || all[0].DisplayName != "Example" {
		t.Fatalf("got %+v", all)
	}
}
