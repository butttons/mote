package daemon

import (
	"regexp"
	"strings"
)

const RedactedMask = "••••••"

var (
	sensitiveTargetRegex = regexp.MustCompile(`(?i)(?:^|[^a-z])(otp|one[\s-]?time|verification|passcode|password|pwd|pin|secret|secure|auth[\s-]?code|email|e-mail)(?:$|[^a-z])`)
	emailValueRegex      = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
	otpDigitsRegex       = regexp.MustCompile(`^\d{4,8}$`)
)

// shouldRedactTarget returns true when an element's metadata indicates a
// sensitive field (OTP, password, secure text entry, passcode, or email).
func shouldRedactTarget(role, label, identifier, value string) bool {
	roleLower := strings.ToLower(role)
	if strings.Contains(roleLower, "secure") {
		return true
	}
	combined := label + " " + identifier + " " + value
	return sensitiveTargetRegex.MatchString(combined)
}

// shouldRedactInput determines whether typed/filled text should be masked in
// markers.json and session activity logs.
func shouldRedactInput(text string, explicit bool, targetRole, targetLabel, targetIdentifier, targetValue string) bool {
	if explicit {
		return true
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	if emailValueRegex.MatchString(trimmed) {
		return true
	}
	if shouldRedactTarget(targetRole, targetLabel, targetIdentifier, targetValue) {
		return true
	}
	// If it's a 4-8 digit numeric string and target looks OTP-ish (already covered
	// above) or role is a text field, redact only when target is sensitive so we
	// don't hide harmless numeric inputs like zip codes or quantities.
	if otpDigitsRegex.MatchString(trimmed) && strings.Contains(strings.ToLower(targetRole), "secure") {
		return true
	}
	return false
}

// explicitRedactFlag reads secret/redact boolean flags from an input JSON body.
func explicitRedactFlag(record map[string]any) bool {
	if v, ok := record["redact"].(bool); ok && v {
		return true
	}
	if v, ok := record["secret"].(bool); ok && v {
		return true
	}
	return false
}

// formatInputPreview returns either the redaction mask or a truncated preview.
func formatInputPreview(text string, redact bool) string {
	if redact {
		return RedactedMask
	}
	preview := text
	if runes := []rune(text); len(runes) > 60 {
		preview = string(runes[:57]) + "..."
	}
	return preview
}
