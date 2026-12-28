package mcp

import "testing"

func mcpMapGetenv(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestMCPViewURL(t *testing.T) {
	cases := []struct {
		name     string
		getenv   func(string) string
		hostURL  string
		session  string
		explicit string
		want     string
	}{
		{
			name:    "remote host defaults to hosted viewer",
			getenv:  mcpMapGetenv(map[string]string{}),
			hostURL: "https://sim.example.com",
			session: "sess_123",
			want:    "https://mote.now/app/sim.example.com/sessions/sess_123",
		},
		{
			name:    "nil getenv still defaults remote host to hosted viewer",
			getenv:  nil,
			hostURL: "https://sim.example.com",
			session: "sess_123",
			want:    "https://mote.now/app/sim.example.com/sessions/sess_123",
		},
		{
			name:    "MOTE_VIEW_URL overrides remote default",
			getenv:  mcpMapGetenv(map[string]string{"MOTE_VIEW_URL": "https://viewer.example.com/app"}),
			hostURL: "https://sim.example.com",
			session: "sess_123",
			want:    "https://viewer.example.com/app/sim.example.com/sessions/sess_123",
		},
		{
			name:     "explicit view URL wins",
			getenv:   mcpMapGetenv(map[string]string{"MOTE_VIEW_URL": "https://viewer.example.com/app"}),
			hostURL:  "https://sim.example.com",
			session:  "sess_123",
			explicit: "https://custom.example.com/app/sim.example.com/sessions/sess_123",
			want:     "https://custom.example.com/app/sim.example.com/sessions/sess_123",
		},
		{
			name:    "loopback host keeps local viewer",
			getenv:  mcpMapGetenv(map[string]string{}),
			hostURL: "http://127.0.0.1:6080",
			session: "sess_123",
			want:    "http://127.0.0.1:6080/app/127.0.0.1:6080/sessions/sess_123",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := mcpSessionViewURL(tc.getenv, tc.hostURL, tc.session, tc.explicit); got != tc.want {
				t.Fatalf("mcpSessionViewURL() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMCPExplicitViewURL(t *testing.T) {
	cases := []struct {
		name    string
		session map[string]any
		want    string
	}{
		{name: "nil session", session: nil, want: ""},
		{name: "viewerUrl preferred", session: map[string]any{"viewerUrl": "https://viewer.example.com/a", "viewUrl": "https://viewer.example.com/b"}, want: "https://viewer.example.com/a"},
		{name: "viewUrl fallback", session: map[string]any{"viewUrl": "https://viewer.example.com/b"}, want: "https://viewer.example.com/b"},
		{name: "whitespace ignored", session: map[string]any{"viewerUrl": "  ", "viewUrl": "https://viewer.example.com/b"}, want: "https://viewer.example.com/b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := mcpExplicitViewURL(tc.session); got != tc.want {
				t.Fatalf("mcpExplicitViewURL() = %q, want %q", got, tc.want)
			}
		})
	}
}
