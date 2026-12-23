package client

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

const DefaultViewURL = "https://mote.now/app"

func IsLoopbackHostURL(raw string) bool {
	parsed, err := ParseURL(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// HostServesOwnViewer mirrors internal/daemon's servesViewer: loopback and
// private LAN/.local hosts serve /app locally; public hostnames are API-only.
func HostServesOwnViewer(hostURL string) bool {
	parsed, err := ParseURL(strings.TrimSpace(hostURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast())
}

// ViewerBaseURL picks the viewer origin for links: explicit MOTE_VIEW_URL wins,
// otherwise self-hosted local/LAN hosts use <host>/app and public hosts use DefaultViewURL.
func ViewerBaseURL(hostURL string, getenv func(string) string) string {
	base := ""
	if getenv != nil {
		base = strings.TrimSpace(getenv("MOTE_VIEW_URL"))
	}
	if base == "" {
		if HostServesOwnViewer(hostURL) {
			base = strings.TrimRight(strings.TrimSpace(hostURL), "/") + "/app"
		} else {
			base = DefaultViewURL
		}
	}
	return strings.TrimRight(base, "/")
}

// ViewerDomain is the `:domain` segment of viewer URLs (`/app/<domain>/sessions/<id>`).
func ViewerDomain(hostURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(hostURL))
	if err != nil || parsed.Host == "" {
		return "localhost"
	}
	return parsed.Host
}

// SelectHostByFlag narrows hosts to the one named (or with the URL given) by
// --host. Explicit http(s):// URLs not in hosts are targeted directly, using
// MOTE_AUTH_TOKEN or the local auth-token file for loopback URLs.
func SelectHostByFlag(hosts []Host, selector string, getenv func(string) string) ([]Host, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return hosts, nil
	}
	want := strings.TrimRight(strings.ToLower(selector), "/")
	for _, h := range hosts {
		if strings.ToLower(h.Name) == want || strings.TrimRight(strings.ToLower(h.URL), "/") == want {
			return []Host{h}, nil
		}
	}
	if SchemePattern.MatchString(selector) {
		normalized := strings.TrimRight(selector, "/")
		if !IsValidHostURL(normalized) {
			return nil, fmt.Errorf("invalid host URL %q", selector)
		}
		token := ""
		if getenv != nil {
			token = EnvToken(getenv)
			if token == "" && IsLoopbackHostURL(normalized) {
				token = ReadLocalAuthToken(getenv)
			}
		}
		return []Host{{
			Name:  HostNameFromURL(normalized),
			URL:   normalized,
			Token: token,
		}}, nil
	}
	names := make([]string, 0, len(hosts))
	for _, h := range hosts {
		label := h.Name
		if label == "" {
			label = h.URL
		}
		names = append(names, label)
	}
	return nil, fmt.Errorf("unknown host %q. Configured hosts: %s", selector, strings.Join(names, ", "))
}

func FormatNumber(value float64) string {
	if value == 0 {
		return "0"
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}
