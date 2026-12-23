package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func decodeJSONObject(data []byte) (map[string]any, error) {
	var parsed any
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, err
	}
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("not an object")
	}
	return obj, nil
}

func marshalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	// json.Encoder appends a newline; TS JSON.stringify does not.
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func marshalJSONIndent(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func writeJSONResponse(w http.ResponseWriter, status int, body any, cors map[string]string) {
	if body == nil {
		body = map[string]any{}
	}
	payload, err := marshalJSON(body)
	if err != nil {
		payload = []byte(`{"error":"Failed to encode response","code":"INTERNAL_ERROR"}`)
		status = 500
	}
	headers := map[string]string{
		"Content-Type":   "application/json; charset=utf-8",
		"Content-Length": strconv.Itoa(len(payload)),
	}
	for k, v := range cors {
		headers[k] = v
	}
	for k, v := range headers {
		w.Header().Set(k, v)
	}
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

func writeAPIError(w http.ResponseWriter, err *ApiError, cors map[string]string) {
	if err == nil {
		err = NewApiError(500, "INTERNAL_ERROR", "Internal error", nil)
	}
	writeJSONResponse(w, err.Status, apiErrorBody(err), cors)
}

const maxJSONBodyBytes = 2_000_000

func readJSONBody(r *http.Request, maxBytes int) (any, *ApiError) {
	if maxBytes <= 0 {
		maxBytes = maxJSONBodyBytes
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, int64(maxBytes)+1))
	if err != nil {
		return nil, NewApiError(400, "INVALID_JSON", "Request body must be valid JSON.", nil)
	}
	if len(data) > maxBytes {
		return nil, NewApiError(413, "PAYLOAD_TOO_LARGE", "Request body is too large.", nil)
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return map[string]any{}, nil
	}
	var parsed any
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	if err := dec.Decode(&parsed); err != nil {
		return nil, NewApiError(400, "INVALID_JSON", "Request body must be valid JSON.", nil)
	}
	return normalizeJSONNumbers(parsed), nil
}

// normalizeJSONNumbers turns json.Number into float64 so validation matches
// JavaScript's single number type.
func normalizeJSONNumbers(v any) any {
	switch value := v.(type) {
	case json.Number:
		f, err := value.Float64()
		if err != nil {
			return nil
		}
		return f
	case map[string]any:
		for k, item := range value {
			value[k] = normalizeJSONNumbers(item)
		}
		return value
	case []any:
		for i, item := range value {
			value[i] = normalizeJSONNumbers(item)
		}
		return value
	default:
		return v
	}
}

func readBinaryBodyToFile(r *http.Request, destPath string, maxBytes int64) (int64, *ApiError) {
	if maxBytes <= 0 {
		maxBytes = MaxAppArtifactBytes
	}
	f, err := os.Create(destPath)
	if err != nil {
		return 0, NewApiError(500, "INTERNAL_ERROR", "Failed to create upload file: "+err.Error(), nil)
	}
	defer f.Close()
	reader := io.LimitReader(r.Body, maxBytes+1)
	n, err := io.Copy(f, reader)
	if err != nil {
		return n, NewApiError(400, "INVALID_REQUEST", "Failed to read request body: "+err.Error(), nil)
	}
	if n > maxBytes {
		_ = os.Remove(destPath)
		return n, NewApiError(413, "PAYLOAD_TOO_LARGE", "Request body is too large.", nil)
	}
	return n, nil
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.%s.tmp", path, os.Getpid(), randomHex(3))
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
