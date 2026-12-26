// Package simslim implements native iOS simulator slimming, dyld shared cache
// diagnostics, real phys_footprint measurement, post-clone hygiene, and
// on-demand service management ("auto" mode).
//
// Core algorithms and daemon catalogs are adapted from simslim
// (https://github.com/interlap/simslim), Copyright (c) 2026 Interlap, MIT License.
package simslim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Mode selects how mote slims cloned iOS simulators.
type Mode string

const (
	ModeOff  Mode = "off"
	ModeSlim Mode = "slim"
	ModeAuto Mode = "auto"
)

// NormalizeMode normalizes a slimming mode string, defaulting to ModeSlim.
func NormalizeMode(raw string) Mode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "off", "none", "disabled", "false", "0":
		return ModeOff
	case "auto", "on-demand":
		return ModeAuto
	case "slim", "on", "true", "1":
		return ModeSlim
	default:
		return ModeSlim
	}
}

// ParseMode validates a mode string strictly for API/config validation.
func ParseMode(raw string) (Mode, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "off":
		return ModeOff, true
	case "slim":
		return ModeSlim, true
	case "auto":
		return ModeAuto, true
	default:
		return "", false
	}
}

// Device identifies a simulator in CoreSimulator.
type Device struct {
	UDID      string `json:"udid"`
	Name      string `json:"name"`
	State     string `json:"state"`
	RuntimeID string `json:"runtimeId"`
	OSVersion string `json:"osVersion,omitempty"`
	DataPath  string `json:"dataPath,omitempty"`
	Set       string `json:"set,omitempty"`
}

// PlatformName returns the Apple platform name (iOS, watchOS, tvOS, visionOS)
// parsed from RuntimeID.
func (d Device) PlatformName() string {
	platform, _ := parseRuntime(d.RuntimeID)
	return platform
}

// RuntimeName returns a human-readable runtime label such as "iOS 27.2".
func (d Device) RuntimeName() string {
	return RuntimeDisplayName(d.RuntimeID)
}

// parseRuntime splits a CoreSimulator runtime identifier such as
// "com.apple.CoreSimulator.SimRuntime.iOS-27-2" into ("iOS", "27.2").
func parseRuntime(runtimeID string) (platform, version string) {
	const prefix = "com.apple.CoreSimulator.SimRuntime."
	raw := strings.TrimPrefix(strings.TrimSpace(runtimeID), prefix)
	if raw == "" || raw == strings.TrimSpace(runtimeID) {
		return "", ""
	}
	parts := strings.SplitN(raw, "-", 2)
	if len(parts) != 2 {
		return parts[0], ""
	}
	return parts[0], strings.ReplaceAll(parts[1], "-", ".")
}

// FeatureStatus reports whether all daemons backing a feature are enabled.
type FeatureStatus struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	OK       bool     `json:"ok"`
	Disabled []string `json:"disabled,omitempty"`
}

// DoctorOutput summarizes feature availability on a simulator.
type DoctorOutput struct {
	OK       bool            `json:"ok"`
	Features []FeatureStatus `json:"features"`
}

// ServicesOutput describes the result of a live enable/disable operation.
type ServicesOutput struct {
	Action       string   `json:"action"`
	UDID         string   `json:"udid"`
	Live         bool     `json:"live"`
	Labels       []string `json:"labels"`
	NotStarted   []string `json:"notStarted,omitempty"`
	StillEnabled []string `json:"stillEnabled,omitempty"`
}

// FindDevice looks up a simulator by UDID via `xcrun simctl list devices -j`.
func FindDevice(ctx context.Context, udid, set string) (Device, error) {
	args := simctlArgs(set, "list", "devices", "-j")
	out, err := exec.CommandContext(ctx, "xcrun", args...).Output()
	if err != nil {
		return Device{}, listError(err)
	}
	var parsed struct {
		Devices map[string][]struct {
			UDID     string `json:"udid"`
			Name     string `json:"name"`
			State    string `json:"state"`
			DataPath string `json:"dataPath"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return Device{}, fmt.Errorf("parse simctl list devices: %w", err)
	}
	for runtimeID, devs := range parsed.Devices {
		for _, dev := range devs {
			if strings.EqualFold(dev.UDID, udid) {
				_, ver := parseRuntime(runtimeID)
				return Device{
					UDID:      dev.UDID,
					Name:      dev.Name,
					State:     dev.State,
					RuntimeID: runtimeID,
					OSVersion: ver,
					DataPath:  dev.DataPath,
					Set:       set,
				}, nil
			}
		}
	}
	return Device{}, fmt.Errorf("simulator %s not found", udid)
}

func simctlArgs(set string, rest ...string) []string {
	args := []string{"simctl"}
	if strings.TrimSpace(set) != "" {
		args = append(args, "--set", set)
	}
	return append(args, rest...)
}

func listError(err error) error {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
		return fmt.Errorf("xcrun simctl list failed: %s", strings.TrimSpace(string(exitErr.Stderr)))
	}
	return fmt.Errorf("xcrun simctl list failed: %w", err)
}
