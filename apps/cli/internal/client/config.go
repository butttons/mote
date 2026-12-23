package client

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const DefaultHostURL = "http://127.0.0.1:6080"

type Host struct {
	Name  string `json:"name,omitempty"`
	URL   string `json:"url"`
	Token string `json:"token,omitempty"`
}

func HomeDir(getenv func(string) string) string {
	if home := strings.TrimSpace(getenv("HOME")); home != "" {
		return home
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return "."
}

func ConfigDirFor(getenv func(string) string) string {
	if dir := strings.TrimSpace(getenv("MOTE_CONFIG_DIR")); dir != "" {
		return dir
	}
	return filepath.Join(HomeDir(getenv), ".config", "mote")
}

func HostsFileFor(getenv func(string) string) string {
	return filepath.Join(ConfigDirFor(getenv), "hosts.json")
}

var (
	SchemePattern = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*://`)
	localPattern  = regexp.MustCompile(`(?i)^(localhost|127\.|0\.0\.0\.0|\[::1\]|10\.|192\.168\.)`)
)

func NormalizeHostURL(raw string) string {
	value := strings.TrimRight(strings.TrimSpace(raw), "/")
	if value == "" {
		return ""
	}
	if !SchemePattern.MatchString(value) {
		if localPattern.MatchString(value) {
			value = "http://" + value
		} else {
			value = "https://" + value
		}
	}
	return value
}

func IsValidHostURL(normalized string) bool {
	if normalized == "" {
		return false
	}
	u, err := ParseURL(normalized)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return u.Hostname() != ""
}

func HostNameFromURL(raw string) string {
	u, err := ParseURL(raw)
	if err == nil && u.Host != "" {
		return u.Host
	}
	return raw
}

func EnvToken(getenv func(string) string) string {
	return strings.TrimSpace(getenv("MOTE_AUTH_TOKEN"))
}

func ReadTrimmedFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func ReadLocalAuthToken(getenv func(string) string) string {
	return ReadTrimmedFile(filepath.Join(ConfigDirFor(getenv), "auth-token"))
}

func ReadHostsFile(getenv func(string) string) []Host {
	data, err := os.ReadFile(HostsFileFor(getenv))
	if err != nil {
		return nil
	}
	var entries []map[string]any
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil
	}
	seen := map[string]bool{}
	var hosts []Host
	for _, entry := range entries {
		rawURL, ok := entry["url"].(string)
		if !ok {
			continue
		}
		normalized := NormalizeHostURL(rawURL)
		if !IsValidHostURL(normalized) || seen[normalized] {
			continue
		}
		seen[normalized] = true
		name := ""
		if rawName, ok := entry["name"].(string); ok {
			name = strings.TrimSpace(rawName)
		}
		if name == "" {
			name = HostNameFromURL(normalized)
		}
		token := ""
		if rawToken, ok := entry["token"].(string); ok {
			token = strings.TrimSpace(rawToken)
		}
		hosts = append(hosts, Host{Name: name, URL: normalized, Token: token})
	}
	return hosts
}

// loadHosts matches the Node CLI host precedence:
//  1. MOTE_HOSTS (comma-separated URLs)
//  2. ~/.config/mote/hosts.json
//  3. MOTE_URL / http://127.0.0.1:6080
//
// Tokens come from MOTE_AUTH_TOKEN, a configured host token, or
// ~/.config/mote/auth-token.
func LoadHosts(getenv func(string) string) []Host {
	tokenFromEnv := EnvToken(getenv)

	if rawHosts := strings.TrimSpace(getenv("MOTE_HOSTS")); rawHosts != "" {
		seen := map[string]bool{}
		var hosts []Host
		for _, part := range strings.Split(rawHosts, ",") {
			normalized := NormalizeHostURL(part)
			if !IsValidHostURL(normalized) || seen[normalized] {
				continue
			}
			seen[normalized] = true
			hosts = append(hosts, Host{
				Name:  HostNameFromURL(normalized),
				URL:   normalized,
				Token: tokenFromEnv,
			})
		}
		if len(hosts) > 0 {
			return hosts
		}
	}

	if fileHosts := ReadHostsFile(getenv); len(fileHosts) > 0 {
		for i := range fileHosts {
			if fileHosts[i].Token == "" && tokenFromEnv != "" {
				fileHosts[i].Token = tokenFromEnv
			}
		}
		return fileHosts
	}

	rawURL := strings.TrimSpace(getenv("MOTE_URL"))
	hostURL := DefaultHostURL
	if rawURL != "" {
		hostURL = NormalizeHostURL(rawURL)
	}
	token := tokenFromEnv
	if token == "" {
		token = ReadLocalAuthToken(getenv)
	}
	return []Host{{
		Name:  HostNameFromURL(hostURL),
		URL:   hostURL,
		Token: token,
	}}
}
