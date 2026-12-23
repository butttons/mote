package daemon

import (
	"fmt"
	"strings"
)

// matchesRuntime reports whether a template's runtime satisfies a --runtime
// filter such as "26.4" or "iOS 26.4" (case-insensitive substring match).
func matchesRuntime(template DriverTemplate, runtime string) bool {
	needle := strings.ToLower(strings.TrimSpace(runtime))
	if needle == "" {
		return true
	}
	return strings.Contains(strings.ToLower(template.Runtime), needle)
}

// filterPinnedTemplates restricts templates to the host's pinnedDevices (by id,
// name, UDID or AVD). An empty pin list, or pins that match nothing, leaves the
// list unchanged so a stale pin never hides every device.
func filterPinnedTemplates(templates []DriverTemplate, pinned []string) []DriverTemplate {
	if len(pinned) == 0 {
		return templates
	}
	out := []DriverTemplate{}
	for _, t := range templates {
		for _, p := range pinned {
			if matchesTemplate(t, p) {
				out = append(out, t)
				break
			}
		}
	}
	if len(out) == 0 {
		return templates
	}
	return out
}

func matchesTemplateWithLabels(template DriverTemplate, query string, labels map[string]string) bool {
	if matchesTemplate(template, query) {
		return true
	}
	if len(labels) == 0 {
		return false
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return false
	}
	label := deviceLabelFor(labels, template)
	return label != "" && strings.ToLower(strings.TrimSpace(label)) == needle
}

func templateCandidates(templates []DriverTemplate, platform, query, runtime string, labels ...map[string]string) []DriverTemplate {
	var labelMap map[string]string
	if len(labels) > 0 {
		labelMap = labels[0]
	}
	out := []DriverTemplate{}
	query = strings.TrimSpace(query)
	for _, t := range templates {
		if !matchesRuntime(t, runtime) {
			continue
		}
		if query != "" {
			if !matchesTemplateWithLabels(t, query, labelMap) {
				continue
			}
		} else if platform == "ios" && !strings.Contains(strings.ToLower(t.Name), "iphone") {
			continue
		}
		out = append(out, t)
	}
	if query == "" && len(out) == 0 {
		// No iPhone (or Android) default rule hit: any template at all.
		for _, t := range templates {
			if matchesRuntime(t, runtime) {
				out = append(out, t)
			}
		}
	}
	return out
}

func templateCandidateDetails(candidates []DriverTemplate) []map[string]any {
	rows := make([]map[string]any, 0, len(candidates))
	for _, c := range candidates {
		rows = append(rows, map[string]any{"id": c.ID, "name": c.Name, "runtime": c.Runtime, "udid": c.UDID})
	}
	return rows
}

// resolveTemplate returns exactly one template or a structured error:
// DEVICE_NOT_FOUND for zero candidates, DEVICE_AMBIGUOUS for more than one.
func resolveTemplate(templates []DriverTemplate, platform, query, runtime string, labels ...map[string]string) (*DriverTemplate, *ApiError) {
	candidates := templateCandidates(templates, platform, query, runtime, labels...)
	switch len(candidates) {
	case 1:
		return &candidates[0], nil
	case 0:
		return nil, nil
	}
	label := query
	if label == "" {
		label = "(default)"
	}
	return nil, NewApiError(409, "DEVICE_AMBIGUOUS",
		fmt.Sprintf(`%d %s devices match "%s". Pass --device <id|udid> and/or --runtime <version>, or set pinnedDevices.`, len(candidates), platform, label),
		map[string]any{"platform": platform, "candidates": templateCandidateDetails(candidates)})
}

// filterPinnedTemplatesByPlatform applies pinnedDevices independently per
// platform so pinning an iPhone never hides every Android AVD (and vice versa).
func filterPinnedTemplatesByPlatform(templates []DriverTemplate, pinned []string) []DriverTemplate {
	if len(pinned) == 0 {
		return templates
	}
	byPlatform := map[string][]DriverTemplate{}
	order := []string{}
	for _, t := range templates {
		if _, ok := byPlatform[t.Platform]; !ok {
			order = append(order, t.Platform)
		}
		byPlatform[t.Platform] = append(byPlatform[t.Platform], t)
	}
	out := []DriverTemplate{}
	for _, p := range order {
		out = append(out, filterPinnedTemplates(byPlatform[p], pinned)...)
	}
	return out
}

func deviceLabelFor(labels map[string]string, t DriverTemplate) string {
	for _, key := range []string{t.ID, t.UDID, t.AVD, t.Name} {
		if key != "" {
			if label := strings.TrimSpace(labels[key]); label != "" {
				return label
			}
		}
	}
	return ""
}

func runtimeSuffix(runtime string) string {
	if strings.TrimSpace(runtime) == "" {
		return ""
	}
	return fmt.Sprintf(` on runtime "%s"`, runtime)
}
