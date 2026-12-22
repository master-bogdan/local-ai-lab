package releasepack_test

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/master-bogdan/local-ai-lab/internal/distribution"
	"github.com/master-bogdan/local-ai-lab/internal/releasepack"
)

func TestWriteArchiveIsDeterministicAndUsesRelativePaths(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "deploy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "local-ai-lab"), []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "deploy", "compose.yaml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(t.TempDir(), "first.tar.gz")
	second := filepath.Join(t.TempDir(), "second.tar.gz")

	if err := releasepack.WriteArchive(root, first); err != nil {
		t.Fatal(err)
	}
	if err := releasepack.WriteArchive(root, second); err != nil {
		t.Fatal(err)
	}

	if fileHash(t, first) != fileHash(t, second) {
		t.Fatal("identical bundle produced different archives")
	}
	got := archiveNames(t, first)
	want := []string{"deploy", "deploy/compose.yaml", "local-ai-lab"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("archive entries = %#v, want %#v", got, want)
	}
}

func TestBuildProducesInstallableReleaseAssets(t *testing.T) {
	projectDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	outputDir := filepath.Join(t.TempDir(), "dist")
	options := releasepack.Options{
		Version: "v0.1.0", Commit: "0123456789abcdef",
		OutputDir: outputDir, ProjectDir: projectDir,
	}
	if err := releasepack.Build(t.Context(), options); err != nil {
		t.Fatalf("build release: %v", err)
	}

	want := []string{
		"checksums.txt",
		"local-ai-lab-installer_darwin_arm64",
		"local-ai-lab-installer_linux_amd64",
		"local-ai-lab-installer_linux_arm64",
		"local-ai-lab_v0.1.0_darwin_arm64.tar.gz",
		"local-ai-lab_v0.1.0_linux_amd64.tar.gz",
		"local-ai-lab_v0.1.0_linux_arm64.tar.gz",
	}
	entries, err := os.ReadDir(outputDir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, entry := range entries {
		got = append(got, entry.Name())
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("release assets = %#v, want %#v", got, want)
	}
	var checksums strings.Builder
	for _, name := range want {
		if name == "checksums.txt" {
			continue
		}
		path := filepath.Join(outputDir, name)
		fmt.Fprintf(&checksums, "%x  %s\n", fileHash(t, path), name)
		if strings.HasPrefix(name, "local-ai-lab-installer_") {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o755 {
				t.Errorf("installer %s mode = %o, want 755", name, info.Mode().Perm())
			}
		}
	}
	if got := readFile(t, filepath.Join(outputDir, "checksums.txt")); got != checksums.String() {
		t.Fatalf("checksums do not match release files:\n%s\nwant:\n%s", got, checksums.String())
	}
	installerPath := filepath.Join(
		outputDir,
		"local-ai-lab-installer_"+runtime.GOOS+"_"+runtime.GOARCH,
	)
	version, err := exec.Command(installerPath, "--version").CombinedOutput()
	if err != nil {
		t.Fatalf("run native installer: %v\n%s", err, version)
	}
	if strings.TrimSpace(string(version)) != options.Version {
		t.Fatalf("installer version = %q, want %s", version, options.Version)
	}
	verifyNativeBundle(t, options)
}

func verifyNativeBundle(t *testing.T, options releasepack.Options) {
	t.Helper()
	release, err := distribution.GitHubRelease(options.Version, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the installer's normal checksum and extraction path offline.
	release.Archive.URL = "file:///" + release.Archive.Name
	release.Checksums.URL = "file:///" + release.Checksums.Name
	client := &http.Client{Transport: http.NewFileTransportFS(os.DirFS(options.OutputDir))}
	bundle, err := distribution.FetchBundle(t.Context(), client, release)
	if err != nil {
		t.Fatal(err)
	}
	defer bundle.Remove()
	manifest, err := distribution.InspectBundle(bundle.Root)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Version != options.Version || manifest.Commit != options.Commit ||
		manifest.OS != runtime.GOOS || manifest.Arch != runtime.GOARCH {
		t.Fatalf("wrong release manifest: %+v", manifest)
	}
	err = filepath.WalkDir(filepath.Join(options.ProjectDir, "deploy"), func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(options.ProjectDir, path)
		if err != nil {
			return err
		}
		if fileHash(t, filepath.Join(bundle.Root, rel)) != fileHash(t, path) {
			t.Errorf("release changed deployment asset %s", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCAL_AI_LAB_APP_ROOT", "")
	output, err := exec.Command(filepath.Join(bundle.Root, distribution.CommandName), "--help").CombinedOutput()
	if err != nil || !strings.Contains(string(output), options.Version+" ("+options.Commit+")") {
		t.Fatalf("run packaged application: %v\n%s", err, output)
	}
}

func fileHash(t *testing.T, path string) [sha256.Size]byte {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		t.Fatal(err)
	}
	return [sha256.Size]byte(hash.Sum(nil))
}

func archiveNames(t *testing.T, path string) []string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	compressed, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer compressed.Close()
	reader := tar.NewReader(compressed)
	var names []string
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, header.Name)
	}
	sort.Strings(names)
	return names
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(payload)
}
