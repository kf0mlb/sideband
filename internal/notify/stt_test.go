package notify

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestTranscribeWAV(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Fatalf("missing bearer auth header: %q", r.Header.Get("Authorization"))
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatalf("ParseMultipartForm: %v", err)
		}
		if r.FormValue("model") != "whisper-1" {
			t.Fatalf("unexpected model: %q", r.FormValue("model"))
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			t.Fatalf("missing file field: %v", err)
		}
		_ = file.Close()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"Hello, please call me back."}`))
	}))
	defer srv.Close()

	wavPath := filepath.Join(t.TempDir(), "test.wav")
	if err := os.WriteFile(wavPath, []byte("RIFF0000WAVEfmt "), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	got, err := TranscribeWAV(context.Background(), STTConfig{
		URL:    srv.URL,
		APIKey: "test-key",
		Model:  "whisper-1",
	}, wavPath)
	if err != nil {
		t.Fatalf("TranscribeWAV: %v", err)
	}
	if got != "Hello, please call me back." {
		t.Fatalf("unexpected transcript: %q", got)
	}
}
