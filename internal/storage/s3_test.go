package storage

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestS3ClientPutBytesSigV4(t *testing.T) {
	var gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client := NewS3Client(S3Config{
		Endpoint:  srv.URL,
		Bucket:    "sideband-bucket",
		Region:    "nyc3",
		AccessKey: "test-key",
		SecretKey: "test-secret",
	})

	if err := client.PutBytes(context.Background(), "backups/test.db", []byte("hello"), "application/octet-stream"); err != nil {
		t.Fatalf("PutBytes: %v", err)
	}
	if !strings.HasPrefix(gotAuth, "AWS4-HMAC-SHA256 Credential=test-key/") {
		t.Fatalf("unexpected Authorization header: %q", gotAuth)
	}
	if gotPath != "/sideband-bucket/backups/test.db" {
		t.Fatalf("unexpected path: %q", gotPath)
	}
}
