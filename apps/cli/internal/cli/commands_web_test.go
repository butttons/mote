package cli

import "testing"

func TestParseWebEvalArgs(t *testing.T) {
	if _, _, err := parseWebEvalArgs(nil); err == nil {
		t.Fatal("expected error for empty args")
	}
	if _, _, err := parseWebEvalArgs([]string{"   "}); err == nil {
		t.Fatal("expected error for blank expression")
	}

	sid, expr, err := parseWebEvalArgs([]string{"document.title"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sid != "" || expr != "document.title" {
		t.Fatalf("got sid=%q expr=%q", sid, expr)
	}

	sid, expr, err = parseWebEvalArgs([]string{"sess_123", "document.title"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sid != "sess_123" || expr != "document.title" {
		t.Fatalf("got sid=%q expr=%q", sid, expr)
	}
}

func TestParseWebLogArgs(t *testing.T) {
	sid, limit, err := parseWebLogArgs(ParsedArgs{Flags: map[string]any{}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sid != "" || limit != 100 {
		t.Fatalf("got sid=%q limit=%d", sid, limit)
	}

	sid, limit, err = parseWebLogArgs(ParsedArgs{
		Positionals: []string{"sess_abc"},
		Flags:       map[string]any{"limit": "25"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sid != "sess_abc" || limit != 25 {
		t.Fatalf("got sid=%q limit=%d", sid, limit)
	}

	if _, _, err := parseWebLogArgs(ParsedArgs{Flags: map[string]any{"limit": "0"}}); err == nil {
		t.Fatal("expected error for zero limit")
	}
	if _, _, err := parseWebLogArgs(ParsedArgs{Positionals: []string{"a", "b"}, Flags: map[string]any{}}); err == nil {
		t.Fatal("expected error for too many positionals")
	}
}
