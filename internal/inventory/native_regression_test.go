package inventory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type mockTransport struct {
	responder func(*http.Request) (*http.Response, error)
}

func (m *mockTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return m.responder(req)
}

func TestDiscoverNative_Regression(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	// 1. Setup a mock client
	responder := func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/api/version" {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"version":"0.9.9"}`)),
				Header:     make(http.Header),
			}, nil
		} else if req.URL.Path == "/api/tags" {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"models":[{"name":"qwen3.5:4b"}]}`)),
				Header:     make(http.Header),
			}, nil
		}
		return nil, errors.New("not found")
	}
	client := &http.Client{Transport: &mockTransport{responder: responder}}
	endpoint := "127.0.0.1:11434"

	// Helper to create an executable file
	createExec := func(name string, content []byte) string {
		path := filepath.Join(tmpDir, name)
		if err := os.WriteFile(path, content, 0755); err != nil {
			t.Fatalf("failed to create exec: %v", err)
		}
		return path
	}

	// Helper to compute SHA256
	getHash := func(path string) string {
		f, _ := os.Open(path)
		defer f.Close()
		h := sha256.New()
		_, _ = io.Copy(h, f)
		return hex.EncodeToString(h.Sum(nil))
	}

	t.Run("managed_with_matching_hash", func(t *testing.T) {
		exePath := createExec("managed_exe", []byte("binary content"))
		hash := getHash(exePath)

		in := NativeInput{
			Endpoint:      endpoint,
			CLIPath:       exePath,
			ManagedPath:   exePath,
			ManagedSHA256: hash,
			Client:        client,
		}

		report, err := DiscoverNative(ctx, in)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if report.Ownership != OwnershipManaged {
			t.Errorf("expected managed ownership, got %q", report.Ownership)
		}
	})

	t.Run("unmanaged_symlink", func(t *testing.T) {
		exePath := createExec("target_exe", []byte("binary content"))
		linkPath := filepath.Join(tmpDir, "link_to_exe")
		if err := os.Symlink(exePath, linkPath); err != nil {
			t.Fatalf("failed to create symlink: %v", err)
		}

		in := NativeInput{
			Endpoint:      endpoint,
			CLIPath:       linkPath,
			ManagedPath:   linkPath,
			ManagedSHA256: getHash(exePath), // even if hash matches target
			Client:        client,
		}

		report, err := DiscoverNative(ctx, in)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// Should NOT be managed because it's a symlink
		if report.Ownership == OwnershipManaged {
			t.Errorf("expected unmanaged symlink, got %q", report.Ownership)
		}
		if report.Ownership != OwnershipExternal {
			t.Errorf("expected external ownership for symlink, got %q", report.Ownership)
		}
	})

	t.Run("missing_executable", func(t *testing.T) {
		in := NativeInput{
			Endpoint: endpoint,
			CLIPath:  filepath.Join(tmpDir, "non_existent"),
			Client:   client,
		}

		report, err := DiscoverNative(ctx, in)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// Mock is running, so it should be "running" but with empty CLIPath if not found
		if report.Status != "running" {
			t.Errorf("expected status running, got %q", report.Status)
		}
		if report.CLIPath != "" {
			t.Errorf("expected empty CLIPath, got %q", report.CLIPath)
		}
	})

	t.Run("non_executable_file", func(t *testing.T) {
		exePath := createExec("non_exec", []byte("not an executable"))
		os.Chmod(exePath, 0644)

		in := NativeInput{
			Endpoint: endpoint,
			CLIPath:  exePath,
			Client:   client,
		}

		report, err := DiscoverNative(ctx, in)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// Mock is running, so it should be "running" but with empty CLIPath if not found
		if report.Status != "running" {
			t.Errorf("expected status running, got %q", report.Status)
		}
		if report.CLIPath != "" {
			t.Errorf("expected empty CLIPath, got %q", report.CLIPath)
		}
	})

	t.Run("directory_as_cli_path", func(t *testing.T) {
		dirPath := filepath.Join(tmpDir, "a_directory")
		os.Mkdir(dirPath, 0755)

		in := NativeInput{
			Endpoint: endpoint,
			CLIPath:  dirPath,
			Client:   client,
		}

		report, err := DiscoverNative(ctx, in)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if report.Status != "running" {
			t.Errorf("expected status running, got %q", report.Status)
		}
		if report.CLIPath != "" {
			t.Errorf("expected empty CLIPath, got %q", report.CLIPath)
		}
	})

	t.Run("relative_path_rejected", func(t *testing.T) {
		in := NativeInput{
			Endpoint: endpoint,
			CLIPath:  "relative/path/to/exe",
			Client:   client,
		}

		report, err := DiscoverNative(ctx, in)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if report.Ownership != Ownership("") {
			t.Errorf("expected zero ownership for relative path, got %q", report.Ownership)
		}
	})
}
