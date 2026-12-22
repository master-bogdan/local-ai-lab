package comfy_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/master-bogdan/local-ai-lab/internal/comfy"
)

func TestConfigureDesktopPreservesOtherPacksAndBacksUpOriginal(t *testing.T) {
	for _, original := range []string{"custom:\n  base_path: /old\n", "null\n"} {
		t.Run(original, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, "Library", "Application Support", "ComfyUI", "extra_models_config.yaml")
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
				t.Fatal(err)
			}
			backup, err := comfy.ConfigureDesktop(home, "/my models", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if saved, err := os.ReadFile(backup); err != nil || string(saved) != original {
				t.Fatalf("backup = %q, %v", saved, err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var packs map[string]map[string]any
			if err := yaml.Load(data, &packs); err != nil {
				t.Fatal(err)
			}
			if original != "null\n" && packs["custom"]["base_path"] != "/old" {
				t.Fatalf("existing pack lost: %s", data)
			}
			lab := packs["local_ai_lab"]
			if lab["base_path"] != "/my models" || lab["is_default"] != true || lab["text_encoders"] != "text_encoders" {
				t.Fatalf("invalid local pack: %s", data)
			}
		})
	}
}

func TestConfigureDesktopDoesNotFollowBackupSymlink(t *testing.T) {
	homeDir := t.TempDir()
	path := filepath.Join(homeDir, "Library", "Application Support", "ComfyUI", "extra_models_config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("existing: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("unchanged"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 7, 16, 12, 0, 0, 0, time.UTC)
	backup := path + ".backup-20260716-120000"
	if err := os.Symlink(victim, backup); err != nil {
		t.Fatal(err)
	}

	if _, err := comfy.ConfigureDesktop(homeDir, "/models", now); err == nil {
		t.Fatal("configuration followed an existing backup symlink")
	}
	got, err := os.ReadFile(victim)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "unchanged" {
		t.Fatalf("backup symlink target was overwritten: %q", got)
	}
}
