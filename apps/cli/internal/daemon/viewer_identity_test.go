package daemon

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWithViewerIdentityReadsAndClipsQuery(t *testing.T) {
	long := strings.Repeat("é", 50)
	r := httptest.NewRequest("GET", "/api/ws?kind=input&clientId=abc123&clientLabel="+long, nil)
	got := withViewerIdentity(VideoSessionTarget{SessionID: "s"}, r)
	if got.ClientID != "abc123" {
		t.Fatalf("ClientID = %q", got.ClientID)
	}
	if n := len([]rune(got.ClientLabel)); n != 40 {
		t.Fatalf("ClientLabel runes = %d, want 40", n)
	}
	if got.SessionID != "s" {
		t.Fatal("target fields were not preserved")
	}
}
