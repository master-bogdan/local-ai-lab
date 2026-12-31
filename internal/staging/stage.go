// Package staging stages a trusted native Ollama archive into a private
// state store before extraction. Staging copies the archive from byte zero
// with bounded memory into a fresh private 0600 temporary file inside the
// store, verifies the staged bytes against trusted size and SHA-256 pins,
// and publishes the verified bytes atomically without adopting or
// overwriting any pre-existing destination. Staging never extracts,
// executes, or starts anything, and a failed or interrupted copy can be
// retried with the same valid approval after reopening the store.
package staging

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"

	"github.com/master-bogdan/local-ai-lab/internal/download"
	"github.com/master-bogdan/local-ai-lab/internal/inventory"
	"github.com/master-bogdan/local-ai-lab/internal/state"
)

// Sentinel errors for staging failures. Approval, journal, and busy
// conditions surface as the state package sentinels through Store.Run.
var (
	// ErrInvalidStore reports that the store root is not an absolute
	// private (0700) directory or that it is a symlink.
	ErrInvalidStore = errors.New("store root must be an absolute private (0700) directory that is not a symlink")
	// ErrInvalidSource reports that the caller-supplied source is not a
	// readable regular file.
	ErrInvalidSource = errors.New("source must be an open regular file")
	// ErrInvalidPin reports a malformed size or SHA-256 pin, or a source
	// length that does not match the pinned size.
	ErrInvalidPin = errors.New("size and SHA-256 pins are invalid or do not match the source length")
	// ErrDestinationExists reports that something already occupies the
	// destination path; staging never adopts or overwrites it.
	ErrDestinationExists = errors.New("destination artifact already exists; refusing to adopt or overwrite it")
)

const (
	artifactPrefix = "ollama-"
	artifactSuffix = ".artifact"
	tempSuffix     = ".tmp-"
	// stageChunkSize bounds the memory used while streaming the archive.
	stageChunkSize = 256 * 1024
)

// Stage stages src into the store as ollama-<sha256>.artifact under one
// managed journal step that binds the size and digest for retries. src must
// be an open regular file whose full length equals size. On success it
// returns the absolute artifact path; otherwise it returns an empty path
// and an error, removing only its own temporary file and preserving every
// other file. Staging preserves the caller handle: it never seeks, closes,
// or modifies src.
func Stage(ctx context.Context, store *state.Store, approval state.Approval, src *os.File, size uint64, sha256Hex string) (string, error) {
	if ctx == nil {
		return "", errors.New("context is required")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if store == nil {
		return "", errors.New("store is required")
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
	destination := filepath.Join(root, artifactPrefix+digest+artifactSuffix)
	specs := []state.StepSpec{{
		ID:          fmt.Sprintf("stage-ollama-archive-sha256-%s-size-%d", digest, size),
		Description: fmt.Sprintf("stage native Ollama archive sha256=%s size=%d", digest, size),
		Ownership:   inventory.OwnershipManaged,
		Path:        destination,
	}}
	if _, err := store.Run(ctx, approval, specs, func(ctx context.Context, _ state.Step) error {
		return stageCopy(ctx, root, destination, src, size, digest)
	}); err != nil {
		return "", err
	}
	if err := committedArtifact(destination, size); err != nil {
		return "", err
	}
	return destination, nil
}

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
// case and returns its canonical lowercase form, matching the destination
// file name and download.VerifyArtifact pin rules.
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

func stageCopy(ctx context.Context, root, destination string, src *os.File, size uint64, digest string) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := destinationFree(destination); err != nil {
		return err
	}
	temp, err := os.CreateTemp(root, artifactPrefix+digest+artifactSuffix+tempSuffix+"*")
	if err != nil {
		return fmt.Errorf("create staging temporary: %w", err)
	}
	tempIdentity, identityErr := temp.Stat()
	// The temporary handle stays open through publication: verification,
	// the pre-link identity check, and the post-link destination check all
	// compare against the file this call created, never against whatever
	// name now holds that path. On success the destination keeps the
	// verified bytes after only our own temporary name is removed.
	defer func() { discardTemp(temp, tempIdentity, identityErr) }()
	defer temp.Close()
	if _, err = copyPinned(ctx, src, temp, size); err != nil {
		return err
	}
	if err = temp.Sync(); err != nil {
		return fmt.Errorf("sync staged temporary: %w", err)
	}
	if err = download.VerifyArtifact(ctx, temp, size, digest); err != nil {
		return err
	}
	if err = sourcePinnedLength(src, size); err != nil {
		return err
	}
	if err = publish(temp, tempIdentity, identityErr, size, destination); err != nil {
		return err
	}
	if err = publishedArtifact(destination, tempIdentity, identityErr, size); err != nil {
		return err
	}
	return syncDir(root)
}

// sourcePinnedLength re-stats the caller source immediately before
// publication and requires it to still be a regular file of exactly the
// pinned length, so a source that grew or shrank while the copy ran is
// rejected even when the staged bytes verified.
func sourcePinnedLength(src *os.File, size uint64) error {
	info, err := src.Stat()
	if err != nil {
		return fmt.Errorf("inspect source before publication: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %v", ErrInvalidSource, info)
	}
	if uint64(info.Size()) != size {
		return fmt.Errorf("%w: source length %d no longer matches pinned size %d before publication", ErrInvalidPin, info.Size(), size)
	}
	return nil
}

// copyPinned copies exactly size bytes from src to dest, starting at byte
// zero, with bounded memory. It uses offset-independent reads (ReadAt), so
// the shared read offset of the caller handle is preserved, and checks the
// context before every chunk so cancellation is honored during streaming.
func copyPinned(ctx context.Context, src, dest *os.File, size uint64) (int64, error) {
	section := io.NewSectionReader(src, 0, int64(size))
	buffer := make([]byte, stageChunkSize)
	copied := int64(0)
	for copied < int64(size) {
		if err := ctx.Err(); err != nil {
			return copied, err
		}
		n, readErr := section.Read(buffer)
		if n > 0 {
			if _, writeErr := dest.Write(buffer[:n]); writeErr != nil {
				return copied, fmt.Errorf("write staged bytes: %w", writeErr)
			}
			copied += int64(n)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				readErr = io.ErrUnexpectedEOF
			}
			return copied, fmt.Errorf("read source: %w", readErr)
		}
	}
	return copied, nil
}

// destinationFree reports that destination is absent. Any existing entry,
// including a symlink, fails closed.
func destinationFree(destination string) error {
	_, err := os.Lstat(destination)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect destination %s: %w", destination, err)
	}
	return fmt.Errorf("%w: %s", ErrDestinationExists, destination)
}

// publish links the staged temporary to destination without creating or
// replacing anything. Immediately before linking it requires the temporary
// name to hold the exact file this call created and verified: the same
// identity as the open handle, a regular type, the exact private mode, and
// the pinned size. A temporary renamed away and replaced by foreign bytes
// therefore fails closed and is never linked, and os.Link still fails
// atomically when the destination already exists, so staging never adopts
// or overwrites an existing file, directory, or symlink.
func publish(temp *os.File, identity os.FileInfo, identityErr error, size uint64, destination string) error {
	if identityErr != nil {
		return fmt.Errorf("staging temporary identity is uncertain: %v", identityErr)
	}
	name := temp.Name()
	info, err := os.Lstat(name)
	if err != nil {
		return fmt.Errorf("inspect staging temporary %s before publication: %w", name, err)
	}
	if !os.SameFile(identity, info) {
		return fmt.Errorf("staging temporary %s was replaced before publication; refusing to publish it", name)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("staging temporary %s is not a regular file", name)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		return fmt.Errorf("staging temporary %s permissions %o are not private", name, perm)
	}
	if uint64(info.Size()) != size {
		return fmt.Errorf("staging temporary %s size %d does not match pinned size %d", name, info.Size(), size)
	}
	if err := destinationFree(destination); err != nil {
		return err
	}
	if err := os.Link(name, destination); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%w: %s", ErrDestinationExists, destination)
		}
		return fmt.Errorf("publish staged artifact: %w", err)
	}
	return nil
}

// discardTemp removes temp only while it is still the exact regular file
// this call created. Without a verified identity, or when the name now
// holds a replaced or foreign file, it preserves the file so a failure
// never deletes an unknown or swapped-in file.
func discardTemp(temp *os.File, identity os.FileInfo, identityErr error) {
	if identityErr != nil {
		return
	}
	name := temp.Name()
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(identity, info) {
		return
	}
	_ = os.Remove(name)
}

func syncDir(dir string) error {
	handle, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open store directory for sync: %w", err)
	}
	defer handle.Close()
	if err := handle.Sync(); err != nil {
		return fmt.Errorf("sync store directory: %w", err)
	}
	return nil
}

// publishedArtifact confirms the committed operation artifact is present as
// a regular file of the pinned length.
func committedArtifact(destination string, size uint64) error {
	info, err := os.Lstat(destination)
	if err != nil {
		return fmt.Errorf("staged artifact is missing after commit: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("staged artifact at %s is not a regular file", destination)
	}
	if uint64(info.Size()) != size {
		return fmt.Errorf("staged artifact size %d does not match pinned size %d", info.Size(), size)
	}
	return nil
}

// publishedArtifact confirms, before the action returns success, that the
// destination holds the exact file this call staged: the same identity as
// the open handle, a regular type, the exact private mode, and the pinned
// length.
func publishedArtifact(destination string, identity os.FileInfo, identityErr error, size uint64) error {
	if identityErr != nil {
		return fmt.Errorf("staged artifact identity is uncertain: %v", identityErr)
	}
	info, err := os.Lstat(destination)
	if err != nil {
		return fmt.Errorf("staged artifact is missing after publication: %w", err)
	}
	if !os.SameFile(identity, info) {
		return fmt.Errorf("staged artifact %s does not match the published temporary", destination)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("staged artifact %s is not a regular file", destination)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		return fmt.Errorf("staged artifact %s permissions %o are not private", destination, perm)
	}
	if uint64(info.Size()) != size {
		return fmt.Errorf("staged artifact size %d does not match pinned size %d", info.Size(), size)
	}
	return nil
}
