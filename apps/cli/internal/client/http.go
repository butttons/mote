package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var HTTPClient = &http.Client{}

type APIResponse struct {
	Status int
	Body   []byte
	Header http.Header
}

func ParseURL(raw string) (*url.URL, error) {
	return url.Parse(raw)
}

func URLOrigin(rawURL string) string {
	u, err := ParseURL(rawURL)
	if err == nil && u.Scheme != "" && u.Host != "" {
		return u.Scheme + "://" + u.Host
	}
	return rawURL
}

func DoHTTP(method, rawURL string, body []byte, timeoutMs int, token string, acceptJSON bool) (*APIResponse, error) {
	return DoHTTPWithWS(method, rawURL, body, timeoutMs, token, acceptJSON, wsRPCEnabledFromEnv())
}

func DoHTTPWithWS(method, rawURL string, body []byte, timeoutMs int, token string, acceptJSON bool, wsEnabled bool) (*APIResponse, error) {
	if wsEnabled && (method == "GET" || method == "POST" || method == "DELETE" || method == "PATCH" || method == "PUT" || method == "HEAD") {
		var rpcBody any
		validBody := true
		if len(body) > 0 {
			if json.Valid(body) {
				rpcBody = json.RawMessage(body)
			} else {
				validBody = false
			}
		}
		if validBody {
			if res, err := wsRPCRequest(method, rawURL, rpcBody, timeoutMs, token); err == nil {
				return res, nil
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()

	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return nil, &UnreachableError{Message: fmt.Sprintf("Cannot reach mote daemon at %s: %v", URLOrigin(rawURL), err)}
	}
	if acceptJSON {
		req.Header.Set("Accept", "application/json")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if trimmed := strings.TrimSpace(token); trimmed != "" {
		req.Header.Set("Authorization", "Bearer "+trimmed)
	}

	resp, err := HTTPClient.Do(req)
	if err != nil {
		return nil, &UnreachableError{Message: fmt.Sprintf("Cannot reach mote daemon at %s: %v", URLOrigin(rawURL), err)}
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, &UnreachableError{Message: fmt.Sprintf("Cannot reach mote daemon at %s: %v", URLOrigin(rawURL), err)}
	}
	return &APIResponse{Status: resp.StatusCode, Body: data, Header: resp.Header}, nil
}

func StatusError(status int) string {
	text := strings.TrimSpace(http.StatusText(status))
	if text == "" && status == 524 {
		text = "A Timeout Occurred"
	}
	if text == "" {
		return fmt.Sprintf("%d", status)
	}
	return fmt.Sprintf("%d %s", status, text)
}

func conciseBodySnippet(body []byte) string {
	text := strings.TrimSpace(string(body))
	if text == "" {
		return ""
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "<html") || strings.Contains(lower, "<!doctype") {
		return ""
	}
	lines := strings.Split(text, "\n")
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		if t := strings.TrimSpace(line); t != "" {
			parts = append(parts, t)
		}
	}
	joined := strings.Join(parts, " ")
	if len(joined) > 200 {
		joined = joined[:200] + "..."
	}
	return joined
}

func ErrorFromResponse(res *APIResponse) error {
	message := StatusError(res.Status)
	code := ""
	var details any
	if len(res.Body) > 0 {
		var payload struct {
			Error   any    `json:"error"`
			Code    string `json:"code"`
			Details any    `json:"details"`
		}
		if err := json.Unmarshal(res.Body, &payload); err == nil {
			if payload.Error != nil {
				if s, ok := payload.Error.(string); ok {
					if s != "" {
						message = s
					}
				} else {
					message = fmt.Sprint(payload.Error)
				}
			}
			code = payload.Code
			details = payload.Details
		} else if snippet := conciseBodySnippet(res.Body); snippet != "" {
			message = fmt.Sprintf("%s: %s", message, snippet)
		}
	}
	return &APIRequestError{Status: res.Status, Code: code, Message: message, Details: details}
}

func RequestJSONWithStatus(method, rawURL string, body any, timeoutMs int, token string) (int, []byte, error) {
	var encoded []byte
	if body != nil {
		var err error
		encoded, err = json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
	}
	res, err := DoHTTP(method, rawURL, encoded, timeoutMs, token, true)
	if err != nil {
		return 0, nil, err
	}
	if res.Status < 200 || res.Status >= 300 {
		return res.Status, res.Body, ErrorFromResponse(res)
	}
	return res.Status, res.Body, nil
}

func RequestJSON(method, rawURL string, body any, timeoutMs int, token string) ([]byte, error) {
	_, raw, err := RequestJSONWithStatus(method, rawURL, body, timeoutMs, token)
	return raw, err
}

func RequestBytes(rawURL string, timeoutMs int, token string) ([]byte, error) {
	res, err := DoHTTP(http.MethodGet, rawURL, nil, timeoutMs, token, false)
	if err != nil {
		return nil, err
	}
	if res.Status < 200 || res.Status >= 300 {
		return nil, ErrorFromResponse(res)
	}
	return res.Body, nil
}

func PrintJSON(w io.Writer, raw []byte) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		fmt.Fprintln(w, "null")
		return
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, trimmed, "", "  "); err == nil {
		fmt.Fprintln(w, buf.String())
		return
	}
	fmt.Fprintln(w, string(raw))
}

func PrintMarshaledJSON(w io.Writer, value any) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		fmt.Fprintln(w, "null")
		return
	}
	fmt.Fprintln(w, string(data))
}

func SessionURL(host Host, sessionID, suffix string) string {
	return strings.TrimRight(host.URL, "/") + "/api/sessions/" + url.PathEscape(sessionID) + suffix
}

func IsSessionNotFoundAPIError(err error) bool {
	var apiErr *APIRequestError
	return errors.As(err, &apiErr) && apiErr.Status == 404 && apiErr.Code == "SESSION_NOT_FOUND"
}

func RequestOnHosts(hosts []Host, method, sessionID, suffix string, body any, timeoutMs int) (Host, []byte, error) {
	var lastErr error
	for _, host := range hosts {
		raw, err := RequestJSON(method, SessionURL(host, sessionID, suffix), body, timeoutMs, host.Token)
		if err == nil {
			return host, raw, nil
		}
		// Once a host returns an HTTP response, that host owns the session.
		// Only 404 SESSION_NOT_FOUND (or transport failures) should fall
		// through to remaining hosts; preserve every other error verbatim.
		var apiErr *APIRequestError
		if errors.As(err, &apiErr) && !IsSessionNotFoundAPIError(apiErr) {
			return Host{}, nil, err
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = &UnreachableError{Message: "no hosts configured"}
	}
	return Host{}, nil, lastErr
}
