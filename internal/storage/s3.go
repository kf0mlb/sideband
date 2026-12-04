package storage

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// S3Config configures any S3-compatible object store (DigitalOcean Spaces, Cloudflare R2, AWS S3).
type S3Config struct {
	Endpoint  string
	Bucket    string
	Region    string
	AccessKey string
	SecretKey string
}

// Enabled returns true when S3 credentials and bucket are configured.
func (c S3Config) Enabled() bool {
	return c.Endpoint != "" && c.Bucket != "" && c.AccessKey != "" && c.SecretKey != ""
}

// S3Client performs SigV4-signed uploads to S3-compatible object storage without external SDKs.
type S3Client struct {
	cfg        S3Config
	httpClient *http.Client
}

// NewS3Client creates a lightweight S3-compatible client.
func NewS3Client(cfg S3Config) *S3Client {
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	return &S3Client{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}
}

// Enabled reports whether S3 credentials and bucket are configured.
func (c *S3Client) Enabled() bool {
	return c != nil && c.cfg.Enabled()
}

// ObjectURL returns the S3 object URL for objectKey.
func (c *S3Client) ObjectURL(objectKey string) string {
	if c == nil || !c.cfg.Enabled() {
		return ""
	}
	endpoint := strings.TrimRight(c.cfg.Endpoint, "/")
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		endpoint = "https://" + endpoint
	}
	key := strings.TrimLeft(objectKey, "/")
	return fmt.Sprintf("%s/%s/%s", endpoint, c.cfg.Bucket, key)
}

// PutFile uploads a local file to S3 under objectKey.
func (c *S3Client) PutFile(ctx context.Context, objectKey, localPath, contentType string) error {
	data, err := os.ReadFile(localPath)
	if err != nil {
		return err
	}
	return c.PutBytes(ctx, objectKey, data, contentType)
}

// PutBytes uploads raw bytes to S3 using AWS Signature Version 4.
func (c *S3Client) PutBytes(ctx context.Context, objectKey string, data []byte, contentType string) error {
	if !c.cfg.Enabled() {
		return fmt.Errorf("s3 storage is not configured")
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	urlStr := c.ObjectURL(objectKey)
	key := strings.TrimLeft(objectKey, "/")

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, urlStr, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType)
	c.signRequest(req, data)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("s3 put %s failed (%d): %s", key, resp.StatusCode, string(body))
	}
	return nil
}

// GetObject fetches an object from S3 using AWS Signature Version 4.
func (c *S3Client) GetObject(ctx context.Context, objectKey string) (io.ReadCloser, string, int64, error) {
	if !c.Enabled() {
		return nil, "", 0, fmt.Errorf("s3 storage is not configured")
	}
	urlStr := c.ObjectURL(objectKey)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return nil, "", 0, err
	}
	c.signRequest(req, nil)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, "", 0, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		resp.Body.Close()
		return nil, "", 0, fmt.Errorf("s3 get %s failed (%d): %s", objectKey, resp.StatusCode, string(body))
	}
	return resp.Body, resp.Header.Get("Content-Type"), resp.ContentLength, nil
}

func (c *S3Client) signRequest(req *http.Request, payload []byte) {
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	payloadHash := sha256Hex(payload)

	req.Header.Set("Host", req.URL.Host)
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)

	canonicalURI := req.URL.EscapedPath()
	canonicalHeaders := fmt.Sprintf("host:%s\nx-amz-content-sha256:%s\nx-amz-date:%s\n",
		req.URL.Host, payloadHash, amzDate)
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"

	canonicalReq := strings.Join([]string{
		req.Method,
		canonicalURI,
		"",
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")

	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, c.cfg.Region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256Hex([]byte(canonicalReq)),
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+c.cfg.SecretKey), dateStamp)
	kRegion := hmacSHA256(kDate, c.cfg.Region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	auth := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		c.cfg.AccessKey, scope, signedHeaders, sig)
	req.Header.Set("Authorization", auth)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}

// BackupLocalCopy writes a timestamped copy of srcDB into backupDir and returns its path.
func BackupLocalCopy(srcDB, backupDir string) (string, error) {
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return "", err
	}
	data, err := os.ReadFile(srcDB)
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("sideband-%s.db", time.Now().UTC().Format("20060102-150405"))
	dst := filepath.Join(backupDir, name)
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		return "", err
	}
	return dst, nil
}
