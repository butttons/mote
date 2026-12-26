// Adapted from simslim (https://github.com/interlap/simslim),
// Copyright (c) 2026 Interlap, MIT License.

package simslim

import (
	"context"
	"strconv"
	"strings"
)

// SupportsPersistentOverrides reports whether a runtime supports host-side
// disabled.plist persistence across boots (iOS 18.5+ / all modern runtimes).
// Unknown or empty runtime IDs default to true so callers still attempt
// pre-boot slimming.
func SupportsPersistentOverrides(runtimeID string) bool {
	platform, ver := parseRuntime(runtimeID)
	if platform == "" || ver == "" {
		return true
	}
	if platform != "iOS" {
		return true
	}
	parts := strings.Split(ver, ".")
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return true
	}
	minor := 0
	if len(parts) > 1 {
		minor, _ = strconv.Atoi(parts[1])
	}
	return major > 18 || (major == 18 && minor >= 5)
}

// PreBootSlim writes launchd disable overrides for udid to the host-side
// disabled.plist before `simctl boot` runs. Because launchd_sim reads
// disabled.plist at startup, disabled daemons never launch at all — zero
// extra boot cycle and <1ms host overhead.
func PreBootSlim(udid, runtimeID string, profile Profile) (int, error) {
	udid = strings.TrimSpace(udid)
	if udid == "" {
		return 0, nil
	}
	d := Device{UDID: udid, RuntimeID: runtimeID}
	desired := profile.DesiredForDevice(d)
	current, err := ReadDisabledStore(udid)
	if err != nil {
		return 0, err
	}
	toDisable, toEnable := Delta(current, desired, ManagedSet())
	if len(toDisable) == 0 && len(toEnable) == 0 {
		return len(desired), nil
	}
	if err := WriteDisabledStore(udid, toDisable, toEnable); err != nil {
		return 0, err
	}
	return len(desired), nil
}

// ApplyLiveSlim stops and disables the profile's daemons on an already-booted
// simulator (e.g. attached simulator or iOS < 18.5 fallback) without rebooting.
func ApplyLiveSlim(ctx context.Context, udid, runtimeID string, profile Profile) (int, error) {
	udid = strings.TrimSpace(udid)
	if udid == "" {
		return 0, nil
	}
	d := Device{UDID: udid, RuntimeID: runtimeID, State: "Booted"}
	desired := profile.DesiredForDevice(d)
	labels := sortedKeys(desired)
	if err := StopServicesLive(ctx, d, labels); err != nil {
		return 0, err
	}
	return len(labels), nil
}
