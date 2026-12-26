// Adapted from simslim (https://github.com/interlap/simslim),
// Copyright (c) 2026 Interlap, MIT License.

package simslim

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// launchdJobDirs are the RuntimeRoot directories holding the job plists that
// launchd_sim bootstraps into the simulator's system domain.
var launchdJobDirs = []string{"System/Library/LaunchDaemons", "System/Library/LaunchAgents"}

// unloadChunk bounds how many plist paths go into one `launchctl unload`, so
// the argument list stays far below ARG_MAX.
const unloadChunk = 64

func parseRuntimeRoot(out []byte, runtimeID string) (string, error) {
	var parsed struct {
		Runtimes []struct {
			Identifier  string `json:"identifier"`
			RuntimeRoot string `json:"runtimeRoot"`
		} `json:"runtimes"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return "", fmt.Errorf("parse simctl list runtimes: %w", err)
	}
	for _, r := range parsed.Runtimes {
		if r.Identifier == runtimeID && r.RuntimeRoot != "" {
			return r.RuntimeRoot, nil
		}
	}
	return "", fmt.Errorf("runtime %s has no runtimeRoot", runtimeID)
}

func runtimeRoot(ctx context.Context, runtimeID string) (string, error) {
	out, err := exec.CommandContext(ctx, "xcrun", "simctl", "list", "runtimes", "-j").Output()
	if err != nil {
		return "", listError(err)
	}
	return parseRuntimeRoot(out, runtimeID)
}

// launchdJobPlists maps each label to the job plist that defines exactly that
// label. A plist is only used when its own Label key matches.
func launchdJobPlists(ctx context.Context, root string, labels []string, plistLabel func(context.Context, string) (string, error)) map[string]string {
	paths := make(map[string]string, len(labels))
	for _, label := range labels {
		if ctx.Err() != nil {
			break
		}
		for _, dir := range launchdJobDirs {
			path := filepath.Join(root, dir, label+".plist")
			if _, err := os.Stat(path); err != nil {
				continue
			}
			if got, err := plistLabel(ctx, path); err == nil && got == label {
				paths[label] = path
				break
			}
		}
	}
	return paths
}

func readPlistLabel(ctx context.Context, path string) (string, error) {
	out, err := exec.CommandContext(ctx, "plutil", "-extract", "Label", "raw", "-o", "-", path).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// parseLaunchctlList reads `launchctl list` rows: "PID<TAB>Status<TAB>Label".
func parseLaunchctlList(output string) map[string]bool {
	loaded := map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[2] == "Label" {
			continue
		}
		loaded[fields[2]] = true
	}
	return loaded
}

var printDisabledLine = regexp.MustCompile(`"([^"]+)"\s*=>\s*(disabled|enabled|true|false)`)

func parsePrintDisabled(output string) map[string]bool {
	disabled := map[string]bool{}
	for _, m := range printDisabledLine.FindAllStringSubmatch(output, -1) {
		if m[2] == "disabled" || m[2] == "true" {
			disabled[m[1]] = true
		}
	}
	return disabled
}

func readDisabledLive(ctx context.Context, set, udid string) (map[string]bool, error) {
	args := simctlArgs(set, "spawn", udid, "launchctl", "print-disabled", "system")
	out, err := exec.CommandContext(ctx, "xcrun", args...).Output()
	if err != nil {
		return nil, fmt.Errorf("launchctl print-disabled failed: %w", err)
	}
	return parsePrintDisabled(string(out)), nil
}

func loadedLabelsLive(ctx context.Context, set, udid string) (map[string]bool, error) {
	args := simctlArgs(set, "spawn", udid, "launchctl", "list")
	out, err := exec.CommandContext(ctx, "xcrun", args...).Output()
	if err != nil {
		return nil, fmt.Errorf("launchctl list failed: %w", err)
	}
	return parseLaunchctlList(string(out)), nil
}

func batchJobs(ctx context.Context, set, udid string, verb []string, paths []string) {
	for i := 0; i < len(paths); i += unloadChunk {
		end := i + unloadChunk
		if end > len(paths) {
			end = len(paths)
		}
		args := simctlArgs(set, "spawn", udid, "launchctl")
		args = append(args, verb...)
		args = append(args, paths[i:end]...)
		_ = exec.CommandContext(ctx, "xcrun", args...).Run()
	}
}

func stillToStop(labels []string, disabled, loaded map[string]bool) []string {
	var rest []string
	for _, l := range labels {
		if !disabled[l] || loaded[l] {
			rest = append(rest, l)
		}
	}
	return rest
}

func stillToStart(labels []string, disabled, loaded map[string]bool, loadable func(string) bool) []string {
	var rest []string
	for _, l := range labels {
		if disabled[l] || (!loaded[l] && loadable(l)) {
			rest = append(rest, l)
		}
	}
	return rest
}

// StopServicesLive stops and disables the named labels on a booted simulator
// without rebooting, using batched `launchctl unload -w` plus per-label
// disable+bootout fallback for any remainder.
func StopServicesLive(ctx context.Context, d Device, labels []string) error {
	if len(labels) == 0 {
		return nil
	}
	if d.RuntimeID != "" {
		if root, err := runtimeRoot(ctx, d.RuntimeID); err == nil {
			plists := launchdJobPlists(ctx, root, labels, readPlistLabel)
			var paths []string
			for _, l := range labels {
				if p := plists[l]; p != "" {
					paths = append(paths, p)
				}
			}
			if len(paths) > 0 {
				batchJobs(ctx, d.Set, d.UDID, []string{"unload", "-w"}, paths)
			}
		}
	}
	disabled, err := readDisabledLive(ctx, d.Set, d.UDID)
	if err != nil {
		return err
	}
	loaded, err := loadedLabelsLive(ctx, d.Set, d.UDID)
	if err != nil {
		return err
	}
	rest := stillToStop(labels, disabled, loaded)
	for _, l := range rest {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !disabled[l] {
			args := simctlArgs(d.Set, "spawn", d.UDID, "launchctl", "disable", "system/"+l)
			_ = exec.CommandContext(ctx, "xcrun", args...).Run()
		}
		if loaded[l] {
			args := simctlArgs(d.Set, "spawn", d.UDID, "launchctl", "bootout", "system/"+l)
			_ = exec.CommandContext(ctx, "xcrun", args...).Run()
		}
	}
	return nil
}

// StartServicesLive lifts disable overrides and loads the named labels on a
// booted simulator without rebooting.
func StartServicesLive(ctx context.Context, d Device, labels []string) ([]string, error) {
	if len(labels) == 0 {
		return nil, nil
	}
	disabled, err := readDisabledLive(ctx, d.Set, d.UDID)
	if err != nil {
		return nil, err
	}
	loaded, err := loadedLabelsLive(ctx, d.Set, d.UDID)
	if err != nil {
		return nil, err
	}
	var candidates []string
	for _, l := range labels {
		if disabled[l] || !loaded[l] {
			candidates = append(candidates, l)
		}
	}
	plists, haveRoot := map[string]string{}, false
	if d.RuntimeID != "" && len(candidates) > 0 {
		if root, err := runtimeRoot(ctx, d.RuntimeID); err == nil {
			plists, haveRoot = launchdJobPlists(ctx, root, candidates, readPlistLabel), true
		}
	}
	loadable := func(l string) bool { return plists[l] != "" || !haveRoot }
	var pending []string
	for _, l := range candidates {
		if disabled[l] || loadable(l) {
			pending = append(pending, l)
		}
	}
	if len(pending) == 0 {
		return nil, nil
	}
	var paths []string
	for _, l := range pending {
		if p := plists[l]; p != "" {
			paths = append(paths, p)
		}
	}
	if len(paths) > 0 {
		batchJobs(ctx, d.Set, d.UDID, []string{"load", "-w"}, paths)
		if disabled, err = readDisabledLive(ctx, d.Set, d.UDID); err != nil {
			return nil, err
		}
		if loaded, err = loadedLabelsLive(ctx, d.Set, d.UDID); err != nil {
			return nil, err
		}
	}
	for _, l := range pending {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if disabled[l] {
			args := simctlArgs(d.Set, "spawn", d.UDID, "launchctl", "enable", "system/"+l)
			_ = exec.CommandContext(ctx, "xcrun", args...).Run()
		}
		if p := plists[l]; p != "" && !loaded[l] {
			args := simctlArgs(d.Set, "spawn", d.UDID, "launchctl", "bootstrap", "system", p)
			_ = exec.CommandContext(ctx, "xcrun", args...).Run()
		}
	}
	disabled, err = readDisabledLive(ctx, d.Set, d.UDID)
	if err != nil {
		return nil, err
	}
	loaded, err = loadedLabelsLive(ctx, d.Set, d.UDID)
	if err != nil {
		return nil, err
	}
	var notStarted, still []string
	for _, l := range pending {
		switch {
		case disabled[l]:
			still = append(still, l)
		case !loaded[l] && loadable(l):
			notStarted = append(notStarted, l)
		}
	}
	if len(still) > 0 {
		return notStarted, fmt.Errorf("%d of %d services are still disabled: %s", len(still), len(pending), strings.Join(still, ", "))
	}
	return notStarted, nil
}

// ResolveServiceIDs sorts category IDs and managed daemon labels, rejecting unknown entries.
func ResolveServiceIDs(ids []string) (categories, labels []string, err error) {
	managed := ManagedSet()
	seenCat, seenLabel := map[string]bool{}, map[string]bool{}
	for _, id := range ids {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" || seenCat[trimmed] || seenLabel[trimmed] {
			continue
		}
		if _, ok := CategoryByID(trimmed); ok {
			seenCat[trimmed] = true
			categories = append(categories, trimmed)
		} else if managed[trimmed] {
			seenLabel[trimmed] = true
			labels = append(labels, trimmed)
		} else {
			return nil, nil, fmt.Errorf("unknown category or managed daemon %q", trimmed)
		}
	}
	sort.Strings(categories)
	sort.Strings(labels)
	return categories, labels, nil
}

// CoveredLabels expands category IDs and individual managed labels into a set.
func CoveredLabels(categories, labels []string) map[string]bool {
	covered := map[string]bool{}
	for _, id := range categories {
		if c, ok := CategoryByID(id); ok {
			for _, l := range c.Labels {
				covered[l] = true
			}
		}
	}
	managed := ManagedSet()
	for _, l := range labels {
		if managed[l] {
			covered[l] = true
		}
	}
	return covered
}

func enabledNeighbours(disabling, named []string, disabled map[string]bool) map[string]bool {
	covered := CoveredLabels(disabling, nil)
	for _, l := range named {
		delete(covered, l)
	}
	kept := map[string]bool{}
	for _, c := range Categories {
		if slices.Contains(disabling, c.ID) {
			continue
		}
		enabled, shares := true, false
		for _, l := range c.Labels {
			enabled = enabled && !disabled[l]
			shares = shares || covered[l]
		}
		if !enabled || !shares {
			continue
		}
		for _, l := range c.Labels {
			if covered[l] {
				kept[l] = true
			}
		}
	}
	return kept
}

// LiveToggle enables or disables categories/labels on a booted simulator without rebooting.
func LiveToggle(ctx context.Context, udid string, ids []string, enable bool) (ServicesOutput, error) {
	categories, labels, err := ResolveServiceIDs(ids)
	if err != nil {
		return ServicesOutput{}, err
	}
	if len(categories)+len(labels) == 0 {
		return ServicesOutput{}, fmt.Errorf("name at least one category ID or managed daemon")
	}
	if !enable {
		slimmable := SlimmableSet()
		for _, l := range labels {
			if !slimmable[l] {
				return ServicesOutput{}, fmt.Errorf("%s is never disabled: required for simulator compatibility", l)
			}
		}
	}
	d, err := FindDevice(ctx, udid, "")
	if err != nil {
		return ServicesOutput{}, err
	}
	if d.State != "Booted" {
		return ServicesOutput{}, fmt.Errorf("simulator %s is not booted (state=%s)", d.UDID, d.State)
	}
	action := "disable"
	if enable {
		action = "enable"
	}
	out := ServicesOutput{Action: action, UDID: d.UDID, Live: true, Labels: []string{}}
	if enable {
		out.Labels = sortedKeys(CoveredLabels(categories, labels))
		notStarted, err := StartServicesLive(ctx, d, out.Labels)
		out.NotStarted = notStarted
		return out, err
	}
	disabled, err := readDisabledLive(ctx, d.Set, d.UDID)
	if err != nil {
		return out, err
	}
	slimmable := SlimmableSet()
	covered := CoveredLabels(categories, labels)
	allowed := desiredForDevice(d, covered)
	kept := enabledNeighbours(categories, labels, disabled)
	for _, l := range sortedKeys(covered) {
		if allowed[l] && slimmable[l] && !kept[l] {
			out.Labels = append(out.Labels, l)
		} else {
			out.StillEnabled = append(out.StillEnabled, l)
		}
	}
	if len(out.Labels) == 0 {
		return out, nil
	}
	return out, StopServicesLive(ctx, d, out.Labels)
}
