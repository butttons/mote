package cli

import (
	"github.com/butttons/mote/apps/cli/internal/client"
	"math"
	"strings"
	"testing"
)

func FuzzParseArgs(f *testing.F) {
	seeds := []string{
		"",
		"--",
		"-h",
		"-q",
		"-o",
		"-o=/tmp/out.png",
		"-o /tmp/out.png",
		"--json",
		"--json=true",
		"--json=false",
		"--settle 500",
		"--settle notanumber",
		"--long-press 10,20,500",
		"--long-press 10 20 500",
		"--long-press --json",
		"update --version 1.2.3",
		"update --version",
		"lease --idle 30m --platform ios --name café",
		"lease --idle=off --idle-timeout-sec=-1",
		"lease --idle-timeout-minutes=99999999999999",
		"tap --host 'http://localhost:6080' \"@e1\"",
		"find --exact --exists label=\"Sign In\" --text-contains=hello",
		"--=value",
		"--key=",
		"--a=b=c=d",
		"---triple",
		"-\x00 --\xff \u2603",
		strings.Repeat("--flag ", 32),
		"tap --x -1 --y 1e309",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, input string) {
		argv := strings.Fields(input)
		parsed := parseArgs(argv)
		_ = parsed.boolFlag("json")
		_ = parsed.boolFlag("help")
		_ = parsed.truthyFlag("record")
		_, _ = parsed.stringFlag("out")
		_, _ = parsed.stringFlagAny("idle-timeout-sec", "idleTimeoutSec")
		_ = withPositionals(parsed, parsed.Positionals)
		_, _ = parseLeaseTimeout(parsed)

		for _, tok := range argv {
			_ = looksLikeSelector(tok)
		}
		// Also test raw single-token form (preserves embedded whitespace/newlines).
		single := parseArgs([]string{input})
		_ = single.truthyFlag("settle")
		_ = looksLikeSelector(input)
	})
}

func FuzzParseFiniteNumber(f *testing.F) {
	seeds := []string{
		"",
		"   ",
		"0",
		"-0",
		"42",
		"-123.456",
		"1e10",
		"1e309",
		"-1e309",
		"1e-324",
		"NaN",
		"Inf",
		"-Inf",
		"+Inf",
		"infinity",
		"@e1",
		"0x10",
		"1_000",
		"  3.14159  ",
		"999999999999999999999999999999999999",
		"\u0660",
		"12px",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		n, ok := parseFiniteNumber(raw)
		if ok {
			if math.IsNaN(n) || math.IsInf(n, 0) {
				t.Fatalf("parseFiniteNumber(%q) returned non-finite value %v with ok=true", raw, n)
			}
			_ = formatNumber(n)
		}
		_ = isNumericToken(raw)
	})
}

func FuzzParseBatchEnvelope(f *testing.F) {
	seeds := []string{
		"",
		"   ",
		"null",
		"[]",
		"{}",
		"123",
		`"string"`,
		`{"actions":[]}`,
		`{"actions":"bad"}`,
		`{"actions":[{"type":"tap","ref":"@e1"}],"stopOnError":true}`,
		`[{"command":"tap","selector":"label=\"OK\"","settle":true}]`,
		`[{"command":"tap","x":0.5,"y":0.5},{"command":"tap","x":100,"y":200}]`,
		`[{"command":"tap","x":0.5}]`,
		`[{"command":"fill","ref":"@e2","text":"héllo\nworld \"quoted\""}]`,
		`[{"command":"type","value":"日本語"}]`,
		`[{"command":"scroll","direction":"DOWN","amount":-5}]`,
		`[{"command":"swipe","x1":0.1,"y1":0.2,"x2":0.8,"y2":0.9,"durationMs":1e9}]`,
		`[{"command":"longpress","selector":"@e3","durationMs":-100}]`,
		`[{"command":"open","app":"com.example.app","autoDismissAlerts":true}]`,
		`[{"command":"wait","text":"Ready","ms":5000},{"command":"find","selector":"role=button"}]`,
		`[{"command":"snapshot"},{"command":"diff"},{"command":"back"},{"command":"home"}]`,
		`[{"_tag":"screenshot"},{"type":"unknown"},{"type":""},{},null,123]`,
		`[{"type":"wait","timeoutMs":1e18},{"type":"tap","durationMs":1e308}]`,
		`[{"command":"   "}]`,
		`[{"command":"unknown","foo":"bar"}]`,
		`{bad json`,
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		actions, _, err := parseBatchEnvelope(data)
		if err != nil {
			return
		}
		for _, raw := range actions {
			step, stepErr := batchStepFromAction(raw)
			if stepErr == nil {
				_ = batchTimeout(step.suffix, step.payload)
			}
			if obj, ok := raw.(map[string]any); ok {
				_, suffix, payload, _, normErr := normalizeBatchAction(obj)
				if normErr == nil {
					_ = batchTimeout(suffix, payload)
				}
			}
		}
	})
}

func FuzzParseClipTimestamp(f *testing.F) {
	seeds := []string{
		"",
		"   ",
		"0",
		"45",
		"12.5",
		"-1",
		"-0.001",
		"1:30",
		"01:02:03",
		"01:02:03.456",
		"1:60",
		"0:60:00",
		"1:2:3:4",
		"-1:30",
		":30",
		"1:",
		"1m30s",
		"90s",
		"500ms",
		"-5s",
		"9999999999h",
		"NaN",
		"Inf",
		"1:NaN",
		"0:Inf",
		"1:2:3\x00",
		"１:３０",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		secs, err := parseClipTimestamp(raw)
		if err != nil {
			return
		}
		if math.IsNaN(secs) || math.IsInf(secs, 0) || secs < 0 {
			t.Fatalf("parseClipTimestamp(%q) returned invalid seconds %v with err=nil", raw, secs)
		}
	})
}

func FuzzNormalizeHostURL(f *testing.F) {
	seeds := []string{
		"",
		"   ",
		"/",
		"localhost",
		"localhost:6080/",
		"127.0.0.1:6080",
		"0.0.0.0:6080",
		"[::1]:6080",
		"10.0.0.1:6080",
		"192.168.1.5:6080",
		"sim.example.com",
		"https://sim.example.com///",
		"http://sim.example.com:8080/path",
		"ftp://sim.example.com",
		"javascript:alert(1)",
		"http://",
		"https://user:pass@sim.example.com:443",
		"http://[::1",
		"not a url with spaces",
		"https://bücher.example/über",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		normalized := client.NormalizeHostURL(raw)
		valid := client.IsValidHostURL(normalized)
		if valid && normalized == "" {
			t.Fatalf("isValidHostURL returned true for empty URL (raw=%q)", raw)
		}
	})
}

func FuzzParseInspectPayloads(f *testing.F) {
	seeds := []string{
		"",
		"null",
		"[]",
		"{}",
		`[{"label":"tap @e1","actor":"agent","t":1.5,"status":"ok"}]`,
		`{"markers":[{"label":"fail","ok":false,"error":"boom"}]}`,
		`[{"name":"AppCrash","timestamp":"2026-01-01T00:00:00Z"}]`,
		`{"crashes":[{"process":"App","signal":"SIGSEGV"}]}`,
		`{"logs":["line 1","line 2"]}`,
		"plain\nlog\nlines\n\r\n",
		`{malformed`,
		`{"nested":{"deep":[1,2,3]}}`,
		"../../etc/passwd",
		"rec_123-abc",
		"rec/123",
		"rec\x00123",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		b := []byte(raw)
		_ = parseInspectMarkers(b)
		_ = parseInspectCrashes(b)
		_ = parseInspectLogs(b)
		_ = isSafeInspectRecordingID(raw)
		_ = formatFindSelectorClause("label", raw)
	})
}
