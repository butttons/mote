package daemon

import "testing"

func TestResolveTemplateAmbiguityAndRuntime(t *testing.T) {
	ts := []DriverTemplate{
		{ID: "A", Name: "iPhone 17 Pro", Platform: "ios", Runtime: "iOS 26.4", UDID: "A"},
		{ID: "B", Name: "iPhone 17 Pro", Platform: "ios", Runtime: "iOS 26.5", UDID: "B"},
		{ID: "C", Name: "iPhone 17", Platform: "ios", Runtime: "iOS 26.5", UDID: "C"},
	}
	if _, err := resolveTemplate(ts, "ios", "iPhone 17 Pro", ""); err == nil || err.Code != "DEVICE_AMBIGUOUS" {
		t.Fatalf("expected DEVICE_AMBIGUOUS, got %+v", err)
	}
	got, err := resolveTemplate(ts, "ios", "iPhone 17 Pro", "26.5")
	if err != nil || got == nil || got.ID != "B" {
		t.Fatalf("runtime should disambiguate: %+v %+v", got, err)
	}
	if got, err := resolveTemplate(ts, "ios", "nope", ""); got != nil || err != nil {
		t.Fatalf("zero matches must return nil,nil (caller reports DEVICE_NOT_FOUND)")
	}
	if _, err := resolveTemplate(ts, "ios", "", ""); err == nil || err.Code != "DEVICE_AMBIGUOUS" {
		t.Fatalf("default with several iPhones must be ambiguous")
	}
	pinned := filterPinnedTemplates(ts, []string{"C"})
	if got, err := resolveTemplate(pinned, "ios", "", ""); err != nil || got.ID != "C" {
		t.Fatalf("pin should make default unambiguous: %+v %+v", got, err)
	}
}
