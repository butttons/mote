package daemon

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// S3Client is a minimal pure-Go stdlib S3-compatible object storage client.
// It uses path-style URLs (<endpoint>/<bucket>/<key>) and AWS Signature V4 so it
// works with Cloudflare R2, MinIO, Backblaze B2, and Amazon S3.
type S3Client struct {
	Endpoint        string
	Region          string
	Bucket          string
	AccessKeyID     string
	SecretAccessKey string
	PublicURL       string
	HTTPClient      *http.Client
	Now             func() time.Time
}

func NewS3Client(endpoint, region, bucket, accessKeyID, secretAccessKey, publicURL string) (*S3Client, error) {
	client := &S3Client{
		Endpoint:        strings.TrimSpace(endpoint),
		Region:          strings.TrimSpace(region),
		Bucket:          strings.TrimSpace(bucket),
		AccessKeyID:     strings.TrimSpace(accessKeyID),
		SecretAccessKey: secretAccessKey,
		PublicURL:       strings.TrimSpace(publicURL),
	}
	if client.Region == "" {
		client.Region = "auto"
	}
	if _, err := client.endpointURL(); err != nil {
		return nil, err
	}
	if client.Bucket == "" {
		return nil, fmt.Errorf("s3 bucket is required")
	}
	return client, nil
}

func NewS3ClientFromConfig(cfg RecordingStorageConfig) (*S3Client, error) {
	return NewS3Client(cfg.Endpoint, cfg.Region, cfg.Bucket, cfg.AccessKeyID, cfg.SecretAccessKey, cfg.PublicURL)
}

func (c *S3Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func (c *S3Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 2 * time.Minute}
}

// uploadClient has no overall Timeout: large uploads are bounded by putOnce's context instead.
func (c *S3Client) uploadClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{}
}

func (c *S3Client) endpointURL() (*url.URL, error) {
	endpoint := strings.TrimSpace(c.Endpoint)
	if endpoint == "" {
		return nil, fmt.Errorf("s3 endpoint is required")
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("invalid s3 endpoint: %q", c.Endpoint)
	}
	return parsed, nil
}

func (c *S3Client) region() string {
	region := strings.TrimSpace(c.Region)
	if region == "" {
		return "auto"
	}
	return region
}

func (c *S3Client) objectPath(key string) string {
	parsedEndpoint, _ := c.endpointURL()
	basePath := ""
	if parsedEndpoint != nil {
		basePath = strings.TrimRight(parsedEndpoint.Path, "/")
	}
	bucket := strings.TrimSpace(c.Bucket)
	return basePath + "/" + bucket + "/" + strings.TrimLeft(key, "/")
}

func (c *S3Client) objectURL(key string) (*url.URL, string, error) {
	parsedEndpoint, err := c.endpointURL()
	if err != nil {
		return nil, "", err
	}
	fullPath := c.objectPath(key)
	rawPath := awsURIEncode(fullPath, false)
	u := &url.URL{
		Scheme:  parsedEndpoint.Scheme,
		Host:    parsedEndpoint.Host,
		Path:    fullPath,
		RawPath: rawPath,
	}
	return u, rawPath, nil
}

func awsURIEncode(raw string, encodeSlash bool) string {
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') ||
			ch == '-' || ch == '_' || ch == '.' || ch == '~' || (!encodeSlash && ch == '/') {
			b.WriteByte(ch)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hexDigits[ch>>4])
		b.WriteByte(hexDigits[ch&0x0f])
	}
	return b.String()
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}

func sha256HexBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (c *S3Client) signingKey(shortDate string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+c.SecretAccessKey), shortDate)
	kRegion := hmacSHA256(kDate, c.region())
	kService := hmacSHA256(kRegion, "s3")
	return hmacSHA256(kService, "aws4_request")
}

func (c *S3Client) signRequest(method, canonicalURI, canonicalQuery, payloadHash string, now time.Time, host string, signedHeaders []string, canonicalHeaders string) string {
	amzDate := now.UTC().Format("20060102T150405Z")
	shortDate := now.UTC().Format("20060102")
	scope := shortDate + "/" + c.region() + "/s3/aws4_request"
	signedHeadersValue := strings.Join(signedHeaders, ";")
	canonicalRequest := strings.Join([]string{
		method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders,
		signedHeadersValue,
		payloadHash,
	}, "\n")
	canonicalHash := sha256HexBytes([]byte(canonicalRequest))
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		canonicalHash,
	}, "\n")
	signature := hex.EncodeToString(hmacSHA256(c.signingKey(shortDate), stringToSign))
	return fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		c.AccessKeyID, scope, signedHeadersValue, signature)
}

func (c *S3Client) signedRequest(ctx context.Context, method, key string, body io.Reader, contentLength int64, contentType, payloadHash string) (*http.Request, error) {
	if strings.TrimSpace(c.AccessKeyID) == "" || c.SecretAccessKey == "" {
		return nil, fmt.Errorf("s3 credentials are required")
	}
	u, canonicalURI, err := c.objectURL(key)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = contentLength
	}
	now := c.now()
	amzDate := now.Format("20060102T150405Z")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	host := u.Host
	canonicalHeaders := "host:" + host + "\n" +
		"x-amz-content-sha256:" + payloadHash + "\n" +
		"x-amz-date:" + amzDate + "\n"
	signedHeaders := []string{"host", "x-amz-content-sha256", "x-amz-date"}
	auth := c.signRequest(method, canonicalURI, "", payloadHash, now, host, signedHeaders, canonicalHeaders)
	req.Header.Set("Authorization", auth)
	return req, nil
}

func s3ErrorFromResponse(resp *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	message := strings.TrimSpace(string(data))
	if message == "" {
		message = http.StatusText(resp.StatusCode)
	}
	if resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("s3 %s: HTTP 403: %s (check that the storage access key has Object Read & Write on this bucket)", resp.Request.Method, message)
	}
	return fmt.Errorf("s3 %s: HTTP %d: %s", resp.Request.Method, resp.StatusCode, message)
}

// PutFile streams localPath to key, setting Content-Length, Content-Type, and
// the SigV4 payload hash header.
func (c *S3Client) PutFile(ctx context.Context, key, localPath, contentType string) error {
	file, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("s3 put requires a regular file: %s", localPath)
	}
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return err
	}
	payloadHash := hex.EncodeToString(hasher.Sum(nil))
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}
	var lastErr error
	for attempt := 0; attempt < s3PutMaxAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * time.Second):
			}
			if _, err := file.Seek(0, io.SeekStart); err != nil {
				return fmt.Errorf("rewind for retry after %v: %w", lastErr, err)
			}
		}
		retry, err := c.putOnce(ctx, key, file, info.Size(), contentType, payloadHash)
		if err == nil {
			return nil
		}
		lastErr = err
		if !retry {
			break
		}
	}
	return lastErr
}

// s3PutMaxAttempts bounds PutFile retries for transient failures (dropped
// keep-alive connections, 429, 5xx). Auth errors such as 403 fail immediately.
const s3PutMaxAttempts = 3

func (c *S3Client) putOnce(ctx context.Context, key string, file *os.File, size int64, contentType, payloadHash string) (bool, error) {
	// Scale the deadline with the payload (min 2 min, assuming >= 512 KB/s) so large
	// recordings aren't cut off by a fixed client timeout.
	parent := ctx
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute+time.Duration(size/(512*1024))*time.Second)
	defer cancel()
	// NopCloser: net/http closes request bodies, which would close `file` and break retries.
	req, err := c.signedRequest(ctx, http.MethodPut, key, io.NopCloser(file), size, contentType, payloadHash)
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Length", strconv.FormatInt(size, 10))
	resp, err := c.uploadClient().Do(req)
	if err != nil {
		return parent.Err() == nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500, s3ErrorFromResponse(resp)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return false, nil
}

// DeleteObject removes key. A 404 is treated as success.
func (c *S3Client) DeleteObject(ctx context.Context, key string) error {
	emptyHash := sha256HexBytes(nil)
	req, err := c.signedRequest(ctx, http.MethodDelete, key, nil, 0, "", emptyHash)
	if err != nil {
		return err
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return s3ErrorFromResponse(resp)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

// PresignGetURL returns a public URL when PublicURL is configured, otherwise a
// SigV4 query-string presigned GET URL valid for ttl.
func (c *S3Client) PresignGetURL(key string, ttl time.Duration) (string, error) {
	if publicURL := strings.TrimSpace(c.PublicURL); publicURL != "" {
		return strings.TrimRight(publicURL, "/") + "/" + strings.TrimLeft(key, "/"), nil
	}
	if strings.TrimSpace(c.AccessKeyID) == "" || c.SecretAccessKey == "" {
		return "", fmt.Errorf("s3 credentials are required to presign URLs")
	}
	parsedEndpoint, err := c.endpointURL()
	if err != nil {
		return "", err
	}
	u, canonicalURI, err := c.objectURL(key)
	if err != nil {
		return "", err
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	expires := int64(ttl / time.Second)
	if expires < 1 {
		expires = 1
	}
	now := c.now()
	amzDate := now.Format("20060102T150405Z")
	shortDate := now.Format("20060102")
	scope := shortDate + "/" + c.region() + "/s3/aws4_request"
	params := [][2]string{
		{"X-Amz-Algorithm", "AWS4-HMAC-SHA256"},
		{"X-Amz-Credential", c.AccessKeyID + "/" + scope},
		{"X-Amz-Date", amzDate},
		{"X-Amz-Expires", strconv.FormatInt(expires, 10)},
		{"X-Amz-SignedHeaders", "host"},
	}
	canonicalQuery := awsCanonicalQuery(params)
	host := u.Host
	canonicalHeaders := "host:" + host + "\n"
	const payloadHash = "UNSIGNED-PAYLOAD"
	canonicalRequest := strings.Join([]string{
		http.MethodGet,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders,
		"host",
		payloadHash,
	}, "\n")
	canonicalHash := sha256HexBytes([]byte(canonicalRequest))
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		canonicalHash,
	}, "\n")
	signature := hex.EncodeToString(hmacSHA256(c.signingKey(shortDate), stringToSign))
	return parsedEndpoint.Scheme + "://" + host + canonicalURI + "?" + canonicalQuery + "&X-Amz-Signature=" + signature, nil
}

func awsCanonicalQuery(params [][2]string) string {
	encoded := make([][2]string, 0, len(params))
	for _, param := range params {
		encoded = append(encoded, [2]string{awsURIEncode(param[0], true), awsURIEncode(param[1], true)})
	}
	sort.Slice(encoded, func(i, j int) bool {
		if encoded[i][0] != encoded[j][0] {
			return encoded[i][0] < encoded[j][0]
		}
		return encoded[i][1] < encoded[j][1]
	})
	parts := make([]string, 0, len(encoded))
	for _, pair := range encoded {
		parts = append(parts, pair[0]+"="+pair[1])
	}
	return strings.Join(parts, "&")
}

// LoadRecordingStorageConfig exposes the host's recording storage settings
// (config.json + MOTE_* env overrides) for diagnostics such as `mote doctor`.
func LoadRecordingStorageConfig(getenv func(string) string, configDir string) RecordingStorageConfig {
	return loadRecordingStorageConfig(getenv, configDir)
}

// ProbeRecordingStorage writes and deletes a tiny object under the configured
// prefix to prove the credentials can actually upload recordings.
func ProbeRecordingStorage(ctx context.Context, cfg RecordingStorageConfig) error {
	client, err := NewS3ClientFromConfig(cfg)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", "mote-storage-probe-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString("mote doctor storage probe\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	key := recordingObjectPrefix(cfg.Prefix, ".mote-doctor") + "probe.txt"
	if err := client.PutFile(ctx, key, tmp.Name(), "text/plain"); err != nil {
		return err
	}
	return client.DeleteObject(ctx, key)
}
