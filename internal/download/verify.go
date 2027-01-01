package download

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
)

// verifyChunkSize bounds the memory used while streaming an artifact hash.
const verifyChunkSize = 256 * 1024

// errArtifactChanged reports that the artifact's length changed while it was
// being verified, so a matching digest cannot certify the final contents.
var errArtifactChanged = errors.New("artifact changed during verification")

// VerifyArtifact verifies the artifact held by file against the trusted pins
// expectedSize and expectedSHA256 supplied by the installer. It streams the
// file from byte zero through the same handle, with bounded memory, using
// offset-independent reads so the handle's shared read offset is never
// moved, without reopening it by name, closing it, or leaving its contents
// changed. expectedSize must be positive and equal to the file length, and
// expectedSHA256 must be exactly 64 hexadecimal characters in either case.
// After hashing, the same handle is statted again and any length change is
// rejected, and the context is checked before success is returned. A
// cancelled context is reported so errors.Is(err, context.Canceled) holds.
func VerifyArtifact(ctx context.Context, file *os.File, expectedSize uint64, expectedSHA256 string) error {
	if ctx == nil {
		return errors.New("context is required")
	}
	if file == nil {
		return errors.New("artifact file is required")
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	expected, err := decodeSHA256Pin(expectedSHA256)
	if err != nil {
		return err
	}
	if expectedSize == 0 {
		return errors.New("expected size must be positive")
	}
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("inspect artifact: %w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("artifact must be a regular file")
	}
	if uint64(info.Size()) != expectedSize {
		return fmt.Errorf("artifact size %d does not match expected size %d", info.Size(), expectedSize)
	}
	digest, err := hashArtifact(ctx, file, expectedSize)
	if err != nil {
		return err
	}
	info, err = file.Stat()
	if err != nil {
		return fmt.Errorf("inspect artifact: %w", err)
	}
	if uint64(info.Size()) != expectedSize {
		return fmt.Errorf("%w: size is now %d, expected %d", errArtifactChanged, info.Size(), expectedSize)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if !bytes.Equal(digest, expected) {
		return errors.New("artifact SHA-256 does not match expected digest")
	}
	return nil
}

func decodeSHA256Pin(pin string) ([]byte, error) {
	if len(pin) != sha256.Size*2 {
		return nil, fmt.Errorf("SHA-256 pin must be exactly %d hexadecimal characters, got %d", sha256.Size*2, len(pin))
	}
	digest, err := hex.DecodeString(pin)
	if err != nil || len(digest) != sha256.Size {
		return nil, fmt.Errorf("SHA-256 pin %q must contain only hexadecimal characters", pin)
	}
	return digest, nil
}

func hashArtifact(ctx context.Context, file *os.File, expectedSize uint64) ([]byte, error) {
	hasher := sha256.New()
	section := io.NewSectionReader(file, 0, int64(expectedSize))
	buffer := make([]byte, verifyChunkSize)
	read := uint64(0)
	for read < expectedSize {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		remaining := int64(expectedSize - read)
		if remaining > verifyChunkSize {
			remaining = verifyChunkSize
		}
		count, err := io.ReadFull(section, buffer[:remaining])
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil, fmt.Errorf("artifact is shorter than expected size %d (read %d bytes)", expectedSize, read)
			}
			return nil, fmt.Errorf("read artifact: %w", err)
		}
		hasher.Write(buffer[:count])
		read += uint64(count)
	}
	return hasher.Sum(nil), nil
}
