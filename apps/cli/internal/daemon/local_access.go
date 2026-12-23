package daemon

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// requestHostname is the request's Host header without port or IPv6 brackets, lowercased.
func requestHostname(r *http.Request) string {
	host := strings.TrimSpace(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(strings.Trim(host, "[]"))
}

// isLoopbackHostname reports whether a Host names this machine (localhost, 127.x.x.x, ::1).
func isLoopbackHostname(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// isPrivateHostname reports whether a Host is a LAN address (RFC 1918 / ULA / link-local IP, or a *.local name).
func isPrivateHostname(host string) bool {
	if strings.HasSuffix(host, ".local") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsPrivate() || ip.IsLinkLocalUnicast())
}

// servesViewer reports whether the embedded/static viewer is served for this request's Host.
// Public hostnames (tunnels) get the API only; the hosted viewer connects to them with a token.
func servesViewer(r *http.Request) bool {
	host := requestHostname(r)
	return isLoopbackHostname(host) || isPrivateHostname(host)
}

// remoteIsLoopback reports whether the TCP peer is this machine.
func remoteIsLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// isLocalTokenless decides whether /api may skip the bearer token: only a browser or tool on this
// machine addressing the daemon as localhost, from the daemon's own viewer or a trusted viewer origin (https://mote.now). Tunnels connect from loopback too but carry their public
// Host and forwarding headers, and cross-site pages carry a foreign Origin, so neither qualifies.
func isLocalTokenless(r *http.Request, trustedOrigins []string) bool {
	if !isLoopbackHostname(requestHostname(r)) || !remoteIsLoopback(r) {
		return false
	}
	for _, header := range []string{"X-Forwarded-For", "X-Forwarded-Host", "Forwarded", "CF-Connecting-IP", "CF-Ray", "X-Real-IP"} {
		if r.Header.Get(header) != "" {
			return false
		}
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	for _, trusted := range trustedOrigins {
		if strings.EqualFold(strings.TrimRight(trusted, "/"), origin) {
			return true
		}
	}
	parsed, err := url.Parse(origin)
	return err == nil && strings.EqualFold(parsed.Host, r.Host)
}

// parseTrustedOrigins reads MOTE_TRUSTED_ORIGINS (comma-separated). Unset means the hosted viewer; "none" means no extras.
func parseTrustedOrigins(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return []string{"https://mote.now"}
	}
	if strings.EqualFold(raw, "none") {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}
