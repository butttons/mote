package cli

import (
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func activityQuery(limit string, hasLimit bool, actor string, hasActor bool) string {
	params := url.Values{}
	if hasLimit {
		params.Set("limit", limit)
	}
	if hasActor {
		params.Set("actor", actor)
	}
	encoded := params.Encode()
	if encoded == "" {
		return ""
	}
	return "?" + encoded
}

func runActivity(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit := ""
	if len(args.Positionals) > 0 {
		if args.Positionals[0] == "" {
			return fail(stderr, "session id is required. Usage: mote activity [sessionId] [--limit N] [--actor human|agent] [--json]")
		}
		explicit = args.Positionals[0]
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, true))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	limit := ""
	hasLimit := false
	if rawLimit, ok := args.Flags["limit"]; ok {
		value, isString := rawLimit.(string)
		if !isString || strings.TrimSpace(value) == "" {
			return fail(stderr, "--limit must be a positive integer.")
		}
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed <= 0 {
			return fail(stderr, "--limit must be a positive integer.")
		}
		limit = strconv.Itoa(parsed)
		hasLimit = true
	}

	actor := ""
	hasActor := false
	if rawActor, ok := args.Flags["actor"]; ok {
		value, isString := rawActor.(string)
		if !isString {
			return fail(stderr, "--actor must be one of human or agent.")
		}
		normalized := strings.ToLower(strings.TrimSpace(value))
		if normalized != "human" && normalized != "agent" {
			return fail(stderr, "--actor must be one of human or agent.")
		}
		actor = normalized
		hasActor = true
	}

	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	suffix := "/activity" + activityQuery(limit, hasLimit, actor, hasActor)
	_, raw, err := client.RequestOnHosts(hosts, "GET", sessionID, suffix, nil, 30_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return 0
	}

	entries, err := parseActivityResponse(raw)
	if err != nil {
		return fail(stderr, "invalid activity response: %v", err)
	}
	if outputFormat == formatToon {
		fmt.Fprintln(stdout, formatActivityToon(sessionID, entries))
		return 0
	}
	for _, entry := range entries {
		fmt.Fprintln(stdout, formatActivityEntry(entry))
	}
	return 0
}

func parseActivityResponse(raw []byte) ([]client.ActivityEntry, error) {
	var response client.ActivityResponse
	if err := json.Unmarshal(raw, &response); err == nil && response.Activity != nil {
		return response.Activity, nil
	}
	// Tolerate hosts that still return a bare array.
	var entries []client.ActivityEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func formatActivityEntry(entry client.ActivityEntry) string {
	actor := entry.Actor
	if actor == "" {
		actor = "unknown"
	}
	if entry.ActorLabel != "" {
		actor += ":" + entry.ActorLabel
	}
	timestamp := time.UnixMilli(int64(entry.At)).Format("15:04:05")
	return fmt.Sprintf("[%s] %s %s", actor, timestamp, describeActivity(entry))
}

func firstNonEmptyActivity(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func describeActivity(entry client.ActivityEntry) string {
	action := firstNonEmptyActivity(entry.Command, entry.Kind, "event")
	geometry := entry.Geometry
	if geometry != nil {
		switch geometry.Kind {
		case "tap", "longpress":
			ref := firstNonEmptyActivity(geometry.Ref, entry.Ref)
			if ref != "" {
				if geometry.Label != "" {
					return fmt.Sprintf("%s %s %s", action, ref, jsonQuote(geometry.Label))
				}
				return fmt.Sprintf("%s %s", action, ref)
			}
			if geometry.X != nil && geometry.Y != nil {
				return fmt.Sprintf("%s (%.2f, %.2f)", action, *geometry.X, *geometry.Y)
			}
		case "fill":
			target := firstNonEmptyActivity(geometry.Ref, entry.Ref)
			if target == "" && geometry.X != nil && geometry.Y != nil {
				target = fmt.Sprintf("(%.2f, %.2f)", *geometry.X, *geometry.Y)
			}
			text := firstNonEmptyActivity(geometry.Text, entry.Args)
			parts := []string{action}
			if target != "" {
				parts = append(parts, target)
			}
			if text != "" {
				parts = append(parts, jsonQuote(text))
			}
			return strings.Join(parts, " ")
		case "type":
			text := firstNonEmptyActivity(geometry.Text, entry.Args)
			if text != "" {
				return fmt.Sprintf("%s %s", action, jsonQuote(text))
			}
		case "swipe":
			if geometry.X != nil && geometry.Y != nil && geometry.X2 != nil && geometry.Y2 != nil {
				return fmt.Sprintf("%s (%.2f, %.2f) -> (%.2f, %.2f)", action, *geometry.X, *geometry.Y, *geometry.X2, *geometry.Y2)
			}
		case "scroll":
			direction := firstNonEmptyActivity(geometry.Direction, entry.Args)
			if direction != "" {
				return fmt.Sprintf("%s %s", action, direction)
			}
		case "button":
			label := firstNonEmptyActivity(geometry.Label, entry.Args)
			if label != "" {
				return fmt.Sprintf("%s %s", action, label)
			}
		case "open":
			label := firstNonEmptyActivity(geometry.Label, entry.Args, strings.TrimPrefix(entry.Detail, "open "))
			if label != "" {
				return fmt.Sprintf("%s %s", action, label)
			}
		}
	}

	if entry.Ref != "" && (entry.Kind == "tap" || action == "tap" || action == "longpress" || entry.Kind == "fill" || action == "fill") {
		parts := []string{action, entry.Ref}
		if action == "fill" && entry.Args != "" {
			parts = append(parts, jsonQuote(entry.Args))
		}
		return strings.Join(parts, " ")
	}

	detail := strings.TrimSpace(entry.Detail)
	if detail != "" {
		if action == "install" && strings.HasPrefix(detail, "installed ") {
			return action + " " + strings.TrimPrefix(detail, "installed ")
		}
		if strings.HasPrefix(detail, action) {
			return detail
		}
		return action + " " + detail
	}
	if entry.Args != "" {
		return action + " " + entry.Args
	}
	return action
}
