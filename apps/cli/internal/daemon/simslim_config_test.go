package daemon

import (
	"testing"
)

func TestIosSlimConfigPersistenceAndValidation(t *testing.T) {
	tmp := t.TempDir()
	env := map[string]string{
		"MOTE_CONFIG_DIR":      tmp,
		"MOTE_IOS_SLIM_MODE":   "auto",
		"MOTE_IOS_SLIM_EXCEPT": "store,photos",
		"MOTE_IOS_SLIM_KEEP":   "com.apple.chronod",
	}
	cfg := LoadConfig(func(k string) string { return env[k] })
	if cfg.IosSlimMode != "auto" {
		t.Fatalf("expected iosSlimMode=auto from env, got %q", cfg.IosSlimMode)
	}
	if len(cfg.IosSlimExcept) != 2 || len(cfg.IosSlimKeep) != 1 {
		t.Fatalf("unexpected env slim lists: except=%v keep=%v", cfg.IosSlimExcept, cfg.IosSlimKeep)
	}

	// Patch to valid slim mode + persist.
	next, apiErr := ValidateHostConfigPatch(cfg, map[string]any{
		"iosSlimMode":   "slim",
		"iosSlimExcept": []any{"store"},
		"iosSlimKeep":   []any{"com.apple.apsd"},
	})
	if apiErr != nil {
		t.Fatalf("ValidateHostConfigPatch valid failed: %v", apiErr)
	}
	if err := WritePersistedHostSettings(tmp, next); err != nil {
		t.Fatalf("WritePersistedHostSettings: %v", err)
	}

	reloaded := LoadConfig(func(k string) string {
		if k == "MOTE_CONFIG_DIR" {
			return tmp
		}
		return ""
	})
	ApplyPersistedHostSettings(reloaded)
	if reloaded.IosSlimMode != "slim" || len(reloaded.IosSlimExcept) != 1 || reloaded.IosSlimExcept[0] != "store" || len(reloaded.IosSlimKeep) != 1 || reloaded.IosSlimKeep[0] != "com.apple.apsd" {
		t.Fatalf("persisted slim config mismatch: mode=%q except=%v keep=%v", reloaded.IosSlimMode, reloaded.IosSlimExcept, reloaded.IosSlimKeep)
	}

	// Invalid mode rejected.
	if _, err := ValidateHostConfigPatch(reloaded, map[string]any{"iosSlimMode": "turbo"}); err == nil {
		t.Errorf("expected invalid iosSlimMode to fail validation")
	}
	// Unknown category rejected.
	if _, err := ValidateHostConfigPatch(reloaded, map[string]any{"iosSlimExcept": []any{"not-a-category"}}); err == nil {
		t.Errorf("expected unknown iosSlimExcept category to fail validation")
	}
}
