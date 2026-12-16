package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func listDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestSaveWritesConfigWith0600(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "config.json")

	cfg := Config{Port: 4000, AdminEmail: "admin@example.org", AdminPassword: "test-hash", JWTSecret: "test-value"}
	if err := Save(cfg, path); err != nil {
		t.Fatalf("save: %v", err)
	}
	// Overwrite an existing file.
	cfg.AdminEmail = "new@example.org"
	if err := Save(cfg, path); err != nil {
		t.Fatalf("save again: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", perm)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var got Config
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.AdminEmail != "new@example.org" || got.AdminPassword != "test-hash" || got.Port != 4000 {
		t.Fatalf("unexpected content: %+v", got)
	}
	if names := listDir(t, filepath.Dir(path)); len(names) != 1 {
		t.Fatalf("expected only config.json, got %v", names)
	}
}

func TestSaveKeepsGeneratedSecretOutOfFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := Config{Port: 1, JWTSecret: "generated", jwtSecretGenerated: true}
	if err := Save(cfg, path); err != nil {
		t.Fatalf("save: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if bytes.Contains(data, []byte("generated")) {
		t.Fatal("generated jwt secret must not be written to config.json")
	}
}

// A failure while encoding must leave the old file byte-identical. Before the
// atomic write, the file was truncated before encoding started.
func TestSaveEncodeErrorKeepsOldFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	old := []byte("{\"adminEmail\": \"keep@example.org\"}\n")
	if err := os.WriteFile(path, old, 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}

	cfg := Config{Port: 1, AppPreferences: map[string]interface{}{"bad": make(chan int)}}
	if err := Save(cfg, path); err == nil {
		t.Fatal("expected an encode error")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(data, old) {
		t.Fatalf("old config changed: %q", data)
	}
	if names := listDir(t, dir); len(names) != 1 {
		t.Fatalf("expected only config.json, got %v", names)
	}
}

// When the final rename fails, Save returns the error and leaves no temp file.
func TestSaveRenameErrorLeavesNoTempFile(t *testing.T) {
	dir := t.TempDir()
	// A non-empty directory at the target path makes the rename fail.
	path := filepath.Join(dir, "config.json")
	if err := os.MkdirAll(filepath.Join(path, "blocker"), 0o700); err != nil {
		t.Fatalf("seed: %v", err)
	}

	if err := Save(Config{Port: 1}, path); err == nil {
		t.Fatal("expected a rename error")
	}
	if names := listDir(t, dir); len(names) != 1 || names[0] != "config.json" {
		t.Fatalf("expected only the blocking directory, got %v", names)
	}
}
