package cli

import (
	"github.com/butttons/mote/apps/cli/internal/client"
	"strings"
	"testing"
)

func TestFormatStatusMetadataLines(t *testing.T) {
	active := 0.0
	max := 4.0
	health := client.Health{
		Host:           "mac-mini",
		Status:         "online",
		ActiveSessions: &active,
		MaxSessions:    &max,
		WarmSims: []client.WarmSimInfo{
			{
				TemplateID:    "t1",
				DeviceName:    "iPhone 17 Pro",
				Label:         "Primary",
				Platform:      "ios",
				Runtime:       "iOS 26.4",
				InstalledApps: []string{"com.example.app"},
			},
		},
		PersistedSessions: []client.PersistedSessionSummary{
			{
				Name:       "qa-login",
				Platform:   "ios",
				DeviceName: "iPhone 17 Pro",
				Runtime:    "iOS 26.4",
				UpdatedAt:  1700000000000,
			},
		},
		SavedStates: []string{"logged-in", "onboarding-done"},
	}

	human := formatStatus(health, nil, nil, false)
	for _, want := range []string{
		"Warm pool: iPhone 17 Pro (iOS 26.4) · label: Primary · apps: com.example.app",
		"Persisted: qa-login (ios · iPhone 17 Pro · iOS 26.4)",
		"Saved states: logged-in, onboarding-done",
	} {
		if !strings.Contains(human, want) {
			t.Fatalf("formatStatus missing %q in:\n%s", want, human)
		}
	}

	toon := formatStatusToon(health, nil, nil, false)
	for _, want := range []string{
		"warmPool: iPhone 17 Pro (iOS 26.4) · label: Primary · apps: com.example.app",
		"persisted: qa-login (ios · iPhone 17 Pro · iOS 26.4)",
		"savedStates: logged-in, onboarding-done",
	} {
		if !strings.Contains(toon, want) {
			t.Fatalf("formatStatusToon missing %q in:\n%s", want, toon)
		}
	}

	empty := formatStatus(client.Health{Host: "mac-mini", Status: "online", ActiveSessions: &active, MaxSessions: &max}, nil, nil, false)
	for _, forbidden := range []string{"Warm pool:", "Persisted:", "Saved states:"} {
		if strings.Contains(empty, forbidden) {
			t.Fatalf("formatStatus should omit %q when empty:\n%s", forbidden, empty)
		}
	}
}
