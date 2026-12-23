package forward

import (
	"fmt"
	"strconv"
	"strings"
)

// PortMapping describes a reverse tunnel mapping from a developer-local TCP
// port (127.0.0.1:LocalPort) to a daemon-side loopback port (127.0.0.1:RemotePort).
// RemotePort 0 requests an ephemeral port chosen by the daemon.
type PortMapping struct {
	LocalPort  int `json:"localPort"`
	RemotePort int `json:"remotePort"`
}

func (p PortMapping) String() string {
	if p.LocalPort == p.RemotePort {
		return strconv.Itoa(p.LocalPort)
	}
	return fmt.Sprintf("%d:%d", p.LocalPort, p.RemotePort)
}

func parsePortNumber(raw string, allowZero bool) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("port cannot be empty")
	}
	port, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("invalid port %q: must be an integer", raw)
	}
	min := 1
	if allowZero {
		min = 0
	}
	if port < min || port > 65535 {
		if allowZero {
			return 0, fmt.Errorf("invalid port %d: must be between 0 and 65535", port)
		}
		return 0, fmt.Errorf("invalid port %d: must be between 1 and 65535", port)
	}
	return port, nil
}

// ParsePortSpec parses "<port>" or "<localPort>:<remotePort>".
// LocalPort must always be in 1..65535.
// RemotePort must be in 1..65535, or 0 when requested explicitly ("<local>:0").
// When autoPort is true, the daemon may also choose an ephemeral remote port
// if the requested RemotePort is already in use.
func ParsePortSpec(raw string, autoPort bool) (PortMapping, error) {
	_ = autoPort
	s := strings.TrimSpace(raw)
	if s == "" {
		return PortMapping{}, fmt.Errorf("port spec cannot be empty")
	}
	parts := strings.Split(s, ":")
	switch len(parts) {
	case 1:
		port, err := parsePortNumber(parts[0], false)
		if err != nil {
			return PortMapping{}, fmt.Errorf("invalid port spec %q: %w", raw, err)
		}
		return PortMapping{LocalPort: port, RemotePort: port}, nil
	case 2:
		localPort, err := parsePortNumber(parts[0], false)
		if err != nil {
			return PortMapping{}, fmt.Errorf("invalid local port in %q: %w", raw, err)
		}
		remotePort, err := parsePortNumber(parts[1], true)
		if err != nil {
			return PortMapping{}, fmt.Errorf("invalid remote port in %q: %w", raw, err)
		}
		return PortMapping{LocalPort: localPort, RemotePort: remotePort}, nil
	default:
		return PortMapping{}, fmt.Errorf("invalid port spec %q: expected <port> or <localPort>:<remotePort>", raw)
	}
}

// ParsePortSpecs parses and validates a slice of port specs, rejecting empty
// lists and duplicate non-zero remote ports.
func ParsePortSpecs(rawSpecs []string, autoPort bool) ([]PortMapping, error) {
	if len(rawSpecs) == 0 {
		return nil, fmt.Errorf("at least one port mapping is required")
	}
	out := make([]PortMapping, 0, len(rawSpecs))
	seenRemote := make(map[int]bool, len(rawSpecs))
	for _, raw := range rawSpecs {
		m, err := ParsePortSpec(raw, autoPort)
		if err != nil {
			return nil, err
		}
		if m.RemotePort != 0 {
			if seenRemote[m.RemotePort] {
				return nil, fmt.Errorf("duplicate remote port %d", m.RemotePort)
			}
			seenRemote[m.RemotePort] = true
		}
		out = append(out, m)
	}
	return out, nil
}

// ValidatePortMappings validates parsed PortMapping structs received over the wire.
func ValidatePortMappings(mappings []PortMapping, maxPorts int) error {
	if len(mappings) == 0 {
		return fmt.Errorf("at least one port mapping is required")
	}
	if maxPorts > 0 && len(mappings) > maxPorts {
		return fmt.Errorf("too many ports requested (%d > max %d)", len(mappings), maxPorts)
	}
	seenRemote := make(map[int]bool, len(mappings))
	for _, m := range mappings {
		if m.LocalPort < 1 || m.LocalPort > 65535 {
			return fmt.Errorf("invalid local port %d: must be between 1 and 65535", m.LocalPort)
		}
		if m.RemotePort < 0 || m.RemotePort > 65535 {
			return fmt.Errorf("invalid remote port %d: must be between 0 and 65535", m.RemotePort)
		}
		if m.RemotePort != 0 {
			if seenRemote[m.RemotePort] {
				return fmt.Errorf("duplicate remote port %d", m.RemotePort)
			}
			seenRemote[m.RemotePort] = true
		}
	}
	return nil
}
