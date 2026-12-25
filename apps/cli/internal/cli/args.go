package cli

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// ParsedArgs mirrors apps/cli/src/lib.ts parseArgs semantics: flags may appear
// anywhere, support --key=value, and known boolean flags do not consume the
// following argument.
type ParsedArgs struct {
	Positionals []string
	Flags       map[string]any
}

var booleanFlagNames = map[string]bool{
	"json":                   true,
	"human":                  true,
	"quiet":                  true,
	"help":                   true,
	"version":                true,
	"no-qr":                  true,
	"install-launchd":        true,
	"record":                 true,
	"no-record":              true,
	"no-pool":                true,
	"settle":                 true,
	"exact":                  true,
	"exists":                 true,
	"auto-dismiss-alerts":    true,
	"no-auto-dismiss-alerts": true,
	"grant-permissions":      true,
	"no-grant-permissions":   true,
	"continue-on-error":      true,
	"no-snapshot-on-error":   true,
	"stdin":                  true,
	"no-ws":                  true,
	"window":                 true,
	"visual":                 true,
	"mask-status-bar":        true,
	"errors":                 true,
	"full":                   true,
	"logs":                   true,
	"launch":                 true,
	"fix":                    true,
	"check":                  true,
	"force":                  true,
	"force-stop":             true,
	"auto-port":              true,
}

func parseArgs(argv []string) ParsedArgs {
	parsed := ParsedArgs{Flags: map[string]any{}}
	for i := 0; i < len(argv); i++ {
		token := argv[i]
		if token == "--" {
			parsed.Positionals = append(parsed.Positionals, argv[i+1:]...)
			break
		}
		if token == "-h" {
			parsed.Flags["help"] = true
			continue
		}
		if token == "-q" {
			parsed.Flags["quiet"] = true
			continue
		}
		if token == "-o" {
			if i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "--") {
				parsed.Flags["out"] = argv[i+1]
				i++
			} else {
				parsed.Flags["out"] = true
			}
			continue
		}
		if strings.HasPrefix(token, "-o=") {
			parsed.Flags["out"] = token[3:]
			continue
		}
		if strings.HasPrefix(token, "--") {
			body := token[2:]
			if eq := strings.IndexByte(body, '='); eq != -1 {
				flagName, flagValue := body[:eq], body[eq+1:]
				if flagName == "long-press" {
					parts := strings.FieldsFunc(flagValue, func(r rune) bool { return r == ',' || r == ' ' })
					parsed.Flags[flagName] = parts
				} else {
					parsed.Flags[flagName] = flagValue
				}
				continue
			}
			if body == "long-press" {
				values := []string{}
				for i+1 < len(argv) && len(values) < 3 {
					next := argv[i+1]
					if strings.HasPrefix(next, "--") || next == "-h" || next == "-q" {
						break
					}
					values = append(values, next)
					i++
				}
				parsed.Flags[body] = values
				continue
			}
			if body == "version" && len(parsed.Positionals) > 0 && isUpdateCommand(parsed.Positionals[0]) {
				if i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-") {
					parsed.Flags[body] = argv[i+1]
					i++
					continue
				}
				parsed.Flags[body] = true
				continue
			}
			if body == "settle" && i+1 < len(argv) {
				if _, err := strconv.Atoi(argv[i+1]); err == nil {
					parsed.Flags[body] = argv[i+1]
					i++
					continue
				}
			}
			if booleanFlagNames[body] {
				parsed.Flags[body] = true
				continue
			}
			if i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "--") {
				parsed.Flags[body] = argv[i+1]
				i++
			} else {
				parsed.Flags[body] = true
			}
			continue
		}
		parsed.Positionals = append(parsed.Positionals, token)
	}
	return parsed
}

func withPositionals(args ParsedArgs, positionals []string) ParsedArgs {
	return ParsedArgs{Positionals: positionals, Flags: args.Flags}
}

func (a ParsedArgs) stringFlag(name string) (string, bool) {
	value, ok := a.Flags[name]
	if !ok {
		return "", false
	}
	str, ok := value.(string)
	return str, ok
}

func (a ParsedArgs) stringFlagAny(names ...string) (string, bool) {
	for _, name := range names {
		if value, ok := a.stringFlag(name); ok {
			return value, true
		}
	}
	return "", false
}

func (a ParsedArgs) boolFlag(name string) bool {
	value, ok := a.Flags[name]
	if !ok {
		return false
	}
	b, ok := value.(bool)
	return ok && b
}

// truthyFlag accepts both `--record` and `--record=true`, matching the TS CLI
// for flags whose parser path handles the string form explicitly.
func (a ParsedArgs) truthyFlag(name string) bool {
	value, ok := a.Flags[name]
	if !ok {
		return false
	}
	switch v := value.(type) {
	case bool:
		return v
	case string:
		return v == "true"
	default:
		return false
	}
}

func isNumericToken(token string) bool {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" || strings.HasPrefix(token, "@") {
		return false
	}
	_, ok := parseFiniteNumber(trimmed)
	return ok
}

func parseFiniteNumber(raw string) (float64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	value, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	return value, true
}

func formatNumber(value float64) string {
	if value == 0 {
		return "0"
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}

var selectorPattern = regexp.MustCompile(`(?i)^(?:id|role|text|label|value|enabled|ref)==?`)

func looksLikeSelector(query string) bool {
	return strings.HasPrefix(query, "@") || selectorPattern.MatchString(query)
}
