package staging_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/master-bogdan/local-ai-lab/internal/inventory"
	"github.com/master-bogdan/local-ai-lab/internal/staging"
	"github.com/master-bogdan/local-ai-lab/internal/state"
)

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

func deterministicContent(seed byte, length int) []byte {
	content := make([]byte, length)
	for i := range content {
		content[i] = seed + byte(i%29)
	}
	return content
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

func artifactPath(storeDir, pin string) string {
	return filepath.Join(storeDir, "ollama-"+pin+".artifact")
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read directory %s: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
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

// scriptedContext cancels itself on a counted Err() check so tests can
// interrupt streaming deterministically without sleeps or goroutine races.
type scriptedContext struct {
	base     context.Context
	cancel   context.CancelFunc
	seen     int
	cancelAt int
}

func newScriptedContext(cancelAt int) *scriptedContext {
	base, cancel := context.WithCancel(context.Background())
	return &scriptedContext{base: base, cancel: cancel, cancelAt: cancelAt}
}

func (c *scriptedContext) Deadline() (time.Time, bool) { return c.base.Deadline() }
func (c *scriptedContext) Done() <-chan struct{}       { return c.base.Done() }
func (c *scriptedContext) Value(key any) any           { return c.base.Value(key) }

func (c *scriptedContext) Err() error {
	c.seen++
	if c.cancelAt > 0 && c.seen >= c.cancelAt {
		c.cancel()
	}
	return c.base.Err()
}

func TestStageSuccessPublishesVerifiedArtifactAndCommits(t *testing.T) {
	store, storeDir := openStore(t)
	sourceDir := t.TempDir()
	content := deterministicContent(byte('a'), 700_000)
	pin := digestHex(t, content)
	src := writeSource(t, sourceDir, "archive", content)

	// Leave the caller handle at a non-zero offset; staging must not move it.
	primed, err := io.ReadAll(io.LimitReader(src, 3))
	if err != nil || len(primed) != 3 {
		t.Fatalf("prime source offset: %v", err)
	}

	approval := newApproval(t, store)
	got, err := staging.Stage(context.Background(), store, approval, src, uint64(len(content)), pin)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	want := artifactPath(storeDir, pin)
	if got != want {
		t.Fatalf("stage path = %q, want %q", got, want)
	}
	info := requireFile(t, want, content)
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("artifact permissions = %o, want 0600", perm)
	}

	// The caller handle keeps its offset, contents, and readability.
	next, err := io.ReadAll(io.LimitReader(src, 3))
	if err != nil || !bytes.Equal(next, content[3:6]) {
		t.Fatalf("source handle after stage = %q (err %v), want %q", next, err, content[3:6])
	}
	if rest, err := os.ReadFile(filepath.Join(sourceDir, "archive")); err != nil || !bytes.Equal(rest, content) {
		t.Fatalf("source contents changed: %v", err)
	}

	revision, err := store.CurrentRevision()
	if err != nil || revision != 1 {
		t.Fatalf("revision = %d (err %v), want 1", revision, err)
	}
	journal, err := store.LoadJournal()
	if err != nil || !journal.Completed {
		t.Fatalf("journal completed = %v (err %v)", journal.Completed, err)
	}
	if len(journal.Steps) != 1 {
		t.Fatalf("journal steps = %d, want 1", len(journal.Steps))
	}
	step := journal.Steps[0]
	if step.Status != state.StepCompleted || step.Path != want || step.Ownership != inventory.OwnershipManaged || step.CreatedArtifact == "" {
		t.Fatalf("journal step = %+v", step)
	}
	stored, err := store.LoadState()
	if err != nil {
		t.Fatalf("load state: %v", err)
	}
	if len(stored.CommittedOperations) != 1 || stored.CommittedOperations[0] != approval.OperationID {
		t.Fatalf("committed operations = %v, want %q", stored.CommittedOperations, approval.OperationID)
	}
	component, ok := stored.Components[step.ID]
	if !ok || component.Path != want || component.Ownership != inventory.OwnershipManaged {
		t.Fatalf("component = %+v (present %v)", component, ok)
	}
	wantNames := []string{"journal.json", "ollama-" + pin + ".artifact", "operation.lock", "state.json"}
	sort.Strings(wantNames)
	if names := dirNames(t, storeDir); strings.Join(names, ",") != strings.Join(wantNames, ",") {
		t.Fatalf("store entries = %v, want %v", names, wantNames)
	}
}

func TestStageCorruptBytesFailThenRetrySucceedsAfterReopen(t *testing.T) {
	store, storeDir := openStore(t)
	sourceDir := t.TempDir()
	good := deterministicContent(byte('g'), 300_000)
	pin := digestHex(t, good)
	bad := deterministicContent(byte('b'), 300_000)
	srcGood := writeSource(t, sourceDir, "good", good)
	srcBad := writeSource(t, sourceDir, "bad", bad)

	approval := newApproval(t, store)
	if _, err := staging.Stage(context.Background(), store, approval, srcBad, uint64(len(bad)), pin); err == nil {
		t.Fatal("stage accepted corrupt bytes")
	}
	requireAbsent(t, artifactPath(storeDir, pin))
	journal, err := store.LoadJournal()
	if err != nil || len(journal.Steps) != 1 || journal.Steps[0].Status != state.StepFailed {
		t.Fatalf("journal after failure = %+v (err %v)", journal, err)
	}
	requireNotCommitted(t, store)

	// Same valid approval and pins, corrected source, reopened store.
	reopened, err := state.Open(storeDir)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	got, err := staging.Stage(context.Background(), reopened, approval, srcGood, uint64(len(good)), pin)
	if err != nil {
		t.Fatalf("retry stage: %v", err)
	}
	requireFile(t, got, good)
	revision, err := reopened.CurrentRevision()
	if err != nil || revision != 1 {
		t.Fatalf("revision = %d (err %v), want 1", revision, err)
	}
	retryJournal, err := reopened.LoadJournal()
	if err != nil || !retryJournal.Completed {
		t.Fatalf("retry journal completed = %v (err %v)", retryJournal.Completed, err)
	}
}

func TestStageRejectsInvalidPins(t *testing.T) {
	store, storeDir := openStore(t)
	sourceDir := t.TempDir()
	content := deterministicContent('p', 4096)
	pin := digestHex(t, content)
	src := writeSource(t, sourceDir, "archive", content)

	cases := []struct {
		name string
		size uint64
		pin  string
	}{
		{name: "zero size", size: 0, pin: pin},
		{name: "size shorter than source", size: uint64(len(content)) - 1, pin: pin},
		{name: "size longer than source", size: uint64(len(content)) + 1, pin: pin},
		{name: "pin too short", size: uint64(len(content)), pin: pin[:63]},
		{name: "pin too long", size: uint64(len(content)), pin: pin + "0"},
		{name: "pin non-hex", size: uint64(len(content)), pin: "z" + pin[1:]},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			approval := newApproval(t, store)
			if _, err := staging.Stage(context.Background(), store, approval, src, tc.size, tc.pin); !errors.Is(err, staging.ErrInvalidPin) {
				t.Fatalf("stage error = %v, want ErrInvalidPin", err)
			}
			requireAbsent(t, artifactPath(storeDir, pin))
		})
	}
	requireAbsent(t, filepath.Join(storeDir, "journal.json"))
}

func TestStageCancellationHonoredBeforeAndDuringStreaming(t *testing.T) {
	store, storeDir := openStore(t)
	sourceDir := t.TempDir()
	content := deterministicContent('c', 600_000)
	pin := digestHex(t, content)
	src := writeSource(t, sourceDir, "archive", content)
	approval := newApproval(t, store)
	artifact := artifactPath(storeDir, pin)

	t.Run("before streaming", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := staging.Stage(ctx, store, approval, src, uint64(len(content)), pin); !errors.Is(err, context.Canceled) {
			t.Fatalf("stage error = %v, want context.Canceled", err)
		}
		requireAbsent(t, artifact)
		requireAbsent(t, filepath.Join(storeDir, "journal.json"))
	})

	t.Run("during streaming", func(t *testing.T) {
		// The 4th Err() check fires after exactly one 256 KiB chunk was
		// staged: a deterministic mid-stream interruption.
		ctx := newScriptedContext(4)
		if _, err := staging.Stage(ctx, store, approval, src, uint64(len(content)), pin); !errors.Is(err, context.Canceled) {
			t.Fatalf("stage error = %v, want context.Canceled", err)
		}
		requireAbsent(t, artifact)
		for _, name := range dirNames(t, storeDir) {
			if strings.Contains(name, ".artifact.tmp-") {
				t.Fatalf("temporary file %s was not cleaned up", name)
			}
		}
		journal, err := store.LoadJournal()
		if err != nil || len(journal.Steps) != 1 || journal.Steps[0].Status != state.StepFailed {
			t.Fatalf("journal = %+v (err %v), want one failed step", journal, err)
		}

		// Interruption before publication retries with the same valid
		// approval after reopening the store.
		reopened, err := state.Open(storeDir)
		if err != nil {
			t.Fatalf("reopen store: %v", err)
		}
		got, err := staging.Stage(context.Background(), reopened, approval, src, uint64(len(content)), pin)
		if err != nil {
			t.Fatalf("retry stage: %v", err)
		}
		requireFile(t, got, content)
		if revision, err := reopened.CurrentRevision(); err != nil || revision != 1 {
			t.Fatalf("revision = %d (err %v), want 1", revision, err)
		}
	})
}

func TestStageNeverAdoptsOrOverwritesExistingDestination(t *testing.T) {
	sourceDir := t.TempDir()
	content := deterministicContent('d', 128_000)
	pin := digestHex(t, content)
	src := writeSource(t, sourceDir, "archive", content)

	t.Run("different bytes", func(t *testing.T) {
		store, storeDir := openStore(t)
		artifact := artifactPath(storeDir, pin)
		intruder := deterministicContent('x', 128_000)
		if err := os.WriteFile(artifact, intruder, 0o600); err != nil {
			t.Fatalf("seed destination: %v", err)
		}
		original, err := os.Lstat(artifact)
		if err != nil {
			t.Fatalf("stat destination: %v", err)
		}
		approval := newApproval(t, store)
		if _, err := staging.Stage(context.Background(), store, approval, src, uint64(len(content)), pin); !errors.Is(err, staging.ErrDestinationExists) {
			t.Fatalf("stage error = %v, want ErrDestinationExists", err)
		}
		after, err := os.Lstat(artifact)
		if err != nil {
			t.Fatalf("destination disappeared: %v", err)
		}
		if !os.SameFile(original, after) {
			t.Fatal("destination was replaced")
		}
		if got, err := os.ReadFile(artifact); err != nil || !bytes.Equal(got, intruder) {
			t.Fatalf("destination contents changed: %v", err)
		}
		requireNotCommitted(t, store)
	})

	t.Run("matching bytes", func(t *testing.T) {
		store, storeDir := openStore(t)
		artifact := artifactPath(storeDir, pin)
		if err := os.WriteFile(artifact, content, 0o600); err != nil {
			t.Fatalf("seed destination: %v", err)
		}
		original, err := os.Lstat(artifact)
		if err != nil {
			t.Fatalf("stat destination: %v", err)
		}
		approval := newApproval(t, store)
		if _, err := staging.Stage(context.Background(), store, approval, src, uint64(len(content)), pin); !errors.Is(err, staging.ErrDestinationExists) {
			t.Fatalf("stage error = %v, want ErrDestinationExists", err)
		}
		after, err := os.Lstat(artifact)
		if err != nil || !os.SameFile(original, after) {
			t.Fatalf("matching destination was adopted or replaced: %v", err)
		}
		requireNotCommitted(t, store)
	})

	t.Run("dangling symlink", func(t *testing.T) {
		store, storeDir := openStore(t)
		artifact := artifactPath(storeDir, pin)
		target := filepath.Join(t.TempDir(), "missing-target")
		if err := os.Symlink(target, artifact); err != nil {
			t.Fatalf("seed destination symlink: %v", err)
		}
		approval := newApproval(t, store)
		if _, err := staging.Stage(context.Background(), store, approval, src, uint64(len(content)), pin); !errors.Is(err, staging.ErrDestinationExists) {
			t.Fatalf("stage error = %v, want ErrDestinationExists", err)
		}
		after, err := os.Lstat(artifact)
		if err != nil || after.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("dangling symlink was removed or replaced: %v", err)
		}
		if linked, err := os.Readlink(artifact); err != nil || linked != target {
			t.Fatalf("symlink target = %q (err %v), want %q", linked, err, target)
		}
		requireNotCommitted(t, store)
	})
}

func TestStageRejectsSymlinkStoreRoot(t *testing.T) {
	base := t.TempDir()
	storeDir := filepath.Join(base, "store")
	store, err := state.Open(storeDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	real := filepath.Join(base, "store-real")
	if err := os.Rename(storeDir, real); err != nil {
		t.Fatalf("rename store directory: %v", err)
	}
	if err := os.Symlink(real, storeDir); err != nil {
		t.Fatalf("symlink store root: %v", err)
	}
	content := deterministicContent('y', 16_000)
	pin := digestHex(t, content)
	src := writeSource(t, t.TempDir(), "archive", content)
	approval := newApproval(t, store)
	if _, err := staging.Stage(context.Background(), store, approval, src, uint64(len(content)), pin); !errors.Is(err, staging.ErrInvalidStore) {
		t.Fatalf("stage error = %v, want ErrInvalidStore", err)
	}
	if names := dirNames(t, real); len(names) != 0 {
		t.Fatalf("store root was written: %v", names)
	}
}

func TestStageRejectsNonPrivateStorePermissions(t *testing.T) {
	for _, perm := range []os.FileMode{0o600, 0o755, 0o777} {
		t.Run(perm.String(), func(t *testing.T) {
			store, _ := openStore(t)
			// Approve before the permissions change so the store stays readable.
			content := deterministicContent('n', 8_000)
			pin := digestHex(t, content)
			src := writeSource(t, t.TempDir(), "archive", content)
			approval := newApproval(t, store)
			if err := os.Chmod(store.Dir(), perm); err != nil {
				t.Fatalf("chmod store: %v", err)
			}
			if _, err := staging.Stage(context.Background(), store, approval, src, uint64(len(content)), pin); !errors.Is(err, staging.ErrInvalidStore) {
				t.Fatalf("stage error = %v, want ErrInvalidStore", err)
			}
			// Restore traversal so the assertion can see inside the directory.
			if err := os.Chmod(store.Dir(), 0o700); err != nil {
				t.Fatalf("restore store permissions: %v", err)
			}
			requireAbsent(t, filepath.Join(store.Dir(), "journal.json"))
		})
	}
}

func TestStageRejectsStaleApprovals(t *testing.T) {
	t.Run("old revision", func(t *testing.T) {
		store, storeDir := openStore(t)
		content := deterministicContent('r', 4096)
		pin := digestHex(t, content)
		src := writeSource(t, t.TempDir(), "archive", content)
		stale := newApproval(t, store)
		commitDummyOperation(t, store)
		if _, err := staging.Stage(context.Background(), store, stale, src, uint64(len(content)), pin); !errors.Is(err, state.ErrStaleApproval) {
			t.Fatalf("stage error = %v, want ErrStaleApproval", err)
		}
		requireAbsent(t, artifactPath(storeDir, pin))
	})

	t.Run("expired", func(t *testing.T) {
		store, storeDir := openStore(t)
		content := deterministicContent('e', 4096)
		pin := digestHex(t, content)
		src := writeSource(t, t.TempDir(), "archive", content)
		revision, err := store.CurrentRevision()
		if err != nil {
			t.Fatalf("current revision: %v", err)
		}
		expired, err := store.Approve(revision, 100*time.Millisecond)
		if err != nil {
			t.Fatalf("approve: %v", err)
		}
		time.Sleep(250 * time.Millisecond)
		if _, err := staging.Stage(context.Background(), store, expired, src, uint64(len(content)), pin); !errors.Is(err, state.ErrExpiredApproval) {
			t.Fatalf("stage error = %v, want ErrExpiredApproval", err)
		}
		requireAbsent(t, artifactPath(storeDir, pin))
	})

	t.Run("already committed", func(t *testing.T) {
		store, storeDir := openStore(t)
		content := deterministicContent('m', 8_000)
		pin := digestHex(t, content)
		src := writeSource(t, t.TempDir(), "archive", content)
		approval := newApproval(t, store)
		if _, err := staging.Stage(context.Background(), store, approval, src, uint64(len(content)), pin); err != nil {
			t.Fatalf("stage: %v", err)
		}
		if _, err := staging.Stage(context.Background(), store, approval, src, uint64(len(content)), pin); !errors.Is(err, state.ErrStaleApproval) {
			t.Fatalf("reuse error = %v, want ErrStaleApproval", err)
		}
		requireFile(t, artifactPath(storeDir, pin), content)
	})
}

func TestStagePreservesUnrelatedDataAndRemovesOnlyOwnTemporary(t *testing.T) {
	store, storeDir := openStore(t)
	good := deterministicContent('u', 100_000)
	pin := digestHex(t, good)
	other := deterministicContent('o', 10_000)
	otherPath := filepath.Join(storeDir, "unrelated.bin")
	if err := os.WriteFile(otherPath, other, 0o600); err != nil {
		t.Fatalf("seed unrelated data: %v", err)
	}
	foreign := "ollama-" + pin + ".artifact.tmp-foreign"
	if err := os.WriteFile(filepath.Join(storeDir, foreign), []byte("foreign leftover"), 0o600); err != nil {
		t.Fatalf("seed foreign temporary: %v", err)
	}
	wrong := deterministicContent('w', 100_000)
	src := writeSource(t, t.TempDir(), "archive", wrong)
	approval := newApproval(t, store)
	if _, err := staging.Stage(context.Background(), store, approval, src, uint64(len(good)), pin); err == nil {
		t.Fatal("stage accepted mismatching bytes")
	}
	if got, err := os.ReadFile(otherPath); err != nil || !bytes.Equal(got, other) {
		t.Fatalf("unrelated data changed: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(storeDir, foreign)); err != nil || string(got) != "foreign leftover" {
		t.Fatalf("foreign temporary was removed: %v", err)
	}
	requireAbsent(t, artifactPath(storeDir, pin))
	wantNames := []string{foreign, "journal.json", "operation.lock", "unrelated.bin"}
	sort.Strings(wantNames)
	if names := dirNames(t, storeDir); strings.Join(names, ",") != strings.Join(wantNames, ",") {
		t.Fatalf("store entries = %v, want %v", names, wantNames)
	}
}

func TestStageRejectsInvalidInputs(t *testing.T) {
	content := deterministicContent('i', 2048)
	pin := digestHex(t, content)

	t.Run("nil store", func(t *testing.T) {
		src := writeSource(t, t.TempDir(), "archive", content)
		if _, err := staging.Stage(context.Background(), nil, state.Approval{}, src, uint64(len(content)), pin); err == nil {
			t.Fatal("stage accepted a nil store")
		}
	})

	t.Run("nil source", func(t *testing.T) {
		store, _ := openStore(t)
		approval := newApproval(t, store)
		if _, err := staging.Stage(context.Background(), store, approval, nil, uint64(len(content)), pin); err == nil {
			t.Fatal("stage accepted a nil source")
		}
	})

	t.Run("relative store", func(t *testing.T) {
		t.Chdir(t.TempDir())
		store, err := state.Open("relative-store")
		if err != nil {
			t.Fatalf("open relative store: %v", err)
		}
		src := writeSource(t, t.TempDir(), "archive", content)
		approval := newApproval(t, store)
		if _, err := staging.Stage(context.Background(), store, approval, src, uint64(len(content)), pin); !errors.Is(err, staging.ErrInvalidStore) {
			t.Fatalf("stage error = %v, want ErrInvalidStore", err)
		}
	})
}

func TestStageNormalizesUppercasePinToLowercaseArtifactName(t *testing.T) {
	store, storeDir := openStore(t)
	content := deterministicContent('k', 64_000)
	lower := digestHex(t, content)
	upper := strings.ToUpper(lower)
	src := writeSource(t, t.TempDir(), "archive", content)
	approval := newApproval(t, store)
	got, err := staging.Stage(context.Background(), store, approval, src, uint64(len(content)), upper)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if want := artifactPath(storeDir, lower); got != want {
		t.Fatalf("stage path = %q, want %q", got, want)
	}
	requireFile(t, got, content)
	requireAbsent(t, artifactPath(storeDir, upper))
}

func TestStageRetryRejectsDifferentSizeOrDigestBinding(t *testing.T) {
	store, storeDir := openStore(t)
	sourceDir := t.TempDir()
	first := deterministicContent('f', 64_000)
	second := deterministicContent('s', 96_000)
	pinFirst := digestHex(t, first)
	pinSecond := digestHex(t, second)
	srcFirst := writeSource(t, sourceDir, "first", first)
	srcSecond := writeSource(t, sourceDir, "second", second)
	approval := newApproval(t, store)

	// Fail the operation once so a same-approval retry is in flight.
	if _, err := staging.Stage(context.Background(), store, approval, srcFirst, uint64(len(first)), strings.Repeat("0", 64)); err == nil {
		t.Fatal("stage accepted a wrong digest")
	}
	if _, err := staging.Stage(context.Background(), store, approval, srcFirst, uint64(len(first)), pinSecond); !errors.Is(err, state.ErrJournalMismatch) {
		t.Fatalf("retry with different digest error = %v, want ErrJournalMismatch", err)
	}
	if _, err := staging.Stage(context.Background(), store, approval, srcSecond, uint64(len(second)), pinSecond); !errors.Is(err, state.ErrJournalMismatch) {
		t.Fatalf("retry with different size error = %v, want ErrJournalMismatch", err)
	}
	requireAbsent(t, artifactPath(storeDir, pinFirst))
	requireAbsent(t, artifactPath(storeDir, pinSecond))
	requireNotCommitted(t, store)
}

// observedContext invokes observe on every Err() check, so tests can
// install a deterministic filesystem mutation at a counted point of a
// staging run without sleeps or extra goroutines.
type observedContext struct {
	observe func()
}

func (c observedContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c observedContext) Done() <-chan struct{}       { return nil }
func (c observedContext) Value(key any) any           { return nil }

func (c observedContext) Err() error {
	c.observe()
	return nil
}

// stagedTemporaryName returns the staged temporary entry under the store
// root matching prefix, or an empty string while none exists yet.
func stagedTemporaryName(t *testing.T, storeDir, prefix string) string {
	t.Helper()
	entries, err := os.ReadDir(storeDir)
	if err != nil {
		t.Fatalf("read store directory: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) {
			return filepath.Join(storeDir, entry.Name())
		}
	}
	return ""
}

// swapTemporary renames the staged temporary away and plants different
// bytes of the same length at the same name, once, on the first Err()
// check where the temporary exists.
type swapTemporary struct {
	storeDir    string
	prefix      string
	replacement []byte
	name        string
	swapped     string
	acted       bool
}

func (s *swapTemporary) observe(t *testing.T) {
	if s.acted {
		return
	}
	name := stagedTemporaryName(t, s.storeDir, s.prefix)
	if name == "" {
		return
	}
	swapped := name + ".swapped"
	if err := os.Rename(name, swapped); err != nil {
		t.Fatalf("rename staged temporary away: %v", err)
	}
	if err := os.WriteFile(name, s.replacement, 0o600); err != nil {
		t.Fatalf("plant replacement at temporary name: %v", err)
	}
	s.acted = true
	s.name = name
	s.swapped = swapped
}

// growSource appends one byte to the source file, once, on the first Err()
// check where the staged temporary exists, so the source grows during the
// copy.
type growSource struct {
	storeDir string
	prefix   string
	path     string
	acted    bool
}

func (g *growSource) observe(t *testing.T) {
	if g.acted {
		return
	}
	if stagedTemporaryName(t, g.storeDir, g.prefix) == "" {
		return
	}
	handle, err := os.OpenFile(g.path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open source fixture for growth: %v", err)
	}
	defer handle.Close()
	if _, err := handle.Write([]byte{0x01}); err != nil {
		t.Fatalf("grow source fixture: %v", err)
	}
	g.acted = true
}

func TestStageRefusesToLinkReplacedStagedTemporary(t *testing.T) {
	store, storeDir := openStore(t)
	content := deterministicContent('t', 96_000)
	pin := digestHex(t, content)
	replacement := deterministicContent('r', len(content))
	src := writeSource(t, t.TempDir(), "archive", content)
	approval := newApproval(t, store)

	observer := &swapTemporary{storeDir: storeDir, prefix: "ollama-" + pin + ".artifact.tmp-", replacement: replacement}
	if _, err := staging.Stage(observedContext{observe: func() { observer.observe(t) }}, store, approval, src, uint64(len(content)), pin); err == nil {
		t.Fatal("stage linked a replacement of the staged temporary")
	}
	if observer.name == "" {
		t.Fatal("observer never saw the staged temporary")
	}
	requireNotCommitted(t, store)
	requireAbsent(t, artifactPath(storeDir, pin))
	if got, err := os.ReadFile(observer.name); err != nil || !bytes.Equal(got, replacement) {
		t.Fatalf("replacement at %s was removed or modified: %v", observer.name, err)
	}
	if got, err := os.ReadFile(observer.swapped); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("original staged bytes at %s were lost: %v", observer.swapped, err)
	}
}

func TestStageRejectsSourceGrownDuringCopy(t *testing.T) {
	store, storeDir := openStore(t)
	content := deterministicContent('w', 96_000)
	pin := digestHex(t, content)
	sourceDir := t.TempDir()
	srcPath := filepath.Join(sourceDir, "archive")
	if err := os.WriteFile(srcPath, content, 0o600); err != nil {
		t.Fatalf("write source fixture: %v", err)
	}
	src, err := os.Open(srcPath)
	if err != nil {
		t.Fatalf("open source fixture: %v", err)
	}
	t.Cleanup(func() { _ = src.Close() })
	approval := newApproval(t, store)

	observer := &growSource{storeDir: storeDir, prefix: "ollama-" + pin + ".artifact.tmp-", path: srcPath}
	if _, err := staging.Stage(observedContext{observe: func() { observer.observe(t) }}, store, approval, src, uint64(len(content)), pin); err == nil {
		t.Fatal("stage accepted a source that grew during the copy")
	}
	requireNotCommitted(t, store)
	requireAbsent(t, artifactPath(storeDir, pin))
	for _, name := range dirNames(t, storeDir) {
		if strings.Contains(name, ".artifact.tmp-") {
			t.Fatalf("temporary file %s was not cleaned up", name)
		}
	}
	got, err := os.ReadFile(srcPath)
	if err != nil || len(got) != len(content)+1 {
		t.Fatalf("source fixture length = %d (err %v), want %d", len(got), err, len(content)+1)
	}
}

func TestStageRejectsNoncanonicalStoreRootAliases(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatalf("create private store: %v", err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(real, alias); err != nil {
		t.Fatalf("symlink store root: %v", err)
	}
	content := deterministicContent('z', 16_000)
	pin := digestHex(t, content)

	for _, root := range []string{alias + "/", alias + "//", alias + "/.", real + "/"} {
		t.Run(root, func(t *testing.T) {
			store, err := state.Open(root)
			if err != nil {
				t.Fatalf("open store: %v", err)
			}
			src := writeSource(t, t.TempDir(), "archive", content)
			approval := newApproval(t, store)
			if _, err := staging.Stage(context.Background(), store, approval, src, uint64(len(content)), pin); !errors.Is(err, staging.ErrInvalidStore) {
				t.Fatalf("stage error = %v, want ErrInvalidStore", err)
			}
			if names := dirNames(t, real); len(names) != 0 {
				t.Fatalf("store root was written through alias %q: %v", root, names)
			}
		})
	}
}
