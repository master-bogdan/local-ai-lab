// Package tests exercise nativeinstall.Install against deterministic local
// archive fixtures in temporary private stores. No network, downloads,
// privilege, PATH changes, or process launches are involved.
package nativeinstall_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/master-bogdan/local-ai-lab/internal/inventory"
	"github.com/master-bogdan/local-ai-lab/internal/nativeinstall"
	"github.com/master-bogdan/local-ai-lab/internal/state"
)

const maxBytes = 1 << 20

// testPad returns 1 MiB of deterministic padding content used to widen
// the window between the staged executable write and publication.
func testPad() []byte {
	pad := make([]byte, 1<<20)
	for i := range pad {
		pad[i] = byte(i % 31)
	}
	return pad
}

type archiveEntry struct {
	name     string
	content  []byte
	typeflag byte
	linkname string
}

// buildTar serializes entries in order; zero typeflag means regular file.
func buildTar(t *testing.T, entries []archiveEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := tar.NewWriter(&buf)
	for _, entry := range entries {
		typeflag := entry.typeflag
		if typeflag == 0 {
			typeflag = tar.TypeReg
		}
		size := int64(len(entry.content))
		name := entry.name
		if typeflag == tar.TypeDir {
			size = 0
			name = filepath.ToSlash(path.Clean(name)) + "/"
		}
		header := &tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     size,
			Typeflag: typeflag,
			Linkname: entry.linkname,
		}
		if err := writer.WriteHeader(header); err != nil {
			t.Fatalf("write tar header %s: %v", entry.name, err)
		}
		if size > 0 {
			if _, err := writer.Write(entry.content); err != nil {
				t.Fatalf("write tar body %s: %v", entry.name, err)
			}
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close tar writer: %v", err)
	}
	return buf.Bytes()
}

func compressTar(t *testing.T, raw []byte, format string) []byte {
	t.Helper()
	var buf bytes.Buffer
	switch format {
	case "tgz":
		gz := gzip.NewWriter(&buf)
		if _, err := gz.Write(raw); err != nil {
			t.Fatalf("gzip write: %v", err)
		}
		if err := gz.Close(); err != nil {
			t.Fatalf("gzip close: %v", err)
		}
	case "tar.zst":
		zw, err := zstd.NewWriter(&buf)
		if err != nil {
			t.Fatalf("create zstd writer: %v", err)
		}
		if _, err := zw.Write(raw); err != nil {
			t.Fatalf("zstd write: %v", err)
		}
		if err := zw.Close(); err != nil {
			t.Fatalf("zstd close: %v", err)
		}
	default:
		t.Fatalf("unknown archive format %q", format)
	}
	return buf.Bytes()
}

var execContent = []byte("#!/bin/sh\necho native-ollama\n")
var libContent = []byte("fake-shared-object\n")

// standardEntries is the standard layout: one executable under bin/ and
// one data file under lib/ollama/.
func standardEntries() []archiveEntry {
	return []archiveEntry{
		{name: "bin/", typeflag: tar.TypeDir},
		{name: "lib/", typeflag: tar.TypeDir},
		{name: "lib/ollama/", typeflag: tar.TypeDir},
		{name: "bin/ollama", content: execContent},
		{name: "lib/ollama/libfoo.so", content: libContent},
	}
}

func openStore(t *testing.T) (*state.Store, string) {
	t.Helper()
	dir := t.TempDir()
	// t.TempDir mode depends on the ambient umask; the production store
	// validation stays strict, so fixtures are made 0700 explicitly.
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatalf("chmod store directory: %v", err)
	}
	store, err := state.Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	return store, dir
}

func newApproval(t *testing.T, store *state.Store) state.Approval {
	t.Helper()
	revision, err := store.CurrentRevision()
	if err != nil {
		t.Fatalf("current revision: %v", err)
	}
	approval, err := store.Approve(revision, time.Hour)
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	return approval
}

func digestHex(t *testing.T, content []byte) string {
	t.Helper()
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func writeSource(t *testing.T, dir, name string, content []byte) *os.File {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write source fixture %s: %v", name, err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open source fixture %s: %v", name, err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file
}

// fixture bundles a fresh private store, an approval at its current
// revision, and an open archive source with its size and digest pins.
type fixture struct {
	store    *state.Store
	storeDir string
	approval state.Approval
	src      *os.File
	size     uint64
	digest   string
	archive  []byte
}

func newFixture(t *testing.T, archive []byte) fixture {
	t.Helper()
	store, storeDir := openStore(t)
	approval := newApproval(t, store)
	src := writeSource(t, t.TempDir(), "archive", archive)
	return fixture{
		store:    store,
		storeDir: storeDir,
		approval: approval,
		src:      src,
		size:     uint64(len(archive)),
		digest:   digestHex(t, archive),
		archive:  archive,
	}
}

func versionDirPath(storeDir, pin string) string {
	return filepath.Join(storeDir, "ollama-runtime-"+pin)
}

func requireFile(t *testing.T, path string, want []byte) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("%s is not a regular file (mode %v)", path, info.Mode())
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s contents mismatch: got %d bytes, want %d", path, len(got), len(want))
	}
	return info
}

func requireDir(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		t.Fatalf("%s is not a real directory (mode %v)", path, info.Mode())
	}
	return info
}

func requireAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s to be absent, err = %v", path, err)
	}
}

func requireNotCommitted(t *testing.T, store *state.Store) {
	t.Helper()
	revision, err := store.CurrentRevision()
	if err != nil || revision != 0 {
		t.Fatalf("revision = %d (err %v), want 0 (uncommitted)", revision, err)
	}
}

func commitDummyOperation(t *testing.T, store *state.Store) {
	t.Helper()
	revision, err := store.CurrentRevision()
	if err != nil {
		t.Fatalf("current revision: %v", err)
	}
	approval, err := store.Approve(revision, time.Hour)
	if err != nil {
		t.Fatalf("approve dummy operation: %v", err)
	}
	artifact := filepath.Join(t.TempDir(), "dummy-artifact")
	specs := []state.StepSpec{{ID: "dummy", Ownership: inventory.OwnershipManaged, Path: artifact}}
	if _, err := store.Run(context.Background(), approval, specs, func(context.Context, state.Step) error {
		return os.WriteFile(artifact, []byte("dummy"), 0o600)
	}); err != nil {
		t.Fatalf("run dummy operation: %v", err)
	}
}

func install(t *testing.T, fx fixture, maxBytes uint64) (string, error) {
	t.Helper()
	return nativeinstall.Install(context.Background(), fx.store, fx.approval, fx.src, fx.size, fx.digest, maxBytes)
}

func TestInstallTGZ(t *testing.T) {
	fx := newFixture(t, compressTar(t, buildTar(t, standardEntries()), "tgz"))
	wantPath := filepath.Join(fx.storeDir, "ollama-runtime-"+fx.digest, "bin", "ollama")
	got, err := install(t, fx, maxBytes)
	if err != nil {
		t.Fatalf("install tgz: %v", err)
	}
	if got != wantPath {
		t.Fatalf("path = %s, want %s", got, wantPath)
	}
	if info := requireFile(t, wantPath, execContent); info.Mode().Perm() != 0o700 {
		t.Fatalf("executable permissions %o, want 0700", info.Mode().Perm())
	}
	libPath := filepath.Join(fx.storeDir, "ollama-runtime-"+fx.digest, "lib", "ollama", "libfoo.so")
	if info := requireFile(t, libPath, libContent); info.Mode().Perm() != 0o600 {
		t.Fatalf("data file permissions %o, want 0600", info.Mode().Perm())
	}
	if info := requireDir(t, filepath.Join(fx.storeDir, "ollama-runtime-"+fx.digest)); info.Mode().Perm() != 0o700 {
		t.Fatalf("version dir permissions %o, want 0700", info.Mode().Perm())
	}
	revision, err := fx.store.CurrentRevision()
	if err != nil || revision != 1 {
		t.Fatalf("revision = %d (err %v), want 1", revision, err)
	}
	journal, err := fx.store.LoadJournal()
	if err != nil || !journal.Completed {
		t.Fatalf("journal completed = %v (err %v), want true", journal.Completed, err)
	}
}

func TestInstallTarZst(t *testing.T) {
	fx := newFixture(t, compressTar(t, buildTar(t, standardEntries()), "tar.zst"))
	wantPath := filepath.Join(fx.storeDir, "ollama-runtime-"+fx.digest, "bin", "ollama")
	got, err := install(t, fx, maxBytes)
	if err != nil {
		t.Fatalf("install tar.zst: %v", err)
	}
	if got != wantPath {
		t.Fatalf("path = %s, want %s", got, wantPath)
	}
	if info := requireFile(t, wantPath, execContent); info.Mode().Perm() != 0o700 {
		t.Fatalf("executable permissions %o, want 0700", info.Mode().Perm())
	}
}

func TestInstallFlatMacOSLayout(t *testing.T) {
	entries := []archiveEntry{
		{name: "lib/ollama/", typeflag: tar.TypeDir},
		{name: "ollama", content: execContent},
		{name: "lib/ollama/libollama.dylib", content: libContent},
	}
	fx := newFixture(t, compressTar(t, buildTar(t, entries), "tgz"))
	versionDir := versionDirPath(fx.storeDir, fx.digest)
	wantPath := filepath.Join(versionDir, "bin", "ollama")
	got, err := install(t, fx, maxBytes)
	if err != nil {
		t.Fatalf("install flat layout: %v", err)
	}
	if got != wantPath {
		t.Fatalf("path = %s, want %s", got, wantPath)
	}
	requireFile(t, wantPath, execContent)
	requireAbsent(t, filepath.Join(versionDir, "ollama"))
	requireFile(t, filepath.Join(versionDir, "lib", "ollama", "libollama.dylib"), libContent)
}

func TestInstallPreservesSourceOffset(t *testing.T) {
	fx := newFixture(t, compressTar(t, buildTar(t, standardEntries()), "tgz"))
	head := make([]byte, 3)
	if _, err := io.ReadFull(fx.src, head); err != nil {
		t.Fatalf("prime source offset: %v", err)
	}
	if _, err := install(t, fx, maxBytes); err != nil {
		t.Fatalf("install: %v", err)
	}
	next := make([]byte, 3)
	if _, err := io.ReadFull(fx.src, next); err != nil {
		t.Fatalf("read after install: %v", err)
	}
	if !bytes.Equal(next, fx.archive[3:6]) {
		t.Fatalf("next bytes = %q, want %q; source offset was not preserved", next, fx.archive[3:6])
	}
}

func TestInstallRejectsInvalidArguments(t *testing.T) {
	archive := compressTar(t, buildTar(t, standardEntries()), "tgz")
	base := newFixture(t, archive)
	cases := []struct {
		name   string
		mutate func(fx *fixture)
		want   error
	}{
		{"nil context", func(fx *fixture) { _ = fx }, nil},
		{"nil store", func(fx *fixture) { _ = fx }, nil},
		{"nil source", func(fx *fixture) { fx.src = nil }, nil},
		{"zero size", func(fx *fixture) { fx.size = 0 }, nativeinstall.ErrInvalidPin},
		{"size mismatch", func(fx *fixture) { fx.size = uint64(len(archive)) + 1 }, nativeinstall.ErrInvalidPin},
		{"short digest", func(fx *fixture) { fx.digest = "abc" }, nativeinstall.ErrInvalidPin},
		{"non-hex digest", func(fx *fixture) { fx.digest = "z" + fx.digest[1:] }, nativeinstall.ErrInvalidPin},
		{"zero maxBytes", func(fx *fixture) { _ = fx }, nativeinstall.ErrInvalidLimit},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := base
			tc.mutate(&fx)
			var got string
			var err error
			switch tc.name {
			case "nil context":
				//lint:ignore SA1012 intentional nil context.Context: this case must prove Install rejects a nil context
				got, err = nativeinstall.Install(nil, fx.store, fx.approval, fx.src, fx.size, fx.digest, maxBytes)
			case "nil store":
				got, err = nativeinstall.Install(context.Background(), nil, fx.approval, fx.src, fx.size, fx.digest, maxBytes)
			case "zero maxBytes":
				got, err = nativeinstall.Install(context.Background(), fx.store, fx.approval, fx.src, fx.size, fx.digest, 0)
			default:
				got, err = nativeinstall.Install(context.Background(), fx.store, fx.approval, fx.src, fx.size, fx.digest, maxBytes)
			}
			if err == nil || got != "" {
				t.Fatalf("Install = (%q, %v), want error and empty path", got, err)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			requireNotCommitted(t, fx.store)
		})
	}
}

func TestInstallRejectsNonRegularSource(t *testing.T) {
	archive := compressTar(t, buildTar(t, standardEntries()), "tgz")
	fx := newFixture(t, archive)
	fx.src = func() *os.File {
		dir := t.TempDir()
		file, err := os.Open(dir)
		if err != nil {
			t.Fatalf("open directory handle: %v", err)
		}
		t.Cleanup(func() { _ = file.Close() })
		return file
	}()
	if _, err := install(t, fx, maxBytes); !errors.Is(err, nativeinstall.ErrInvalidSource) {
		t.Fatalf("error = %v, want ErrInvalidSource", err)
	}
}

func TestInstallRejectsBadStoreRoots(t *testing.T) {
	archive := compressTar(t, buildTar(t, standardEntries()), "tgz")
	digest := digestHex(t, archive)
	src := writeSource(t, t.TempDir(), "archive", archive)
	size := uint64(len(archive))

	t.Run("noncanonical", func(t *testing.T) {
		dir := t.TempDir()
		_ = os.Chmod(dir, 0o700)
		store, err := state.Open(dir + "/")
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		approval := newApproval(t, store)
		if _, err := nativeinstall.Install(context.Background(), store, approval, src, size, digest, maxBytes); !errors.Is(err, nativeinstall.ErrInvalidStore) {
			t.Fatalf("error = %v, want ErrInvalidStore", err)
		}
	})

	t.Run("symlink", func(t *testing.T) {
		parent := t.TempDir()
		real := filepath.Join(parent, "store")
		if err := os.Mkdir(real, 0o700); err != nil {
			t.Fatalf("mkdir real store: %v", err)
		}
		link := filepath.Join(parent, "store-link")
		if err := os.Symlink(real, link); err != nil {
			t.Fatalf("symlink store: %v", err)
		}
		store, err := state.Open(link)
		if err != nil {
			t.Fatalf("open store via symlink: %v", err)
		}
		approval := newApproval(t, store)
		if _, err := nativeinstall.Install(context.Background(), store, approval, src, size, digest, maxBytes); !errors.Is(err, nativeinstall.ErrInvalidStore) {
			t.Fatalf("error = %v, want ErrInvalidStore", err)
		}
	})

	t.Run("not private", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatalf("chmod store: %v", err)
		}
		store, err := state.Open(dir)
		if err != nil {
			t.Fatalf("open store: %v", err)
		}
		approval := newApproval(t, store)
		if _, err := nativeinstall.Install(context.Background(), store, approval, src, size, digest, maxBytes); !errors.Is(err, nativeinstall.ErrInvalidStore) {
			t.Fatalf("error = %v, want ErrInvalidStore", err)
		}
	})
}
func TestInstallRejectsUnsupportedArchive(t *testing.T) {
	fx := newFixture(t, []byte("this is definitely not a compressed tar stream"))
	_, err := install(t, fx, maxBytes)
	if !errors.Is(err, nativeinstall.ErrUnsupportedArchive) {
		t.Fatalf("error = %v, want ErrUnsupportedArchive", err)
	}
	requireAbsent(t, versionDirPath(fx.storeDir, fx.digest))
	requireNotCommitted(t, fx.store)
}

func TestInstallRejectsCollidingExecutables(t *testing.T) {
	entries := []archiveEntry{
		{name: "ollama", content: execContent},
		{name: "bin/ollama", content: execContent},
	}
	fx := newFixture(t, compressTar(t, buildTar(t, entries), "tgz"))
	_, err := install(t, fx, maxBytes)
	if !errors.Is(err, nativeinstall.ErrUnsafeEntry) {
		t.Fatalf("error = %v, want ErrUnsafeEntry", err)
	}
	requireAbsent(t, versionDirPath(fx.storeDir, fx.digest))
	requireNotCommitted(t, fx.store)
}

func TestInstallRejectsMissingExecutable(t *testing.T) {
	entries := []archiveEntry{
		{name: "lib/ollama/libfoo.so", content: libContent},
	}
	fx := newFixture(t, compressTar(t, buildTar(t, entries), "tgz"))
	_, err := install(t, fx, maxBytes)
	if !errors.Is(err, nativeinstall.ErrNoExecutable) {
		t.Fatalf("error = %v, want ErrNoExecutable", err)
	}
	requireAbsent(t, versionDirPath(fx.storeDir, fx.digest))
	requireNotCommitted(t, fx.store)
}

func TestInstallRejectsEmptyExecutable(t *testing.T) {
	entries := []archiveEntry{
		{name: "bin/", typeflag: tar.TypeDir},
		{name: "bin/ollama", content: nil},
	}
	fx := newFixture(t, compressTar(t, buildTar(t, entries), "tgz"))
	_, err := install(t, fx, maxBytes)
	if !errors.Is(err, nativeinstall.ErrNoExecutable) {
		t.Fatalf("error = %v, want ErrNoExecutable", err)
	}
	requireAbsent(t, versionDirPath(fx.storeDir, fx.digest))
	requireNotCommitted(t, fx.store)
}

func TestInstallRejectsUnsafeEntries(t *testing.T) {
	cases := []struct {
		name  string
		entry archiveEntry
	}{
		{"symlink", archiveEntry{name: "bin/ollama", typeflag: tar.TypeSymlink, linkname: "target"}},
		{"hardlink", archiveEntry{name: "lib/ollama/hard.so", typeflag: tar.TypeLink, linkname: "lib/ollama/libfoo.so"}},
		{"char device", archiveEntry{name: "dev/null", typeflag: tar.TypeChar}},
		{"absolute path", archiveEntry{name: "/etc/passwd", content: []byte("x")}},
		{"parent segment", archiveEntry{name: "../escape", content: []byte("x")}},
		{"backslash", archiveEntry{name: "bin\\ollama", content: execContent}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entries := []archiveEntry{
				{name: "bin/", typeflag: tar.TypeDir},
				{name: "bin/ollama", content: execContent},
				tc.entry,
			}
			fx := newFixture(t, compressTar(t, buildTar(t, entries), "tgz"))
			_, err := install(t, fx, maxBytes)
			if !errors.Is(err, nativeinstall.ErrUnsafeEntry) {
				t.Fatalf("error = %v, want ErrUnsafeEntry", err)
			}
			requireAbsent(t, versionDirPath(fx.storeDir, fx.digest))
			requireNotCommitted(t, fx.store)
		})
	}
}

func TestInstallRejectsExceededByteLimit(t *testing.T) {
	big := make([]byte, 300)
	for i := range big {
		big[i] = byte(i % 7)
	}
	entries := []archiveEntry{
		{name: "bin/ollama", content: execContent},
		{name: "lib/ollama/big.so", content: big},
	}
	fx := newFixture(t, compressTar(t, buildTar(t, entries), "tgz"))
	_, err := install(t, fx, 100)
	if !errors.Is(err, nativeinstall.ErrExceedsLimit) {
		t.Fatalf("error = %v, want ErrExceedsLimit", err)
	}
	requireAbsent(t, versionDirPath(fx.storeDir, fx.digest))
	requireNotCommitted(t, fx.store)
}

func TestInstallRejectsTooManyEntries(t *testing.T) {
	entries := make([]archiveEntry, 0, 4097)
	entries = append(entries, archiveEntry{name: "bin/ollama", content: execContent})
	for i := 0; i < 4096; i++ {
		entries = append(entries, archiveEntry{name: fmt.Sprintf("lib/f%04d", i), content: []byte("x")})
	}
	fx := newFixture(t, compressTar(t, buildTar(t, entries), "tgz"))
	_, err := install(t, fx, 1<<20)
	if !errors.Is(err, nativeinstall.ErrTooManyEntries) {
		t.Fatalf("error = %v, want ErrTooManyEntries", err)
	}
	requireAbsent(t, versionDirPath(fx.storeDir, fx.digest))
	requireNotCommitted(t, fx.store)
}

func TestInstallRejectsTruncatedArchive(t *testing.T) {
	archive := compressTar(t, buildTar(t, standardEntries()), "tgz")
	truncated := archive[:len(archive)/2]
	fx := newFixture(t, truncated)
	_, err := install(t, fx, maxBytes)
	if err == nil {
		t.Fatal("install truncated archive succeeded, want error")
	}
	requireAbsent(t, versionDirPath(fx.storeDir, fx.digest))
	requireNotCommitted(t, fx.store)
}

func TestInstallRejectsCorruptZstd(t *testing.T) {
	archive := compressTar(t, buildTar(t, standardEntries()), "tar.zst")
	if len(archive) < 8 {
		t.Fatalf("zstd fixture too small: %d bytes", len(archive))
	}
	corrupted := append([]byte(nil), archive...)
	corrupted[len(corrupted)/2] ^= 0xff
	fx := newFixture(t, corrupted)
	_, err := install(t, fx, maxBytes)
	if err == nil {
		t.Fatal("install corrupted zstd archive succeeded, want error")
	}
	requireAbsent(t, versionDirPath(fx.storeDir, fx.digest))
	requireNotCommitted(t, fx.store)
}
func TestInstallRejectsStaleApproval(t *testing.T) {
	fx := newFixture(t, compressTar(t, buildTar(t, standardEntries()), "tgz"))
	commitDummyOperation(t, fx.store)
	_, err := install(t, fx, maxBytes)
	if !errors.Is(err, state.ErrStaleApproval) {
		t.Fatalf("error = %v, want ErrStaleApproval", err)
	}
	requireAbsent(t, versionDirPath(fx.storeDir, fx.digest))
}

func TestInstallPreservesForeignVersionDirThenRetries(t *testing.T) {
	fx := newFixture(t, compressTar(t, buildTar(t, standardEntries()), "tgz"))
	versionDir := versionDirPath(fx.storeDir, fx.digest)
	foreign := []byte("foreign installation")
	if err := os.WriteFile(versionDir, foreign, 0o600); err != nil {
		t.Fatalf("write foreign entry: %v", err)
	}
	_, err := install(t, fx, maxBytes)
	if !errors.Is(err, nativeinstall.ErrVersionExists) {
		t.Fatalf("error = %v, want ErrVersionExists", err)
	}
	if got, readErr := os.ReadFile(versionDir); readErr != nil || !bytes.Equal(got, foreign) {
		t.Fatalf("foreign entry = %q (err %v), want preserved %q", got, readErr, foreign)
	}
	requireNotCommitted(t, fx.store)

	if err := os.Remove(versionDir); err != nil {
		t.Fatalf("remove foreign entry: %v", err)
	}
	wantPath := filepath.Join(versionDir, "bin", "ollama")
	got, err := install(t, fx, maxBytes)
	if err != nil {
		t.Fatalf("retry install: %v", err)
	}
	if got != wantPath {
		t.Fatalf("retry path = %s, want %s", got, wantPath)
	}
	requireFile(t, wantPath, execContent)
	revision, err := fx.store.CurrentRevision()
	if err != nil || revision != 1 {
		t.Fatalf("revision = %d (err %v), want 1 after retry", revision, err)
	}
}

func TestInstallAcceptsMaxUint64Budget(t *testing.T) {
	entries := []archiveEntry{
		{name: "bin/ollama", content: execContent},
		{name: "lib/ollama/tiny.so", content: []byte("abcd")},
	}
	fx := newFixture(t, compressTar(t, buildTar(t, entries), "tgz"))
	versionDir := versionDirPath(fx.storeDir, fx.digest)
	wantPath := filepath.Join(versionDir, "bin", "ollama")
	got, err := install(t, fx, math.MaxUint64)
	if err != nil {
		t.Fatalf("install with math.MaxUint64 budget: %v", err)
	}
	if got != wantPath {
		t.Fatalf("path = %s, want %s", got, wantPath)
	}
	requireFile(t, wantPath, execContent)
	requireFile(t, filepath.Join(versionDir, "lib", "ollama", "tiny.so"), []byte("abcd"))
	revision, err := fx.store.CurrentRevision()
	if err != nil || revision != 1 {
		t.Fatalf("revision = %d (err %v), want 1", revision, err)
	}
}

func TestInstallFlatMacOSLibrariesLandInBinBothOrders(t *testing.T) {
	orders := []struct {
		name    string
		entries []archiveEntry
	}{
		{"exec-first", []archiveEntry{
			{name: "ollama", content: execContent},
			{name: "libggml.dylib", content: libContent},
			{name: "lib/ollama/libollama.dylib", content: libContent},
		}},
		{"lib-first", []archiveEntry{
			{name: "lib/ollama/libollama.dylib", content: libContent},
			{name: "libggml.dylib", content: libContent},
			{name: "ollama", content: execContent},
		}},
	}
	for _, tc := range orders {
		t.Run(tc.name, func(t *testing.T) {
			fx := newFixture(t, compressTar(t, buildTar(t, tc.entries), "tgz"))
			versionDir := versionDirPath(fx.storeDir, fx.digest)
			wantPath := filepath.Join(versionDir, "bin", "ollama")
			got, err := install(t, fx, maxBytes)
			if err != nil {
				t.Fatalf("install flat layout: %v", err)
			}
			if got != wantPath {
				t.Fatalf("path = %s, want %s", got, wantPath)
			}
			if info := requireFile(t, wantPath, execContent); info.Mode().Perm() != 0o700 {
				t.Fatalf("executable permissions %o, want 0700", info.Mode().Perm())
			}
			if info := requireFile(t, filepath.Join(versionDir, "bin", "libggml.dylib"), libContent); info.Mode().Perm() != 0o600 {
				t.Fatalf("dylib permissions %o, want 0600", info.Mode().Perm())
			}
			requireFile(t, filepath.Join(versionDir, "lib", "ollama", "libollama.dylib"), libContent)
			requireAbsent(t, filepath.Join(versionDir, "ollama"))
			requireAbsent(t, filepath.Join(versionDir, "libggml.dylib"))
		})
	}

	fx := newFixture(t, compressTar(t, buildTar(t, []archiveEntry{
		{name: "ollama", content: execContent},
		{name: "bin/libggml.dylib", content: libContent},
		{name: "libggml.dylib", content: libContent},
	}), "tgz"))
	if _, err := install(t, fx, maxBytes); !errors.Is(err, nativeinstall.ErrUnsafeEntry) {
		t.Fatalf("error = %v, want ErrUnsafeEntry", err)
	}
	requireAbsent(t, versionDirPath(fx.storeDir, fx.digest))
	requireNotCommitted(t, fx.store)
}

func TestInstallHonorsCancelledContext(t *testing.T) {
	fx := newFixture(t, compressTar(t, buildTar(t, standardEntries()), "tgz"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := nativeinstall.Install(ctx, fx.store, fx.approval, fx.src, fx.size, fx.digest, maxBytes); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	requireAbsent(t, versionDirPath(fx.storeDir, fx.digest))
	requireNotCommitted(t, fx.store)
}

// observingContext embeds a context and invokes observe synchronously on
// every Err() check, letting a test act at the exact context checkpoints
// an install performs, without goroutines, polling, or timing.
type observingContext struct {
	context.Context
	observe func()
}

func (c *observingContext) Err() error {
	if c.observe != nil {
		c.observe()
	}
	return c.Context.Err()
}

func TestInstallRollbackPreservesForeignFileDuringExtraction(t *testing.T) {
	budget := uint64(2 << 20)
	entries := []archiveEntry{
		{name: "bin/", typeflag: tar.TypeDir},
		{name: "bin/ollama", content: execContent},
		{name: "lib/ollama/pad.so", content: testPad()},
		{name: "/etc/late-escape", content: []byte("x")},
	}
	fx := newFixture(t, compressTar(t, buildTar(t, entries), "tgz"))
	versionDir := versionDirPath(fx.storeDir, fx.digest)
	foreignPath := filepath.Join(versionDir, "foreign-data")
	foreign := []byte("foreign data placed during extraction")
	placed := false
	// observe runs synchronously on every context check inside Install;
	// it places the foreign file exactly once, at the first context check
	// after the version directory exists, so the injection happens
	// deterministically during extraction with no timing assumption.
	observe := func() {
		if placed {
			return
		}
		if _, err := os.Lstat(versionDir); err != nil {
			return
		}
		if err := os.WriteFile(foreignPath, foreign, 0o600); err != nil {
			return
		}
		placed = true
	}
	ctx := &observingContext{Context: context.Background(), observe: observe}
	if _, err := nativeinstall.Install(ctx, fx.store, fx.approval, fx.src, fx.size, fx.digest, budget); !errors.Is(err, nativeinstall.ErrUnsafeEntry) {
		t.Fatalf("error = %v, want ErrUnsafeEntry", err)
	}
	if !placed {
		t.Fatal("observer never ran: foreign file was never placed during extraction")
	}
	if got, rerr := os.ReadFile(foreignPath); rerr != nil || !bytes.Equal(got, foreign) {
		t.Fatalf("foreign file = %q (err %v), want preserved %q", got, rerr, foreign)
	}
	requireAbsent(t, filepath.Join(versionDir, "bin", "ollama"))
	requireDir(t, versionDir)
	requireNotCommitted(t, fx.store)

	if err := os.RemoveAll(versionDir); err != nil {
		t.Fatalf("operator cleanup: %v", err)
	}
	// The archive itself still carries the late invalid entry, so a
	// same-approval retry must fail safely again without touching foreign
	// data or committing anything. With the foreign data now cleaned up by
	// the operator, the retry's rollback can remove its own owned paths.
	if _, err := nativeinstall.Install(ctx, fx.store, fx.approval, fx.src, fx.size, fx.digest, budget); !errors.Is(err, nativeinstall.ErrUnsafeEntry) {
		t.Fatalf("retry error = %v, want ErrUnsafeEntry", err)
	}
	requireAbsent(t, filepath.Join(versionDir, "bin", "ollama"))
	requireNotCommitted(t, fx.store)
}

func TestInstallRejectsStagedReplacementBeforePublish(t *testing.T) {
	budget := uint64(2 << 20)
	entries := []archiveEntry{
		{name: "bin/", typeflag: tar.TypeDir},
		{name: "bin/ollama", content: execContent},
		{name: "lib/ollama/pad.so", content: testPad()},
	}
	fx := newFixture(t, compressTar(t, buildTar(t, entries), "tgz"))
	versionDir := versionDirPath(fx.storeDir, fx.digest)
	binDir := filepath.Join(versionDir, "bin")
	imposter := []byte("imposter executable bytes\n")
	originalPath := filepath.Join(fx.storeDir, "test-imposter-original")
	swappedPath := ""
	// observe runs synchronously on every context check inside Install;
	// it swaps the staged executable exactly once, at the first context
	// check where the temp already carries the complete executable bytes
	// (i.e. before publication), with no timing assumption.
	observe := func() {
		if swappedPath != "" {
			return
		}
		dirEntries, err := os.ReadDir(binDir)
		if err != nil {
			return
		}
		for _, de := range dirEntries {
			if !strings.HasPrefix(de.Name(), ".ollama-exec-") {
				continue
			}
			staged := filepath.Join(binDir, de.Name())
			data, rerr := os.ReadFile(staged)
			if rerr != nil || !bytes.Equal(data, execContent) {
				continue
			}
			// Rename the original to a test-owned path on the same
			// filesystem first, so the imposter is created with a fresh
			// inode and cannot inherit the identity the installer pinned.
			if rerr := os.Rename(staged, originalPath); rerr != nil {
				return
			}
			if rerr := os.WriteFile(staged, imposter, 0o700); rerr != nil {
				_ = os.Rename(originalPath, staged)
				return
			}
			swappedPath = staged
		}
	}
	ctx := &observingContext{Context: context.Background(), observe: observe}
	if _, err := nativeinstall.Install(ctx, fx.store, fx.approval, fx.src, fx.size, fx.digest, budget); !errors.Is(err, nativeinstall.ErrUnsafeEntry) {
		t.Fatalf("error = %v, want ErrUnsafeEntry", err)
	}
	if swappedPath == "" {
		t.Fatal("observer never ran: staged executable was never replaced before publication")
	}
	if got, rerr := os.ReadFile(swappedPath); rerr != nil || !bytes.Equal(got, imposter) {
		t.Fatalf("swapped staged file = %q (err %v), want preserved %q", got, rerr, imposter)
	}
	requireAbsent(t, filepath.Join(versionDir, "bin", "ollama"))
	requireDir(t, versionDir)
	requireNotCommitted(t, fx.store)

	if err := os.RemoveAll(versionDir); err != nil {
		t.Fatalf("operator cleanup: %v", err)
	}
	wantPath := filepath.Join(versionDir, "bin", "ollama")
	got, err := nativeinstall.Install(ctx, fx.store, fx.approval, fx.src, fx.size, fx.digest, budget)
	if err != nil {
		t.Fatalf("retry install: %v", err)
	}
	if got != wantPath {
		t.Fatalf("retry path = %s, want %s", got, wantPath)
	}
	requireFile(t, wantPath, execContent)
	revision, err := fx.store.CurrentRevision()
	if err != nil || revision != 1 {
		t.Fatalf("revision = %d (err %v), want 1 after retry", revision, err)
	}
}
