package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

type verifyFixture struct {
	file *os.File
	size uint64
	pin  string
	ctx  context.Context
}

func writeArtifact(t *testing.T, dir, name string, data []byte) *os.File {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file
}

func digestHex(t *testing.T, data []byte) string {
	t.Helper()
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// checkContext is a deterministic stand-in for a context that cancels while
// hashing: it counts calls to Err() (checks 1, 2, 3, ...), runs onCheck on
// the n-th check, and cancels from cancelAt onward (0 = never). This lets a
// test script cancellation mid-hash without sleeps or goroutine races.
type checkContext struct {
	base     context.Context
	cancel   context.CancelFunc
	calls    int
	cancelAt int
	onCheck  func(n int)
}

func newCheckContext(onCheck func(n int), cancelAt int) *checkContext {
	base, cancel := context.WithCancel(context.Background())
	return &checkContext{base: base, cancel: cancel, cancelAt: cancelAt, onCheck: onCheck}
}

func (c *checkContext) Cancel() { c.cancel() }

func (c *checkContext) Deadline() (time.Time, bool) { return c.base.Deadline() }

func (c *checkContext) Done() <-chan struct{} { return c.base.Done() }

func (c *checkContext) Value(key any) any { return c.base.Value(key) }

func (c *checkContext) Err() error {
	c.calls++
	if c.onCheck != nil {
		c.onCheck(c.calls)
	}
	if c.cancelAt > 0 && c.calls >= c.cancelAt {
		c.cancel()
	}
	return c.base.Err()
}

func TestVerifyArtifact(t *testing.T) {
	payload := []byte("offline native ollama artifact fixture")
	tampered := []byte("tampered artifact fixture")
	pin := digestHex(t, payload)

	tests := []struct {
		name    string
		prepare func(t *testing.T, dir string) verifyFixture
		wantErr bool
		errIs   error
		check   func(t *testing.T, file *os.File)
	}{
		{
			name: "valid artifact",
			prepare: func(t *testing.T, dir string) verifyFixture {
				return verifyFixture{file: writeArtifact(t, dir, "artifact", payload), size: uint64(len(payload)), pin: pin, ctx: context.Background()}
			},
		},
		{
			name: "uppercase pin",
			prepare: func(t *testing.T, dir string) verifyFixture {
				return verifyFixture{file: writeArtifact(t, dir, "artifact", payload), size: uint64(len(payload)), pin: strings.ToUpper(pin), ctx: context.Background()}
			},
		},
		{
			name: "altered content",
			prepare: func(t *testing.T, dir string) verifyFixture {
				return verifyFixture{file: writeArtifact(t, dir, "artifact", payload), size: uint64(len(payload)), pin: digestHex(t, tampered), ctx: context.Background()}
			},
			wantErr: true,
		},
		{
			name: "truncated file",
			prepare: func(t *testing.T, dir string) verifyFixture {
				return verifyFixture{file: writeArtifact(t, dir, "artifact", payload), size: uint64(len(payload) + 16), pin: pin, ctx: context.Background()}
			},
			wantErr: true,
		},
		{
			name: "excess bytes",
			prepare: func(t *testing.T, dir string) verifyFixture {
				return verifyFixture{file: writeArtifact(t, dir, "artifact", payload), size: uint64(len(payload) - 4), pin: pin, ctx: context.Background()}
			},
			wantErr: true,
		},
		{
			name: "nil file",
			prepare: func(t *testing.T, dir string) verifyFixture {
				return verifyFixture{size: uint64(len(payload)), pin: pin, ctx: context.Background()}
			},
			wantErr: true,
		},
		{
			name: "nil context",
			prepare: func(t *testing.T, dir string) verifyFixture {
				return verifyFixture{file: writeArtifact(t, dir, "artifact", payload), size: uint64(len(payload)), pin: pin}
			},
			wantErr: true,
		},
		{
			name: "zero expected size",
			prepare: func(t *testing.T, dir string) verifyFixture {
				return verifyFixture{file: writeArtifact(t, dir, "artifact", payload), size: 0, pin: pin, ctx: context.Background()}
			},
			wantErr: true,
		},
		{
			name: "empty pin",
			prepare: func(t *testing.T, dir string) verifyFixture {
				return verifyFixture{file: writeArtifact(t, dir, "artifact", payload), size: uint64(len(payload)), pin: "", ctx: context.Background()}
			},
			wantErr: true,
		},
		{
			name: "pin too short",
			prepare: func(t *testing.T, dir string) verifyFixture {
				return verifyFixture{file: writeArtifact(t, dir, "artifact", payload), size: uint64(len(payload)), pin: pin[:63], ctx: context.Background()}
			},
			wantErr: true,
		},
		{
			name: "pin too long",
			prepare: func(t *testing.T, dir string) verifyFixture {
				return verifyFixture{file: writeArtifact(t, dir, "artifact", payload), size: uint64(len(payload)), pin: pin + "0", ctx: context.Background()}
			},
			wantErr: true,
		},
		{
			name: "non-hex pin",
			prepare: func(t *testing.T, dir string) verifyFixture {
				return verifyFixture{file: writeArtifact(t, dir, "artifact", payload), size: uint64(len(payload)), pin: strings.Repeat("g", 64), ctx: context.Background()}
			},
			wantErr: true,
		},
		{
			name: "directory",
			prepare: func(t *testing.T, dir string) verifyFixture {
				file, err := os.Open(dir)
				if err != nil {
					t.Fatalf("open directory: %v", err)
				}
				t.Cleanup(func() { _ = file.Close() })
				return verifyFixture{file: file, size: uint64(len(payload)), pin: pin, ctx: context.Background()}
			},
			wantErr: true,
		},
		{
			name: "unreadable file",
			prepare: func(t *testing.T, dir string) verifyFixture {
				path := filepath.Join(dir, "artifact")
				if err := os.WriteFile(path, payload, 0o600); err != nil {
					t.Fatalf("write fixture: %v", err)
				}
				file, err := os.OpenFile(path, os.O_WRONLY, 0)
				if err != nil {
					t.Fatalf("open fixture: %v", err)
				}
				t.Cleanup(func() { _ = file.Close() })
				return verifyFixture{file: file, size: uint64(len(payload)), pin: pin, ctx: context.Background()}
			},
			wantErr: true,
			errIs:   syscall.EBADF,
		},
		{
			name: "closed file",
			prepare: func(t *testing.T, dir string) verifyFixture {
				file := writeArtifact(t, dir, "artifact", payload)
				if err := file.Close(); err != nil {
					t.Fatalf("close fixture: %v", err)
				}
				return verifyFixture{file: file, size: uint64(len(payload)), pin: pin, ctx: context.Background()}
			},
			wantErr: true,
		},
		{
			name: "cancelled context",
			prepare: func(t *testing.T, dir string) verifyFixture {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return verifyFixture{file: writeArtifact(t, dir, "artifact", payload), size: uint64(len(payload)), pin: pin, ctx: ctx}
			},
			wantErr: true,
			errIs:   context.Canceled,
		},
		{
			name: "offset preserved",
			prepare: func(t *testing.T, dir string) verifyFixture {
				file := writeArtifact(t, dir, "artifact", payload)
				if _, err := file.Seek(7, io.SeekStart); err != nil {
					t.Fatalf("seek fixture: %v", err)
				}
				return verifyFixture{file: file, size: uint64(len(payload)), pin: pin, ctx: context.Background()}
			},
			check: func(t *testing.T, file *os.File) {
				offset, err := file.Seek(0, io.SeekCurrent)
				if err != nil {
					t.Fatalf("seek after verify: %v", err)
				}
				if offset != 7 {
					t.Fatalf("offset after verify = %d, want 7", offset)
				}
				next := []byte{0}
				if _, err := file.Read(next); err != nil {
					t.Fatalf("read after verify: %v", err)
				}
				if next[0] != payload[7] {
					t.Fatalf("byte at offset 7 = %q, want %q", next[0], payload[7])
				}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			fixture := test.prepare(t, dir)
			err := VerifyArtifact(fixture.ctx, fixture.file, fixture.size, fixture.pin)
			if test.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
				if test.errIs != nil && !errors.Is(err, test.errIs) {
					t.Fatalf("error %v does not match %v", err, test.errIs)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if test.check != nil {
				test.check(t, fixture.file)
			}
		})
	}
}

func TestVerifyArtifactCanceledWhileReading(t *testing.T) {
	size := 2 * verifyChunkSize
	data := make([]byte, size)
	dir := t.TempDir()
	path := filepath.Join(dir, "artifact")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	t.Cleanup(func() { _ = file.Close() })
	pin := digestHex(t, data)

	// Checks arrive as 1 at entry, 2 before chunk 1, and 3 before chunk 2.
	// Cancelling on check 3 deterministically catches the hash mid-flight,
	// after chunk 1 is already hashed.
	ctx := newCheckContext(nil, 3)
	t.Cleanup(ctx.Cancel)
	err = VerifyArtifact(ctx, file, uint64(size), pin)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want errors.Is(err, context.Canceled)", err)
	}
	offset, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		t.Fatalf("seek after verify: %v", err)
	}
	if offset != 0 {
		t.Fatalf("offset after failed verify = %d, want 0", offset)
	}
}

func TestVerifyArtifactOffsetStableDuringHashing(t *testing.T) {
	size := 2 * verifyChunkSize
	data := make([]byte, size)
	dir := t.TempDir()
	path := filepath.Join(dir, "artifact")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	t.Cleanup(func() { _ = file.Close() })
	pin := digestHex(t, data)

	const callerOffset = 23
	if _, err := file.Seek(callerOffset, io.SeekStart); err != nil {
		t.Fatalf("seek fixture: %v", err)
	}

	// Record the shared offset on check 3, i.e. after chunk 1 is hashed and
	// before chunk 2. Hashing must use offset-independent reads so the
	// caller's offset is still visible mid-hash instead of a chunk boundary
	// such as verifyChunkSize.
	var offsetDuringHashing int64 = -1
	ctx := newCheckContext(func(n int) {
		if n == 3 {
			if off, err := file.Seek(0, io.SeekCurrent); err == nil {
				offsetDuringHashing = off
			}
		}
	}, 0)
	t.Cleanup(ctx.Cancel)
	if err := VerifyArtifact(ctx, file, uint64(size), pin); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if offsetDuringHashing != callerOffset {
		t.Fatalf("offset during hashing = %d, want %d", offsetDuringHashing, callerOffset)
	}
	offset, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		t.Fatalf("seek after verify: %v", err)
	}
	if offset != callerOffset {
		t.Fatalf("offset after verify = %d, want %d", offset, callerOffset)
	}
}

func TestVerifyArtifactRejectsGrowthDuringHashing(t *testing.T) {
	size := 2 * verifyChunkSize
	data := make([]byte, size)
	dir := t.TempDir()
	path := filepath.Join(dir, "artifact")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	t.Cleanup(func() { _ = file.Close() })
	writer, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatalf("open writer fixture: %v", err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	pin := digestHex(t, data)

	// Append one byte on check 3, past the hashed window, so the digest of
	// the first size bytes still matches the pin. Only the post-hash re-stat
	// of the same handle can catch the growth.
	ctx := newCheckContext(func(n int) {
		if n == 3 {
			if _, err := writer.Write([]byte{0xAA}); err != nil {
				t.Errorf("append fixture byte: %v", err)
			}
		}
	}, 0)
	t.Cleanup(ctx.Cancel)
	err = VerifyArtifact(ctx, file, uint64(size), pin)
	if err == nil {
		t.Fatal("expected an error when the artifact grew during hashing, got nil")
	}
	if !errors.Is(err, errArtifactChanged) {
		t.Fatalf("err = %v, want errors.Is(err, errArtifactChanged)", err)
	}
}

func TestVerifyArtifactChecksContextBeforeSuccess(t *testing.T) {
	payload := []byte("offline native ollama artifact fixture")
	dir := t.TempDir()
	file := writeArtifact(t, dir, "artifact", payload)
	pin := digestHex(t, payload)

	// A single-chunk file is hashed with exactly two context checks (entry,
	// first loop iteration). Cancelling on the third check means the hash
	// fully completes and only the pre-success check can observe the
	// cancellation.
	ctx := newCheckContext(nil, 3)
	t.Cleanup(ctx.Cancel)
	err := VerifyArtifact(ctx, file, uint64(len(payload)), pin)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want errors.Is(err, context.Canceled)", err)
	}
}
