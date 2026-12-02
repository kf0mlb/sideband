package config

import (
	"path/filepath"
	"testing"
)

func TestLoadCreatesDefaultAndPersistsTOML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sideband.toml")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.HTTPAddr != ":8080" || cfg.DefaultCountryCode != "1" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	cfg.ExternalIP = "203.0.113.10"
	cfg.S3Bucket = "sideband-spaces"
	cfg.RecordCalls = true
	if err := Save(path, cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load after Save: %v", err)
	}
	if reloaded.ExternalIP != "203.0.113.10" || reloaded.S3Bucket != "sideband-spaces" || !reloaded.RecordCalls {
		t.Fatalf("reloaded mismatch: %+v", reloaded)
	}
}
