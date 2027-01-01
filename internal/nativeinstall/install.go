package nativeinstall

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/klauspost/compress/zstd"

	"github.com/master-bogdan/local-ai-lab/internal/download"
	"github.com/master-bogdan/local-ai-lab/internal/inventory"
	"github.com/master-bogdan/local-ai-lab/internal/state"
)

// Install installs a trusted staged native Ollama archive into a fresh
// private version directory under the store. It re-verifies the exact
// compressed bytes against the size and SHA-256 pins, streams tar.zst or
// tgz with bounded memory, and publishes the executable only after every
// entry is written, mode-fixed, and synced under one managed journal step.
// It never executes, starts, or extracts outside the store, never adopts,
// overwrites, or deletes pre-existing installations, and preserves the
// caller handle: it never seeks, closes, or modifies src.
func Install(ctx context.Context, store *state.Store, approval state.Approval, src *os.File, size uint64, sha256Hex string, maxBytes uint64) (string, error) {
	if ctx == nil {
		return "", errors.New("context is required")
	}
	if store == nil {
		return "", errors.New("store is required")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	root := store.Dir()
	if root == "" || !filepath.IsAbs(root) {
		return "", fmt.Errorf("%w: %q is not an absolute path", ErrInvalidStore, root)
	}
	if err := verifyStoreRoot(root); err != nil {
		return "", err
	}
	if src == nil {
		return "", errors.New("source file is required")
	}
	sourceInfo, err := src.Stat()
	if err != nil {
		return "", fmt.Errorf("inspect source: %w", err)
	}
	if !sourceInfo.Mode().IsRegular() {
		return "", fmt.Errorf("%w: %v", ErrInvalidSource, sourceInfo)
	}
	if size == 0 || size > math.MaxInt64 {
		return "", fmt.Errorf("%w: size must be positive and fit in int64, got %d", ErrInvalidPin, size)
	}
	if uint64(sourceInfo.Size()) != size {
		return "", fmt.Errorf("%w: source length %d does not match pinned size %d", ErrInvalidPin, sourceInfo.Size(), size)
	}
	digest, err := canonicalDigest(sha256Hex)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidPin, err)
	}
	if maxBytes == 0 {
		return "", ErrInvalidLimit
	}
	if approval.OperationID == "" {
		return "", errors.New("approval operation ID is required")
	}
	versionDir := filepath.Join(root, versionPrefix+digest)
	executable := filepath.Join(versionDir, execRel)
	specs := []state.StepSpec{{
		ID:          fmt.Sprintf("install-ollama-runtime-sha256-%s-size-%d", digest, size),
		Description: fmt.Sprintf("install native Ollama runtime sha256=%s size=%d", digest, size),
		Ownership:   inventory.OwnershipManaged,
		Path:        executable,
	}}
	if _, err := store.Run(ctx, approval, specs, func(ctx context.Context, _ state.Step) error {
		return installAction(ctx, root, versionDir, src, size, digest, maxBytes)
	}); err != nil {
		return "", err
	}
	if err := committedExecutable(executable); err != nil {
		return "", err
	}
	return executable, nil
}

// Sentinel errors for installation failures. Approval, journal, and busy
// conditions surface as the state package sentinels through Store.Run.
var (
	// ErrInvalidStore reports that the store root is not an absolute
	// private (0700) directory or that it is a symlink.
	ErrInvalidStore = errors.New("store root must be an absolute private (0700) directory that is not a symlink")
	// ErrInvalidSource reports that the caller-supplied source is not an
	// open regular file.
	ErrInvalidSource = errors.New("source must be an open regular file")
	// ErrInvalidPin reports a malformed size or SHA-256 pin, or a source
	// length that does not match the pinned size.
	ErrInvalidPin = errors.New("size and SHA-256 pins are invalid or do not match the source length")
	// ErrInvalidLimit reports a non-positive unpacked byte limit.
	ErrInvalidLimit = errors.New("maxBytes must be a positive unpacked byte limit")
	// ErrUnsupportedArchive reports that the bytes are not a gzip or zstd
	// compressed stream, or that decompression cannot begin.
	ErrUnsupportedArchive = errors.New("archive is not a gzip or zstd compressed tar stream")
	// ErrUnsafeEntry reports an archive entry that is absolute, escaping,
	// backslashed, duplicate, colliding, a link, a device, or otherwise
	// unsupported.
	ErrUnsafeEntry = errors.New("archive entry is unsafe or unsupported")
	// ErrTooManyEntries reports that the archive exceeds the bounded entry
	// count.
	ErrTooManyEntries = errors.New("archive exceeds the bounded entry count")
	// ErrExceedsLimit reports that the cumulative unpacked bytes exceed
	// maxBytes.
	ErrExceedsLimit = errors.New("unpacked bytes exceed maxBytes")
	// ErrNoExecutable reports that the archive does not contain exactly one
	// nonempty ollama executable.
	ErrNoExecutable = errors.New("archive does not contain exactly one nonempty ollama executable")
	// ErrVersionExists reports that something already occupies the version
	// directory; the installer never adopts or overwrites it.
	ErrVersionExists = errors.New("version directory already exists; refusing to adopt or overwrite it")
)

const (
	versionPrefix = "ollama-runtime-"
	execRel       = "bin/ollama"
	// maxEntries bounds the number of archive entries accepted in one
	// installation.
	maxEntries = 4096
	// dirMode is the private mode forced on every directory the installer
	// creates, regardless of archive metadata and ambient umask.
	dirMode = 0o700
	// execMode is the private mode forced on the published executable.
	execMode = 0o700
	// execTempPrefix prefixes the private staging name the executable is
	// written under before it is published at bin/ollama.
	execTempPrefix = ".ollama-exec-"
	// dataMode is the private mode forced on every non-executable file.
	dataMode = 0o600
	// zstdDecoderMemory bounds decoder memory and the accepted zstd window
	// and decoded size for hostile streams.
	zstdDecoderMemory = 256 << 20
)

var (
	gzipMagic = []byte{0x1f, 0x8b}
	zstdMagic = []byte{0x28, 0xb5, 0x2f, 0xfd}
)

// cleanRel normalizes an archive entry name to a relative path using only
// forward slashes. It permits common leading "./" sequences and trailing
// directory slashes, and rejects empty names, absolute paths, parent
// segments, backslashes, and NUL bytes. A directory that resolves to the
// archive root returns an empty string.
func cleanRel(name string, isDir bool) (string, error) {
	if name == "" {
		return "", fmt.Errorf("%w: empty entry name", ErrUnsafeEntry)
	}
	if strings.ContainsRune(name, '\x00') {
		return "", fmt.Errorf("%w: entry name %q contains a NUL byte", ErrUnsafeEntry, name)
	}
	if strings.ContainsRune(name, '\\') {
		return "", fmt.Errorf("%w: entry name %q contains a backslash", ErrUnsafeEntry, name)
	}
	if strings.HasPrefix(name, "/") {
		return "", fmt.Errorf("%w: entry name %q is an absolute path", ErrUnsafeEntry, name)
	}
	segments := strings.Split(name, "/")
	rel := make([]string, 0, len(segments))
	for _, segment := range segments {
		if segment == "" || segment == "." {
			continue
		}
		if segment == ".." {
			return "", fmt.Errorf("%w: entry name %q contains a parent segment", ErrUnsafeEntry, name)
		}
		rel = append(rel, segment)
	}
	if len(rel) == 0 {
		if isDir {
			return "", nil
		}
		return "", fmt.Errorf("%w: entry name %q resolves to the archive root", ErrUnsafeEntry, name)
	}
	return strings.Join(rel, "/"), nil
}

// normalizeDest maps a normalized relative file path to its destination
// path inside the version directory. The flat macOS layout keeps its
// top-level files - the "ollama" executable and adjacent root-level
// libraries such as "libggml.dylib" - together under bin/; every other
// entry keeps its relative path, including the lib/ollama/ layout.
// Colliding outputs that normalize to the same destination are rejected
// by the caller's seen set.
func normalizeDest(rel string) string {
	if !strings.ContainsRune(rel, '/') {
		return "bin/" + rel
	}
	return rel
}

// verifyStoreRoot requires the store root to be a canonical absolute path,
// a real (not symlink) directory with private 0700 permissions.
func verifyStoreRoot(root string) error {
	if cleaned := filepath.Clean(root); cleaned != root {
		return fmt.Errorf("%w: %q is a noncanonical store root alias; use %q", ErrInvalidStore, root, cleaned)
	}
	info, err := os.Lstat(root)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidStore, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s is a symlink", ErrInvalidStore, root)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: %s is not a directory", ErrInvalidStore, root)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		return fmt.Errorf("%w: %s permissions %o are not private", ErrInvalidStore, root, perm)
	}
	return nil
}

// canonicalDigest accepts a 64-character hexadecimal SHA-256 pin in either
// case and returns its canonical lowercase form, matching the version
// directory name and download.VerifyArtifact pin rules.
func canonicalDigest(pin string) (string, error) {
	const length = sha256.Size * 2
	if len(pin) != length {
		return "", fmt.Errorf("sha256 pin must be exactly %d hexadecimal characters, got %d", length, len(pin))
	}
	digest, err := hex.DecodeString(pin)
	if err != nil || len(digest) != sha256.Size {
		return "", errors.New("sha256 pin must contain only hexadecimal characters")
	}
	return hex.EncodeToString(digest), nil
}

// ownedPath pins one installer-created path to the identity it observed
// at creation time, so rollback can prove the path is still ours before
// unlinking it.
type ownedPath struct {
	path  string
	info  os.FileInfo
	isDir bool
}

// ownedTracker records, in creation order, every file and directory a
// single install attempt created inside the trusted private store root.
// Rollback removes exactly this set, in reverse creation order, and never
// touches anything the installer did not create.
type ownedTracker struct {
	paths []ownedPath
}

// record pins path, which the caller just created, together with the
// identity info pinned at creation (for example the open handle's own
// fstat, which a path swap cannot influence) for later rollback and
// publish checks. A nil info falls back to the current lstat.
func (t *ownedTracker) record(path string, isDir bool, info os.FileInfo) error {
	if info == nil {
		var err error
		if info, err = os.Lstat(path); err != nil {
			return fmt.Errorf("pin created path %s: %w", path, err)
		}
	}
	if (isDir && !info.IsDir()) || (!isDir && !info.Mode().IsRegular()) {
		return fmt.Errorf("%w: created path %s is not the expected kind", ErrUnsafeEntry, path)
	}
	t.paths = append(t.paths, ownedPath{path: path, info: info, isDir: isDir})
	return nil
}

// removeIfOwned unlinks path only while it still points at the file with
// the pinned identity; a foreign entry that took the path is never
// removed. A nil pinned identity falls back to removing the path.
func removeIfOwned(path string, pinned os.FileInfo) {
	if pinned == nil {
		_ = os.Remove(path)
		return
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !os.SameFile(info, pinned) {
		return
	}
	_ = os.Remove(path)
}

// repath moves a tracked entry from old to new after a rename, re-pinning
// it to the identity pinned at creation.
func (t *ownedTracker) repath(old, new string) {
	for i := range t.paths {
		if t.paths[i].path == old {
			t.paths[i].path = new
			return
		}
	}
}

// find returns the tracked entry for path, if any.
func (t *ownedTracker) find(path string) (ownedPath, bool) {
	for i := range t.paths {
		if t.paths[i].path == path {
			return t.paths[i], true
		}
	}
	return ownedPath{}, false
}

// rollback removes exactly the paths this attempt created, in reverse
// creation order, so children are unlinked before their parents. Every
// path is identity-checked against the identity pinned at creation: a
// swapped, replaced, or symlinked path stops the rollback (fail closed)
// and all remaining paths are left untouched, so foreign data placed in
// the version directory during the attempt is preserved and a retry
// stays possible once the operator removes it. Directories are removed
// non-recursively and only while empty.
func (t *ownedTracker) rollback() error {
	for i := len(t.paths) - 1; i >= 0; i-- {
		p := t.paths[i]
		info, err := os.Lstat(p.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("rollback: inspect %s: %w", p.path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("rollback: %s is a symlink; refusing to remove it", p.path)
		}
		if p.isDir && !info.IsDir() {
			return fmt.Errorf("rollback: %s is no longer a directory; refusing to remove it", p.path)
		}
		if !p.isDir && !info.Mode().IsRegular() {
			return fmt.Errorf("rollback: %s is no longer a regular file; refusing to remove it", p.path)
		}
		if !os.SameFile(info, p.info) {
			return fmt.Errorf("rollback: %s no longer matches the identity pinned at creation; refusing to remove it", p.path)
		}
		if p.isDir {
			names, readErr := os.ReadDir(p.path)
			if readErr != nil {
				return fmt.Errorf("rollback: list %s: %w", p.path, readErr)
			}
			if len(names) > 0 {
				return fmt.Errorf("rollback: %s still contains data this install did not remove; refusing to remove it", p.path)
			}
		}
		if err := os.Remove(p.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("rollback: remove %s: %w", p.path, err)
		}
	}
	return nil
}

// ensureOneDir creates a single private 0700 directory at dir if it is
// absent and reports whether it created it. An existing entry must be a
// real directory (not a symlink, file, or device) or the call fails
// closed.
func ensureOneDir(dir string) (bool, error) {
	info, err := os.Lstat(dir)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return false, fmt.Errorf("%w: %s exists and is not a directory", ErrUnsafeEntry, dir)
		}
		return false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("inspect directory %s: %w", dir, err)
	}
	if err := os.Mkdir(dir, dirMode); err != nil {
		if errors.Is(err, os.ErrExist) {
			info, statErr := os.Lstat(dir)
			if statErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				return false, fmt.Errorf("%w: %s appeared and is not a directory", ErrUnsafeEntry, dir)
			}
			return false, nil
		}
		return false, fmt.Errorf("create directory %s: %w", dir, err)
	}
	if err := os.Chmod(dir, dirMode); err != nil {
		return true, fmt.Errorf("chmod directory %s: %w", dir, err)
	}
	return true, nil
}

// ensureDirChain creates the private directory chain under base for the
// relative slash path rel, segment by segment, and syncs each parent
// directory after a creation so directories are durable even if the
// install is interrupted. An empty or "." rel is a no-op on base itself.
func ensureDirChain(base, rel string, owned *ownedTracker) error {
	if rel == "" || rel == "." {
		return nil
	}
	cur := base
	for _, segment := range strings.Split(rel, "/") {
		cur = filepath.Join(cur, segment)
		created, err := ensureOneDir(cur)
		if err != nil {
			return err
		}
		if created {
			if err := owned.record(cur, true, nil); err != nil {
				return err
			}
			if err := syncDir(filepath.Dir(cur)); err != nil {
				return err
			}
		}
	}
	return nil
}

// syncDir syncs the directory entry itself so metadata changes are
// durable.
func syncDir(dir string) error {
	handle, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open directory %s for sync: %w", dir, err)
	}
	defer handle.Close()
	if err := handle.Sync(); err != nil {
		return fmt.Errorf("sync directory %s: %w", dir, err)
	}
	return nil
}

// writeEntry streams exactly size bytes of one tar entry into dest as a
// new private file. O_EXCL refuses to create or replace any existing
// entry, an explicit chmod defeats the ambient umask, the file is synced
// before it is considered durable, and on any failure only the file this
// call created is removed.
func writeEntry(ctx context.Context, dest string, body io.Reader, size int64, mode os.FileMode, owned *ownedTracker) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%w: %s already exists", ErrUnsafeEntry, dest)
		}
		return fmt.Errorf("create %s: %w", dest, err)
	}
	// Pin the identity of the very file this handle created. The path can
	// be swapped while the bytes are written; the open handle's own fstat
	// cannot be influenced by a path swap, so it stays the creation-time
	// identity for every later check.
	created, statErr := file.Stat()
	if statErr != nil {
		file.Close()
		removeIfOwned(dest, created)
		return fmt.Errorf("pin created file %s: %w", dest, statErr)
	}
	committed := false
	defer func() {
		closeErr := file.Close()
		if !committed {
			removeIfOwned(dest, created)
		}
		if err == nil && closeErr != nil {
			err = fmt.Errorf("close %s: %w", dest, closeErr)
			removeIfOwned(dest, created)
		}
	}()
	written, copyErr := io.CopyN(file, ctxReader{ctx: ctx, r: body}, size)
	if copyErr != nil {
		return fmt.Errorf("write %s: %w", dest, copyErr)
	}
	if written != size {
		return fmt.Errorf("write %s: short read of %d of %d bytes", dest, written, size)
	}
	if err := file.Chmod(mode); err != nil {
		return fmt.Errorf("chmod %s: %w", dest, err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync %s: %w", dest, err)
	}
	pathInfo, pathErr := os.Lstat(dest)
	if pathErr != nil {
		return fmt.Errorf("inspect %s: %w", dest, pathErr)
	}
	if pathInfo.Mode()&os.ModeSymlink != 0 || !pathInfo.Mode().IsRegular() || !os.SameFile(pathInfo, created) {
		return fmt.Errorf("%w: %s was replaced while it was being written", ErrUnsafeEntry, dest)
	}
	committed = true
	// Pin the path's final identity, which carries the final size, so a
	// later publish check can compare both identity and size against the
	// completed write.
	return owned.record(dest, false, pathInfo)
}

// newArchiveReader detects the compressed format by magic bytes and returns
// a streaming decompressed reader over the whole archive. All reads use
// offset-independent ReadAt access on the shared handle, so the caller's
// read offset is preserved. The caller closes the returned reader exactly
// once; draining it to EOF surfaces truncated or corrupt stream tails.
func newArchiveReader(ctx context.Context, src *os.File, size uint64) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if size < 4 {
		return nil, fmt.Errorf("%w: archive is too small to identify", ErrUnsupportedArchive)
	}
	header, err := io.ReadAll(io.NewSectionReader(src, 0, 4))
	if err != nil {
		return nil, fmt.Errorf("read archive magic: %w", err)
	}
	// Decompressors expect the stream from byte zero, magic included: the
	// gzip header and the zstd frame both begin with the magic bytes.
	body := io.NewSectionReader(src, 0, int64(size))
	switch {
	case len(header) >= 2 && bytes.Equal(header[:2], gzipMagic):
		gz, err := gzip.NewReader(body)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnsupportedArchive, err)
		}
		return gz, nil
	case bytes.Equal(header, zstdMagic):
		decoder, err := zstd.NewReader(body,
			zstd.WithDecoderConcurrency(1),
			zstd.WithDecoderLowmem(true),
			zstd.WithDecoderMaxMemory(zstdDecoderMemory),
		)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnsupportedArchive, err)
		}
		return zstdReadCloser{decoder: decoder}, nil
	default:
		return nil, fmt.Errorf("%w: unknown magic bytes % x", ErrUnsupportedArchive, header)
	}
}

// zstdReadCloser adapts the klauspost zstd decoder (whose Close takes no
// arguments and reports no error) as an io.ReadCloser.
type zstdReadCloser struct {
	decoder *zstd.Decoder
}

func (z zstdReadCloser) Read(p []byte) (int, error) { return z.decoder.Read(p) }
func (z zstdReadCloser) Close() error               { z.decoder.Close(); return nil }

// ctxReader wraps a reader and surfaces context cancellation on every
// read, so large entry copies and the archive tail drain stay responsive
// to a cancelled context.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// extract streams the verified archive into versionDir entry by entry with
// bounded memory. It accepts only regular files and directories, enforces
// the entry count and the cumulative unpacked byte limit (checked
// overflow-safely), writes with private forced modes inside versionDir
// only, and checks the context throughout. It never executes or starts
// anything.
func extract(ctx context.Context, versionDir string, owned *ownedTracker, src *os.File, size uint64, maxBytes uint64) error {
	reader, err := newArchiveReader(ctx, src, size)
	if err != nil {
		return err
	}
	defer reader.Close()
	tarReader := tar.NewReader(reader)
	seen := make(map[string]bool)
	used := uint64(0)
	execCount := 0
	execStage := ""
	entries := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		header, nextErr := tarReader.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return fmt.Errorf("read tar entry: %w", nextErr)
		}
		entries++
		if entries > maxEntries {
			return fmt.Errorf("%w: more than %d entries", ErrTooManyEntries, maxEntries)
		}
		isDir := header.Typeflag == tar.TypeDir
		if !isDir && header.Typeflag != tar.TypeReg {
			return fmt.Errorf("%w: entry %q of type %q is unsupported", ErrUnsafeEntry, header.Name, header.Typeflag)
		}
		if header.Size < 0 {
			return fmt.Errorf("%w: entry %q has a negative size", ErrUnsafeEntry, header.Name)
		}
		if isDir && header.Size != 0 {
			return fmt.Errorf("%w: directory entry %q has a nonzero size", ErrUnsafeEntry, header.Name)
		}
		rel, relErr := cleanRel(header.Name, isDir)
		if relErr != nil {
			return relErr
		}
		if isDir {
			if rel == "" {
				continue
			}
			if seen[rel] {
				return fmt.Errorf("%w: entry %q collides with an earlier entry at %s", ErrUnsafeEntry, header.Name, rel)
			}
			seen[rel] = true
			if err := ensureDirChain(versionDir, rel, owned); err != nil {
				return err
			}
			continue
		}
		destRel := normalizeDest(rel)
		if seen[destRel] {
			return fmt.Errorf("%w: entry %q collides with an earlier entry at %s", ErrUnsafeEntry, header.Name, destRel)
		}
		seen[destRel] = true
		if destRel == execRel && header.Size == 0 {
			return fmt.Errorf("%w: executable entry %q is empty", ErrNoExecutable, header.Name)
		}
		entrySize := uint64(header.Size)
		if entrySize > maxBytes-used {
			return fmt.Errorf("%w: %d bytes plus %d more exceed maxBytes %d", ErrExceedsLimit, used, header.Size, maxBytes)
		}
		used += entrySize
		if err := ensureDirChain(versionDir, filepath.ToSlash(filepath.Dir(destRel)), owned); err != nil {
			return err
		}
		mode := os.FileMode(dataMode)
		dest := filepath.Join(versionDir, filepath.FromSlash(destRel))
		if destRel == execRel {
			mode = execMode
			execCount++
			stage, stageErr := stagedExecutablePath(filepath.Dir(dest))
			if stageErr != nil {
				return stageErr
			}
			dest = stage
			execStage = dest
		}
		if err := writeEntry(ctx, dest, tarReader, header.Size, mode, owned); err != nil {
			return err
		}
		if err := syncDir(filepath.Dir(dest)); err != nil {
			return err
		}
	}
	// Drain the decompressor so a truncated or corrupt tail (gzip CRC
	// trailer, zstd frame checksum) fails the install even when every tar
	// entry already completed.
	if _, err := io.Copy(io.Discard, ctxReader{ctx: ctx, r: reader}); err != nil {
		return fmt.Errorf("verify archive tail: %w", err)
	}
	if execCount != 1 {
		return fmt.Errorf("%w: found %d executable entries, want exactly one", ErrNoExecutable, execCount)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Publish only now that every entry is written, the stream is
	// verified, the limits hold, and the context is still alive: the
	// final path is created exactly once, after all checks succeeded.
	return publishExecutable(ctx, filepath.Join(versionDir, execRel), execStage, owned)
}

// stagedExecutablePath returns a unique private staging name inside dir
// for the executable bytes. The staging name never collides with a
// published path and is created exclusively (O_EXCL) by writeEntry.
func stagedExecutablePath(dir string) (string, error) {
	nonce := make([]byte, 8)
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("generate staging name: %w", err)
	}
	return filepath.Join(dir, execTempPrefix+hex.EncodeToString(nonce)), nil
}

// publishExecutable links the staged executable to its final managed path
// bin/ollama. It fails closed unless the staged file still carries the
// identity that the owned tracker pinned when this install created it, so
// a staged file that was replaced after its bytes were written is never
// published. The final path must not already exist; os.Link creates it
// atomically and never replaces it. The published file is re-verified
// against the same creation-time identity through its open handle before
// the mode is fixed on that handle, so a foreign path is never chmodded.
// The staging temp is removed only while its own identity and its parent
// directory still match what this install created, and the tracked
// ownership entry follows the link so a later failure still rolls the
// published file back.
func publishExecutable(ctx context.Context, finalPath, stagedPath string, owned *ownedTracker) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	pinned, ok := owned.find(stagedPath)
	if !ok {
		return fmt.Errorf("%w: staged executable %s was not created by this install", ErrUnsafeEntry, stagedPath)
	}
	stagedInfo, err := os.Lstat(stagedPath)
	if err != nil {
		return fmt.Errorf("inspect staged executable %s: %w", stagedPath, err)
	}
	if stagedInfo.Mode()&os.ModeSymlink != 0 || !stagedInfo.Mode().IsRegular() ||
		stagedInfo.Size() != pinned.info.Size() || !os.SameFile(stagedInfo, pinned.info) {
		return fmt.Errorf("%w: staged executable %s is no longer the file this install created; refusing to publish", ErrUnsafeEntry, stagedPath)
	}
	if _, err := os.Lstat(finalPath); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return fmt.Errorf("%w: %s already exists; refusing to replace it", ErrUnsafeEntry, finalPath)
		}
		return fmt.Errorf("inspect %s: %w", finalPath, err)
	}
	if err := os.Link(stagedPath, finalPath); err != nil {
		return fmt.Errorf("publish executable %s: %w", finalPath, err)
	}
	handle, err := os.Open(finalPath)
	if err != nil {
		return fmt.Errorf("open published executable %s: %w", finalPath, err)
	}
	published, statErr := handle.Stat()
	if statErr != nil {
		handle.Close()
		return fmt.Errorf("stat published executable %s: %w", finalPath, statErr)
	}
	if published.Mode()&os.ModeSymlink != 0 || !published.Mode().IsRegular() ||
		published.Size() != pinned.info.Size() || !os.SameFile(published, pinned.info) {
		handle.Close()
		return fmt.Errorf("%w: published executable %s is not the file this install created", ErrUnsafeEntry, finalPath)
	}
	if err := handle.Chmod(execMode); err != nil {
		handle.Close()
		return fmt.Errorf("chmod %s: %w", finalPath, err)
	}
	if err := handle.Sync(); err != nil {
		handle.Close()
		return fmt.Errorf("sync %s: %w", finalPath, err)
	}
	if closeErr := handle.Close(); closeErr != nil {
		return fmt.Errorf("close %s: %w", finalPath, closeErr)
	}
	owned.repath(stagedPath, finalPath)
	if err := removeOwnedStagedTemp(stagedPath, owned, pinned); err != nil {
		return err
	}
	return syncDir(filepath.Dir(finalPath))
}

// removeOwnedStagedTemp unlinks the staging temp after publication, but
// only while its parent directory is still the owned directory it was
// created in and the temp still carries the identity pinned at
// creation. A swapped temp or parent fails closed instead of deleting a
// foreign path.
func removeOwnedStagedTemp(stagedPath string, owned *ownedTracker, pinned ownedPath) error {
	parent := filepath.Dir(stagedPath)
	parentPin, ok := owned.find(parent)
	if !ok {
		return fmt.Errorf("%w: parent %s of staged temp is not owned by this install", ErrUnsafeEntry, parent)
	}
	parentInfo, err := os.Lstat(parent)
	if err != nil {
		return fmt.Errorf("inspect staged temp parent %s: %w", parent, err)
	}
	if parentInfo.Mode()&os.ModeSymlink != 0 || !parentInfo.IsDir() || !os.SameFile(parentInfo, parentPin.info) {
		return fmt.Errorf("%w: staged temp parent %s is no longer the owned directory", ErrUnsafeEntry, parent)
	}
	info, err := os.Lstat(stagedPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("inspect staged temp %s: %w", stagedPath, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || !os.SameFile(info, pinned.info) {
		return fmt.Errorf("%w: staged temp %s was swapped; refusing to remove it", ErrUnsafeEntry, stagedPath)
	}
	if err := os.Remove(stagedPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove staged temp %s: %w", stagedPath, err)
	}
	return nil
}

// installAction is the managed step body. It refuses to adopt or overwrite
// an existing version directory, re-verifies the exact compressed bytes,
// creates the fresh private version directory exclusively, streams the
// archive into it, and syncs the durable writes. On any error after the
// version directory was created it removes only that directory; a
// pre-existing entry at the same path is never touched, so the failure
// stays retryable with the same approval.
func installAction(ctx context.Context, root, versionDir string, src *os.File, size uint64, digest string, maxBytes uint64) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, statErr := os.Lstat(versionDir); statErr == nil {
		return fmt.Errorf("%w: %s", ErrVersionExists, versionDir)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("inspect version directory %s: %w", versionDir, statErr)
	}
	if err := download.VerifyArtifact(ctx, src, size, digest); err != nil {
		return err
	}
	owned := &ownedTracker{}
	if err := os.Mkdir(versionDir, dirMode); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%w: %s", ErrVersionExists, versionDir)
		}
		return fmt.Errorf("create version directory %s: %w", versionDir, err)
	}
	if err := owned.record(versionDir, true, nil); err != nil {
		return err
	}
	if err := os.Chmod(versionDir, dirMode); err != nil {
		return fmt.Errorf("chmod version directory %s: %w", versionDir, err)
	}
	defer func() {
		if err != nil {
			if rbErr := owned.rollback(); rbErr != nil {
				err = errors.Join(err, rbErr)
			}
		}
	}()
	if err = extract(ctx, versionDir, owned, src, size, maxBytes); err != nil {
		return err
	}
	if err = syncDir(versionDir); err != nil {
		return err
	}
	return syncDir(root)
}

// committedExecutable confirms the installed executable is present as a
// private regular file with content before its path is returned.
func committedExecutable(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("installed executable is missing: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("installed executable %s is not a regular file", path)
	}
	if perm := info.Mode().Perm(); perm != execMode {
		return fmt.Errorf("installed executable %s permissions %o are not private", path, perm)
	}
	if info.Size() == 0 {
		return fmt.Errorf("installed executable %s is empty", path)
	}
	return nil
}
