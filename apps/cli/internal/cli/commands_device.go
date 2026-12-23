package cli

import (
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"math"
	"os"
	"strings"
)

func outputSimpleActionResponse(raw []byte, outputFormat, successLine, sessionID string, stdout io.Writer) int {
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return client.ExitOK
	}
	if outputFormat == formatToon {
		var record map[string]json.RawMessage
		if json.Unmarshal(raw, &record) == nil {
			lines := []string{}
			keys := []string{"ok", "sessionId", "app", "appearance", "textSize", "increaseContrast", "reduceMotion", "location", "latitude", "longitude", "bundleId"}
			for _, key := range keys {
				if value, ok := record[key]; ok && strings.TrimSpace(string(value)) != "" && string(value) != "null" {
					lines = append(lines, key+": "+strings.TrimSpace(string(value)))
				}
			}
			if len(lines) > 0 {
				fmt.Fprintln(stdout, strings.Join(lines, "\n"))
				return client.ExitOK
			}
		}
		fmt.Fprintln(stdout, successLine)
		return client.ExitOK
	}
	fmt.Fprintln(stdout, successLine)
	return client.ExitOK
}

func runClearData(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	pos := args.Positionals
	if len(pos) == 0 {
		return fail(stderr, "Usage: mote clear-data [sessionId] <app> [--json]")
	}
	explicit, rest := splitOptionalActionSession(pos, getenv)
	if len(rest) == 0 || strings.TrimSpace(rest[0]) == "" {
		return fail(stderr, "Usage: mote clear-data [sessionId] <app> [--json]")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	app := strings.TrimSpace(rest[0])
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/clear-data", map[string]any{"app": app}, 60_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	return outputSimpleActionResponse(raw, outputFormat, fmt.Sprintf("Cleared data for %s on session %s.", app, sessionID), sessionID, stdout)
}

func runAppearance(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	pos := args.Positionals
	if len(pos) == 0 {
		return fail(stderr, "Usage: mote appearance [sessionId] dark|light [--json]")
	}
	explicit, rest := splitOptionalActionSession(pos, getenv)
	if len(rest) == 0 || strings.TrimSpace(rest[0]) == "" {
		return fail(stderr, "Usage: mote appearance [sessionId] dark|light [--json]")
	}
	mode := strings.ToLower(strings.TrimSpace(rest[0]))
	if mode != "dark" && mode != "light" {
		return fail(stderr, "appearance must be dark or light.")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/appearance", map[string]any{"appearance": mode}, 30_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	return outputSimpleActionResponse(raw, outputFormat, fmt.Sprintf("Set %s appearance on session %s.", mode, sessionID), sessionID, stdout)
}

func runLocation(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	pos := args.Positionals
	if len(pos) == 0 {
		return fail(stderr, "Usage: mote location [sessionId] <lat> <lng> [--json]")
	}
	explicit, rest := splitOptionalActionSession(pos, getenv)
	if len(rest) < 2 {
		return fail(stderr, "Usage: mote location [sessionId] <lat> <lng> [--json]")
	}
	lat, okLat := parseFiniteNumber(rest[0])
	lng, okLng := parseFiniteNumber(rest[1])
	if !okLat || !okLng || math.IsNaN(lat) || math.IsNaN(lng) || lat < -90 || lat > 90 || lng < -180 || lng > 180 {
		return fail(stderr, "latitude must be in [-90,90] and longitude in [-180,180].")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/location", map[string]any{
		"latitude":  lat,
		"longitude": lng,
	}, 30_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	return outputSimpleActionResponse(raw, outputFormat, fmt.Sprintf("Set location %s, %s on session %s.", formatNumber(lat), formatNumber(lng), sessionID), sessionID, stdout)
}

func runPush(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	pos := args.Positionals
	if len(pos) == 0 {
		return fail(stderr, "Usage: mote push [sessionId] <payload.json> [--bundle <bundleId>] [--push-type <alert|background|liveactivity>] [--json]")
	}
	explicit, rest := splitOptionalActionSession(pos, getenv)
	if len(rest) == 0 || strings.TrimSpace(rest[0]) == "" {
		return fail(stderr, "Usage: mote push [sessionId] <payload.json> [--bundle <bundleId>] [--push-type <alert|background|liveactivity>] [--json]")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	var data []byte
	var readErr error
	if rest[0] == "-" {
		data, readErr = io.ReadAll(stdinReader)
	} else {
		data, readErr = os.ReadFile(rest[0])
	}
	if readErr != nil {
		return fail(stderr, "failed to read push payload: %v", readErr)
	}
	var parsedPayload any
	if err := json.Unmarshal(data, &parsedPayload); err != nil {
		return fail(stderr, "push payload must be valid JSON: %v", err)
	}
	if _, ok := parsedPayload.(map[string]any); !ok {
		return fail(stderr, "push payload must be a JSON object.")
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	payload := map[string]any{"payload": parsedPayload}
	if bundle, ok := args.stringFlagAny("bundle", "bundle-id", "bundleId"); ok && strings.TrimSpace(bundle) != "" {
		payload["bundleId"] = strings.TrimSpace(bundle)
	}
	if pushType, ok := args.stringFlagAny("push-type", "pushType"); ok && strings.TrimSpace(pushType) != "" {
		normalized := strings.ToLower(strings.TrimSpace(pushType))
		payload["pushType"] = normalized
		if parsedMap, ok := parsedPayload.(map[string]any); ok {
			if _, exists := parsedMap["apns-push-type"]; !exists {
				parsedMap["apns-push-type"] = normalized
			}
		}
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/push", payload, 60_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	return outputSimpleActionResponse(raw, outputFormat, fmt.Sprintf("Sent push notification on session %s.", sessionID), sessionID, stdout)
}
