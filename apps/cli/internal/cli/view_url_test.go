package cli

import (
	"github.com/butttons/mote/apps/cli/internal/client"
	"testing"
)

func mapGetenv(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestDeriveViewURL(t *testing.T) {
	cases := []struct {
		name    string
		session client.Session
		hostURL string
		env     map[string]string
		want    string
	}{
		{
			name:    "remote host defaults to hosted viewer",
			session: client.Session{ID: "sess_123"},
			hostURL: "https://sim.example.com",
			env:     map[string]string{},
			want:    "https://mote.now/app/sim.example.com/sessions/sess_123",
		},
		{
			name:    "remote host on custom port keeps host port as domain",
			session: client.Session{ID: "sess_123"},
			hostURL: "https://sim.example.com:8443",
			env:     map[string]string{},
			want:    "https://mote.now/app/sim.example.com:8443/sessions/sess_123",
		},
		{
			name:    "MOTE_VIEW_URL overrides remote default",
			session: client.Session{ID: "sess_123"},
			hostURL: "https://sim.example.com",
			env:     map[string]string{"MOTE_VIEW_URL": "https://viewer.example.com/app"},
			want:    "https://viewer.example.com/app/sim.example.com/sessions/sess_123",
		},
		{
			name:    "MOTE_VIEW_URL trailing slash is trimmed",
			session: client.Session{ID: "sess_123"},
			hostURL: "https://sim.example.com",
			env:     map[string]string{"MOTE_VIEW_URL": "https://viewer.example.com/app/"},
			want:    "https://viewer.example.com/app/sim.example.com/sessions/sess_123",
		},
		{
			name:    "explicit viewerUrl wins over MOTE_VIEW_URL",
			session: client.Session{ID: "sess_123", ViewerURL: "https://custom.example.com/app/sim.example.com/sessions/sess_123"},
			hostURL: "https://sim.example.com",
			env:     map[string]string{"MOTE_VIEW_URL": "https://viewer.example.com/app"},
			want:    "https://custom.example.com/app/sim.example.com/sessions/sess_123",
		},
		{
			name:    "explicit viewUrl wins when viewerUrl is absent",
			session: client.Session{ID: "sess_123", ViewURL: "https://custom.example.com/app/sim.example.com/sessions/sess_123"},
			hostURL: "https://sim.example.com",
			env:     map[string]string{},
			want:    "https://custom.example.com/app/sim.example.com/sessions/sess_123",
		},
		{
			name:    "loopback host keeps local viewer",
			session: client.Session{ID: "sess_123"},
			hostURL: "http://127.0.0.1:6080",
			env:     map[string]string{},
			want:    "http://127.0.0.1:6080/app/127.0.0.1:6080/sessions/sess_123",
		},
		{
			name:    "localhost host keeps local viewer",
			session: client.Session{ID: "sess_123"},
			hostURL: "http://localhost:6080",
			env:     map[string]string{},
			want:    "http://localhost:6080/app/localhost:6080/sessions/sess_123",
		},
		{
			name:    "private LAN host keeps local viewer",
			session: client.Session{ID: "sess_123"},
			hostURL: "http://192.168.1.25:6080",
			env:     map[string]string{},
			want:    "http://192.168.1.25:6080/app/192.168.1.25:6080/sessions/sess_123",
		},
		{
			name:    "loopback host still honors MOTE_VIEW_URL",
			session: client.Session{ID: "sess_123"},
			hostURL: "http://127.0.0.1:6080",
			env:     map[string]string{"MOTE_VIEW_URL": "https://viewer.example.com/app"},
			want:    "https://viewer.example.com/app/127.0.0.1:6080/sessions/sess_123",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := deriveViewURL(tc.session, tc.hostURL, mapGetenv(tc.env)); got != tc.want {
				t.Fatalf("deriveViewURL() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHostServesOwnViewer(t *testing.T) {
	cases := []struct {
		hostURL string
		want    bool
	}{
		{"http://127.0.0.1:6080", true},
		{"http://127.0.0.2:6080", true},
		{"http://localhost:6080", true},
		{"http://foo.localhost:6080", true},
		{"http://[::1]:6080", true},
		{"http://192.168.1.25:6080", true},
		{"http://10.0.0.8:6080", true},
		{"http://172.16.0.9:6080", true},
		{"http://sim-host.local:6080", true},
		{"https://sim.example.com", false},
		{"https://sim.example.com", false},
		{"http://0.0.0.0:6080", false},
	}
	for _, tc := range cases {
		if got := client.HostServesOwnViewer(tc.hostURL); got != tc.want {
			t.Errorf("hostServesOwnViewer(%q) = %v, want %v", tc.hostURL, got, tc.want)
		}
	}
}
