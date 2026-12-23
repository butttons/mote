package cli

import (
	"debug/macho"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

type swiftLiteralReplacement struct {
	Old string `json:"old"`
	New string `json:"new"`
}

type swiftTokenKind uint8

const (
	swiftTokCode swiftTokenKind = iota
	swiftTokPlainString
	swiftTokComplexString
)

type swiftLexToken struct {
	kind   swiftTokenKind
	raw    string
	strVal string
}

// diffSwiftStringLiteralsOnly compares compiledSrc (the exact Swift source last
// compiled into the running binary or latest patch_k.dylib) against editedSrc.
// It returns ok=true ONLY when every non-comment code token is 100% identical
// and the sole differences are unambiguous, non-empty, non-interpolated plain
// string literals outside compiler directives.
func diffSwiftStringLiteralsOnly(compiledSrc, editedSrc string) (replacements []swiftLiteralReplacement, ok bool) {
	toksA, okA := lexSwiftForLiteralDiff(compiledSrc)
	if !okA {
		return nil, false
	}
	toksB, okB := lexSwiftForLiteralDiff(editedSrc)
	if !okB || len(toksA) != len(toksB) {
		return nil, false
	}

	// Ensure every occurrence of a given old literal maps consistently to the
	// same target value within the file; if one of two identical literals
	// changed while the other stayed unchanged, fall back to Wave 1 swift-frontend.
	targetByOld := make(map[string]string)
	var orderedOld []string

	for i := 0; i < len(toksA); i++ {
		a, b := toksA[i], toksB[i]
		if a.kind != b.kind {
			return nil, false
		}
		if a.kind != swiftTokPlainString {
			if a.raw != b.raw {
				return nil, false
			}
			continue
		}

		// Plain string literal token.
		if a.strVal != b.strVal {
			// Empty string "" in Swift often compiles to String.init() instead of
			// _builtinStringLiteral, so route "" -> "non-empty" to Wave 1.
			if a.strVal == "" {
				return nil, false
			}
			// Guard against compiler directives/attributes like @available, @objc, #selector, #Preview.
			if isDirectiveContextToken(toksA, i) {
				return nil, false
			}
		}

		if prevTarget, seen := targetByOld[a.strVal]; seen {
			if prevTarget != b.strVal {
				return nil, false
			}
		} else {
			targetByOld[a.strVal] = b.strVal
			orderedOld = append(orderedOld, a.strVal)
		}
	}

	for _, oldVal := range orderedOld {
		newVal := targetByOld[oldVal]
		if oldVal != newVal {
			replacements = append(replacements, swiftLiteralReplacement{
				Old: oldVal,
				New: newVal,
			})
		}
	}
	return replacements, true
}

func isDirectiveContextToken(toks []swiftLexToken, idx int) bool {
	limit := idx - 32
	if limit < 0 {
		limit = 0
	}
	parenDepth := 0
	for j := idx - 1; j >= limit; j-- {
		r := toks[j].raw
		switch r {
		case ")":
			parenDepth++
		case "(":
			if parenDepth > 0 {
				parenDepth--
			}
		case "@available", "@objc", "@_silgen_name", "@_cdecl", "#selector", "#keyPath", "#warning", "#error", "#Preview":
			return true
		case "{", "}", ";":
			if parenDepth == 0 {
				return false
			}
		}
	}
	return false
}

func lexSwiftForLiteralDiff(src string) ([]swiftLexToken, bool) {
	var tokens []swiftLexToken
	n := len(src)
	i := 0

	for i < n {
		ch := src[i]
		// Whitespace
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			i++
			continue
		}
		// Line comment
		if ch == '/' && i+1 < n && src[i+1] == '/' {
			i += 2
			for i < n && src[i] != '\n' && src[i] != '\r' {
				i++
			}
			continue
		}
		// Nested block comment /* ... */
		if ch == '/' && i+1 < n && src[i+1] == '*' {
			depth := 1
			i += 2
			for i < n && depth > 0 {
				if src[i] == '/' && i+1 < n && src[i+1] == '*' {
					depth++
					i += 2
				} else if src[i] == '*' && i+1 < n && src[i+1] == '/' {
					depth--
					i += 2
				} else {
					i++
				}
			}
			if depth != 0 {
				return nil, false
			}
			continue
		}

		// Extended/raw string delimiter #"..."# or ###"""..."""###
		if ch == '#' {
			hashes := 0
			j := i
			for j < n && src[j] == '#' {
				hashes++
				j++
			}
			if j < n && src[j] == '"' {
				end, ok := consumeRawOrMultilineString(src, j, hashes)
				if !ok {
					return nil, false
				}
				tokens = append(tokens, swiftLexToken{kind: swiftTokComplexString, raw: src[i:end]})
				i = end
				continue
			}
			// Directive/macro token like #Preview, #selector
			j = i + 1
			for j < n && isSwiftIdentChar(src[j]) {
				j++
			}
			tokens = append(tokens, swiftLexToken{kind: swiftTokCode, raw: src[i:j]})
			i = j
			continue
		}

		// Attribute token like @State, @objc
		if ch == '@' {
			j := i + 1
			for j < n && isSwiftIdentChar(src[j]) {
				j++
			}
			tokens = append(tokens, swiftLexToken{kind: swiftTokCode, raw: src[i:j]})
			i = j
			continue
		}

		// String literal ("..." or """...""")
		if ch == '"' {
			if i+2 < n && src[i+1] == '"' && src[i+2] == '"' {
				end, ok := consumeRawOrMultilineString(src, i, 0)
				if !ok {
					return nil, false
				}
				tokens = append(tokens, swiftLexToken{kind: swiftTokComplexString, raw: src[i:end]})
				i = end
				continue
			}
			end, decoded, interpolated, ok := parseSingleLineSwiftString(src, i)
			if !ok {
				return nil, false
			}
			if interpolated {
				tokens = append(tokens, swiftLexToken{kind: swiftTokComplexString, raw: src[i:end]})
			} else {
				tokens = append(tokens, swiftLexToken{kind: swiftTokPlainString, raw: src[i:end], strVal: decoded})
			}
			i = end
			continue
		}

		// Backticked identifier `default`
		if ch == '`' {
			j := i + 1
			for j < n && src[j] != '`' && src[j] != '\n' {
				j++
			}
			if j >= n || src[j] != '`' {
				return nil, false
			}
			tokens = append(tokens, swiftLexToken{kind: swiftTokCode, raw: src[i : j+1]})
			i = j + 1
			continue
		}

		// Identifier / keyword / number literal
		if isSwiftIdentStart(ch) || (ch >= '0' && ch <= '9') {
			j := i + 1
			for j < n && (isSwiftIdentChar(src[j]) || src[j] == '.') {
				// Don't swallow trailing member access dot on identifiers (only decimals like 16.5).
				if src[j] == '.' && !(ch >= '0' && ch <= '9' && j+1 < n && src[j+1] >= '0' && src[j+1] <= '9') {
					break
				}
				j++
			}
			tokens = append(tokens, swiftLexToken{kind: swiftTokCode, raw: src[i:j]})
			i = j
			continue
		}

		// Single punctuation/operator byte (sufficient for exact non-literal token equality).
		r, width := utf8.DecodeRuneInString(src[i:])
		if r == utf8.RuneError && width == 1 {
			return nil, false
		}
		tokens = append(tokens, swiftLexToken{kind: swiftTokCode, raw: src[i : i+width]})
		i += width
	}

	return tokens, true
}

func parseSingleLineSwiftString(src string, start int) (end int, decoded string, interpolated bool, ok bool) {
	n := len(src)
	i := start + 1
	var sb strings.Builder
	for i < n {
		ch := src[i]
		if ch == '\n' || ch == '\r' {
			return 0, "", false, false
		}
		if ch == '"' {
			return i + 1, sb.String(), interpolated, true
		}
		if ch == '\\' {
			if i+1 >= n {
				return 0, "", false, false
			}
			next := src[i+1]
			if next == '(' {
				interpolated = true
				depth := 1
				k := i + 2
				for k < n && depth > 0 {
					switch src[k] {
					case '(':
						depth++
						k++
					case ')':
						depth--
						k++
					case '"':
						strEnd, _, _, sOK := parseSingleLineSwiftString(src, k)
						if !sOK {
							return 0, "", false, false
						}
						k = strEnd
					default:
						k++
					}
				}
				if depth != 0 {
					return 0, "", false, false
				}
				i = k
				continue
			}
			switch next {
			case '\\':
				sb.WriteByte('\\')
				i += 2
			case '"':
				sb.WriteByte('"')
				i += 2
			case '\'':
				sb.WriteByte('\'')
				i += 2
			case 'n':
				sb.WriteByte('\n')
				i += 2
			case 'r':
				sb.WriteByte('\r')
				i += 2
			case 't':
				sb.WriteByte('\t')
				i += 2
			case '0':
				sb.WriteByte(0)
				i += 2
			case 'u':
				if i+3 < n && src[i+2] == '{' {
					closeIdx := strings.IndexByte(src[i+3:], '}')
					if closeIdx <= 0 || closeIdx > 8 {
						return 0, "", false, false
					}
					hexDigits := src[i+3 : i+3+closeIdx]
					val, pErr := strconv.ParseUint(hexDigits, 16, 32)
					if pErr != nil || !utf8.ValidRune(rune(val)) {
						return 0, "", false, false
					}
					sb.WriteRune(rune(val))
					i = i + 3 + closeIdx + 1
				} else {
					return 0, "", false, false
				}
			default:
				return 0, "", false, false
			}
			continue
		}
		sb.WriteByte(ch)
		i++
	}
	return 0, "", false, false
}

func consumeRawOrMultilineString(src string, quoteStart, hashes int) (int, bool) {
	n := len(src)
	multiline := quoteStart+2 < n && src[quoteStart+1] == '"' && src[quoteStart+2] == '"'
	closing := `"` + strings.Repeat("#", hashes)
	i := quoteStart + 1
	if multiline {
		closing = `"""` + strings.Repeat("#", hashes)
		i = quoteStart + 3
	}
	escapePrefix := `\` + strings.Repeat("#", hashes)
	for i < n {
		if strings.HasPrefix(src[i:], escapePrefix) {
			i += len(escapePrefix) + 1
			continue
		}
		if strings.HasPrefix(src[i:], closing) {
			return i + len(closing), true
		}
		i++
	}
	return 0, false
}

func isSwiftIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' || b == '$' || b >= 0x80
}

func isSwiftIdentChar(b byte) bool {
	return isSwiftIdentStart(b) || (b >= '0' && b <= '9')
}

// readMachOTextSymbols returns all defined __TEXT,__text function symbol names
// (including internal, private, and outlined SwiftUI closure symbols) from a
// compiled .o object file so Wave 2 STRPATCH scopes literal overrides strictly
// to functions belonging to that Swift file.
func readMachOTextSymbols(objectPath string) ([]string, error) {
	mf, err := openMachOFile(objectPath)
	if err != nil {
		return nil, err
	}
	defer mf.Close()
	if mf.Symtab == nil {
		return nil, nil
	}
	const (
		nStab = 0xe0
		nType = 0x0e
		nSect = 0x0e
	)
	seen := make(map[string]bool)
	var out []string
	for _, s := range mf.Symtab.Syms {
		if s.Type&nStab != 0 || (s.Type&nType) != nSect || s.Name == "" {
			continue
		}
		if strings.HasPrefix(s.Name, "ltmp") || strings.HasPrefix(s.Name, "L") {
			continue
		}
		if s.Sect > 0 && int(s.Sect) <= len(mf.Sections) {
			sec := mf.Sections[s.Sect-1]
			if sec.Seg == "__TEXT" && sec.Name == "__text" && !seen[s.Name] {
				seen[s.Name] = true
				out = append(out, s.Name)
			}
		}
	}
	_ = macho.CpuArm64
	sort.Strings(out)
	return out, nil
}

// loadSwiftOutputObjectMap maps normalized .swift source paths to their
// compiled .o object paths inside Xcode's Objects-normal/arm64 directory.
func loadSwiftOutputObjectMap(swiftFileList, moduleName string, swiftFiles []string) map[string]string {
	out := make(map[string]string, len(swiftFiles))
	if swiftFileList == "" {
		return out
	}
	objDir := filepath.Dir(swiftFileList)
	if moduleName != "" {
		mapPath := filepath.Join(objDir, moduleName+"-OutputFileMap.json")
		if data, err := os.ReadFile(mapPath); err == nil {
			var raw map[string]struct {
				Object string `json:"object"`
			}
			if json.Unmarshal(data, &raw) == nil {
				for srcPath, entry := range raw {
					if srcPath != "" && entry.Object != "" {
						out[filepath.Clean(srcPath)] = entry.Object
					}
				}
			}
		}
	}
	for _, f := range swiftFiles {
		clean := filepath.Clean(f)
		if _, exists := out[clean]; exists {
			continue
		}
		stem := strings.TrimSuffix(filepath.Base(clean), filepath.Ext(clean))
		cand := filepath.Join(objDir, stem+".o")
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			out[clean] = cand
		}
	}
	return out
}
