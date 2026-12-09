package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAIConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("AI_CONFIG_PATH", "")
	if cfg, err := loadAIConfig(); err != nil || cfg != (AIConfig{}) {
		t.Fatalf("missing default config must allow startup: %v", err)
	}
	file := filepath.Join(t.TempDir(), "ai.json")
	t.Setenv("AI_CONFIG_PATH", file)
	if _, err := loadAIConfig(); err == nil {
		t.Fatal("explicit config path must exist")
	}
	if err := os.WriteFile(file, []byte(`{"apiKey":" example-key "}`), 0600); err != nil {
		t.Fatal(err)
	}
	if cfg, err := loadAIConfig(); err != nil || cfg.APIKey != "example-key" {
		t.Fatalf("failed to read key file: %v", err)
	}
	if err := os.WriteFile(file, []byte(`{"apiKey":"example-key","example-key":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAIConfig(); err == nil || strings.Contains(err.Error(), "example-key") {
		t.Fatal("configuration must reject unknown keys without logging values")
	}
}
