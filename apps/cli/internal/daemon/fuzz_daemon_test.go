package daemon

import (
	"encoding/json"
	"net/url"
	"testing"
)

func fuzzSampleElements() []AxElement {
	return []AxElement{
		{
			Ref:        "@e1",
			Role:       "AXButton",
			Subrole:    "AXCloseButton",
			Label:      "Sign In",
			Value:      "",
			Identifier: "sign_in_btn",
			Hint:       "Double tap to sign in",
			Enabled:    true,
			Frame:      AxElementFrame{X: 16, Y: 100, W: 358, H: 48},
		},
		{
			Ref:        "@e2",
			Role:       "EditText",
			Label:      "Email address",
			Value:      "user@example.com",
			Identifier: "email_input",
			Enabled:    true,
			Frame:      AxElementFrame{X: 16, Y: 200, W: 358, H: 44},
		},
		{
			Ref:        "@e3",
			Role:       "AXStaticText",
			Label:      "日本語テスト \"quoted\" 'single'",
			Value:      "Disabled item",
			Identifier: "jp_label",
			Enabled:    false,
			Frame:      AxElementFrame{X: 0, Y: 950, W: 200, H: 30},
		},
		{
			Ref:        "@e4",
			Role:       "ImageView",
			Label:      "",
			Value:      "",
			Identifier: "",
			Enabled:    true,
			Frame:      AxElementFrame{X: -10, Y: -10, W: 0, H: 0},
		},
	}
}

func FuzzParseSelector(f *testing.F) {
	seeds := []string{
		"",
		"   ",
		"@e1",
		"@e999",
		"@",
		"ref=@e1",
		"ref=e2",
		"label=Sign In",
		`label="Sign In"`,
		`label='Sign In'`,
		`label=="Sign In"`,
		`label="unterminated`,
		`label="escaped \"quote\" \\slash"`,
		"id=sign_in_btn role=button enabled=true",
		"role=AXButton",
		"role==EditText",
		"role=",
		"text=user@example.com",
		"value=Disabled enabled=false",
		"enabled=maybe",
		"日本語",
		`"'""''\"\\`,
		"label=a=b=c id=x==y",
		"unknown=value",
		"===",
		"label=\"\" role=\"\"",
		"\x00\xff\u200b",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	elements := fuzzSampleElements()
	f.Fuzz(func(t *testing.T, raw string) {
		parsed := ParseSelector(raw)
		_ = FindParsedElements(elements, parsed)
		_ = FindParsedElements(elements, parsed, MatchSelectorOptions{Exact: true})

		plain := ParsePlainTextSelector(raw)
		_ = FindParsedElements(elements, plain)

		for _, el := range elements {
			_ = MatchesSelector(el, raw)
			_ = MatchesSelector(el, raw, MatchSelectorOptions{Exact: true})
		}
	})
}

func FuzzParseAndroidUiAutomatorXML(f *testing.F) {
	seeds := []string{
		"",
		"garbage before <hierarchy rotation=\"0\"><node class=\"android.widget.Button\" text=\"OK\" content-desc=\"Confirm\" resource-id=\"com.app:id/ok\" bounds=\"[10,20][110,70]\" enabled=\"true\"/></hierarchy> after",
		`<hierarchy><node class="android.widget.EditText" text="hello &amp; &lt;world&gt; &quot;quoted&quot; &#39;apos&#39;" bounds="[0,0][100,50]"/></hierarchy>`,
		`<hierarchy><node bounds="[100,200][50,100]"/></hierarchy>`,
		`<hierarchy><node bounds="[-10,-20][999999999,999999999]"/></hierarchy>`,
		`<hierarchy><node bounds="[not,a,bound,x]"/></hierarchy>`,
		`<node class="" text='' content-desc="日本語" resource-id="id" bounds="[0,0][1,1]"/>`,
		`<hierarchy><node class="a.b.c" enabled="false" clickable="true" focused="true"/></hierarchy>`,
		`<hierarchy>`,
		`</hierarchy><hierarchy>`,
		`<node foo="bar" baz='qux' empty="" noval>`,
		`&#999999999999; &#xZZZZ; &unknown; &amp;amp;`,
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		_ = ParseAndroidUiAutomatorXML(raw)
		_ = parseXMLAttributes(raw)
		_ = parseAndroidBounds(raw)
	})
}

func FuzzParseAndroidDriverJSON(f *testing.F) {
	seeds := []string{
		"",
		"   ",
		"{}",
		"[]",
		"null",
		"123",
		`[{"className":"android.widget.Button","text":"OK","contentDesc":"Confirm","resourceId":"id/ok","bounds":{"left":0,"top":0,"right":100,"bottom":50},"enabled":true,"clickable":true}]`,
		`[{"className":"android.widget.EditText","text":"Email","showingHint":true}]`,
		`[{"className":"android.widget.EditText","text":"a@b.com","showingHint":false,"enabled":false}]`,
		`[{"className":"","text":"日本語","bounds":{"left":-5,"top":-5,"right":1e9,"bottom":1e9}}]`,
		`[null,{},123]`,
		`[{"bounds":"not-an-object"}]`,
		`[{"enabled":"not-a-bool"}]`,
		`[{"text":123}]`,
		`[broken`,
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		_, _ = ParseAndroidDriverJSON(raw)
	})
}

func FuzzNormalizeElements(f *testing.F) {
	seeds := []string{
		"",
		"[]",
		`[{}]`,
		`[{"ref":"@e1","role":"AXButton","label":"OK","frame":{"x":10,"y":20,"w":100,"h":44},"enabled":true}]`,
		`[{"role":"","title":"Title","accessibilityLabel":"AL","hint":"Hint","value":"Val","identifier":"id","traits":1}]`,
		`[{"role":"AXStaticText","traits":"button","value":"Hello","frame":{"x":1e308,"y":-1e308,"w":0,"h":-5}}]`,
		`[{"role":"AXWebArea","value":"Page text","accessibilityTraits":["header","link"]}]`,
		`[{"traits":18446744073709551615}]`,
		`[{"traits":-1}]`,
		`[null,123,"str",[],{"frame":"bad","enabled":"yes","role":42}]`,
		`[{"label":"日本語","help":"ヘルプ","description":"説明"}]`,
		`not json`,
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var raw []json.RawMessage
		if err := json.Unmarshal(data, &raw); err != nil {
			// Also pass the raw bytes directly as a single element entry.
			_ = normalizeElements([]json.RawMessage{json.RawMessage(data)})
			return
		}
		_ = normalizeElements(raw)
	})
}

func FuzzSnapshotQuery(f *testing.F) {
	seeds := []string{
		"",
		"role=button",
		"role=AX&textContains=sign&id=sign_in_btn",
		"maxNodes=1",
		"maxNodes=0",
		"maxNodes=-5",
		"maxNodes=9999999999999999999",
		"maxNodes=abc",
		"inViewport=true",
		"inViewport=1",
		"inViewport=yes",
		"inViewport=false",
		"all=true",
		"all=1&inViewport=0",
		"textContains=%E6%97%A5%E6%9C%AC%E8%AA%9E",
		"role=%zz&bad=query",
		"id=SIGN_IN_BTN&textContains=email",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	base := fuzzSampleElements()
	f.Fuzz(func(t *testing.T, rawQuery string) {
		values, err := url.ParseQuery(rawQuery)
		if err != nil {
			return
		}
		q := ParseSnapshotQuery(values)
		_ = q.Active()

		for _, platform := range []string{"ios", "android", ""} {
			copied := make([]AxElement, len(base))
			copy(copied, base)
			result := map[string]any{"elements": copied}
			ApplySnapshotQuery(result, platform, q, 390, 844)
			if q.MaxNodes > 0 {
				if out, ok := result["elements"].([]AxElement); ok && len(out) > q.MaxNodes {
					t.Fatalf("ApplySnapshotQuery returned %d elements > maxNodes %d (platform=%s, query=%q)", len(out), q.MaxNodes, platform, rawQuery)
				}
			}
		}
		// Also exercise zero viewport dimensions.
		result := map[string]any{"elements": append([]AxElement(nil), base...)}
		ApplySnapshotQuery(result, "android", q, 0, 0)
	})
}

func FuzzParsePruneDuration(f *testing.F) {
	seeds := []string{
		"",
		"   ",
		"0",
		"0d",
		"7d",
		"0.5d",
		"-7d",
		"24h",
		"1h30m",
		"500ms",
		"-10s",
		"1e309d",
		"nand",
		"infd",
		"-infd",
		"99999999999999999d",
		"abc",
		"d",
		"D",
		"7D",
		"10y",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		d, err := ParsePruneDuration(raw)
		if err != nil {
			return
		}
		if d < 0 {
			t.Fatalf("ParsePruneDuration(%q) returned negative duration %v with err=nil", raw, d)
		}
	})
}
