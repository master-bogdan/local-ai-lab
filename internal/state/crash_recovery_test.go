package state_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/master-bogdan/local-ai-lab/internal/inventory"
	"github.com/master-bogdan/local-ai-lab/internal/state"
)

var errCrashStop = errors.New("injected interruption")

func crashRecoveryStore(t *testing.T) (*state.Store, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return store, filepath.Join(dir, "artifact")
}

func crashRecoverySpecs(artifact string) []state.StepSpec {
	return []state.StepSpec{
		{ID: "copy", Ownership: inventory.OwnershipManaged, Path: artifact},
		{ID: "next", Ownership: inventory.OwnershipExternal},
	}
}

// interruptCrashRun runs an operation whose first step creates the artifact
// and whose second step fails, leaving a journal that records the artifact
// as a completed step's created artifact.
func interruptCrashRun(t *testing.T, store *state.Store, approval state.Approval, specs []state.StepSpec, artifact string) {
	t.Helper()
	_, err := store.Run(context.Background(), approval, specs, func(_ context.Context, step state.Step) error {
		if step.ID == "copy" {
			return os.WriteFile(artifact, []byte("lab"), 0o600)
		}
		return errCrashStop
	})
	if !errors.Is(err, errCrashStop) {
		t.Fatalf("interrupted run error = %v", err)
	}
}

// TestCrashRecoveryMissingArtifactIsRecreatedOnRetry covers a crash between
// a cleanup unlink and the journal save: the recorded artifact is missing,
// so the retry must re-run the action and commit only with the artifact
// present.
func TestCrashRecoveryMissingArtifactIsRecreatedOnRetry(t *testing.T) {
	store, artifact := crashRecoveryStore(t)
	approval, err := store.Approve(0, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	specs := crashRecoverySpecs(artifact)
	interruptCrashRun(t, store, approval, specs, artifact)

	if err := os.Remove(artifact); err != nil {
		t.Fatal(err)
	}
	var calls []string
	journal, err := store.Run(context.Background(), approval, specs, func(_ context.Context, step state.Step) error {
		calls = append(calls, step.ID)
		if step.ID == "copy" {
			return os.WriteFile(artifact, []byte("lab"), 0o600)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("retry run: %v", err)
	}
	if !journal.Completed {
		t.Fatal("retry journal is not completed")
	}
	if len(calls) != 2 || calls[0] != "copy" || calls[1] != "next" {
		t.Fatalf("retry calls = %v", calls)
	}
	data, err := os.ReadFile(artifact)
	if err != nil || string(data) != "lab" {
		t.Fatalf("artifact after retry = %q, err = %v", data, err)
	}
	revision, err := store.CurrentRevision()
	if err != nil || revision != 1 {
		t.Fatalf("revision after retry = %d, err = %v", revision, err)
	}
}

// TestCrashRecoveryReplacedArtifactIsRejectedBeforeActions verifies that a
// recorded managed artifact replaced on disk (new identity) fails closed
// before any action runs, and the replacement is preserved.
func TestCrashRecoveryReplacedArtifactIsRejectedBeforeActions(t *testing.T) {
	store, artifact := crashRecoveryStore(t)
	approval, err := store.Approve(0, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	specs := crashRecoverySpecs(artifact)
	interruptCrashRun(t, store, approval, specs, artifact)

	// Replace the recorded artifact with a different file (new identity).
	staged := artifact + ".staged"
	if err := os.WriteFile(staged, []byte("user"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(staged, artifact); err != nil {
		t.Fatal(err)
	}
	calls := 0
	_, err = store.Run(context.Background(), approval, specs, func(context.Context, state.Step) error {
		calls++
		return nil
	})
	if !errors.Is(err, state.ErrJournalMismatch) {
		t.Fatalf("replaced artifact error = %v", err)
	}
	if calls != 0 {
		t.Fatalf("replaced artifact ran %d actions", calls)
	}
	data, err := os.ReadFile(artifact)
	if err != nil || string(data) != "user" {
		t.Fatalf("replacement preserved = %q, err = %v", data, err)
	}
	revision, err := store.CurrentRevision()
	if err != nil || revision != 0 {
		t.Fatalf("revision after rejection = %d, err = %v", revision, err)
	}
}

// TestCrashRecoveryCleanupJournalNeverClaimsMissingArtifact verifies that
// cleanup persists its intent before unlinking: afterwards the journal no
// longer claims a completed step with a recorded artifact, a repeat cleanup
// is a no-op, and a retry re-runs the action and commits.
func TestCrashRecoveryCleanupJournalNeverClaimsMissingArtifact(t *testing.T) {
	store, artifact := crashRecoveryStore(t)
	approval, err := store.Approve(0, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	specs := crashRecoverySpecs(artifact)
	interruptCrashRun(t, store, approval, specs, artifact)

	removed, err := store.CleanupManaged(approval.OperationID)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if len(removed) != 1 || removed[0] != artifact {
		t.Fatalf("removed = %v", removed)
	}
	if _, err := os.Stat(artifact); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("artifact still exists: %v", err)
	}
	journal, err := store.LoadJournal()
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range journal.Steps {
		if step.Status == state.StepCompleted && step.CreatedArtifact != "" {
			t.Fatalf("journal claims completed artifact for %q after cleanup", step.ID)
		}
	}
	removed, err = store.CleanupManaged(approval.OperationID)
	if err != nil {
		t.Fatalf("repeat cleanup: %v", err)
	}
	if len(removed) != 0 {
		t.Fatalf("repeat cleanup removed %v", removed)
	}
	var calls []string
	if _, err := store.Run(context.Background(), approval, specs, func(_ context.Context, step state.Step) error {
		calls = append(calls, step.ID)
		if step.ID == "copy" {
			return os.WriteFile(artifact, []byte("lab"), 0o600)
		}
		return nil
	}); err != nil {
		t.Fatalf("retry after cleanup: %v", err)
	}
	if len(calls) != 2 || calls[0] != "copy" || calls[1] != "next" {
		t.Fatalf("retry calls = %v", calls)
	}
	data, err := os.ReadFile(artifact)
	if err != nil || string(data) != "lab" {
		t.Fatalf("artifact after cleanup retry = %q, err = %v", data, err)
	}
	revision, err := store.CurrentRevision()
	if err != nil || revision != 1 {
		t.Fatalf("revision after cleanup retry = %d, err = %v", revision, err)
	}
}

// TestCrashRecoverySymlinkedArtifactIsRejectedBeforeActions verifies that a
// recorded managed artifact replaced by a symlink fails closed before any
// action runs: an uncertain identity is never treated as a missing artifact,
// and the replacement target is preserved.
func TestCrashRecoverySymlinkedArtifactIsRejectedBeforeActions(t *testing.T) {
	store, artifact := crashRecoveryStore(t)
	approval, err := store.Approve(0, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	specs := crashRecoverySpecs(artifact)
	interruptCrashRun(t, store, approval, specs, artifact)

	target := artifact + ".target"
	if err := os.WriteFile(target, []byte("user"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(artifact); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, artifact); err != nil {
		t.Fatal(err)
	}
	calls := 0
	_, err = store.Run(context.Background(), approval, specs, func(context.Context, state.Step) error {
		calls++
		return nil
	})
	if !errors.Is(err, state.ErrJournalMismatch) {
		t.Fatalf("symlinked artifact error = %v", err)
	}
	if calls != 0 {
		t.Fatalf("symlinked artifact ran %d actions", calls)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "user" {
		t.Fatalf("symlink target preserved = %q, err = %v", data, err)
	}
	revision, err := store.CurrentRevision()
	if err != nil || revision != 0 {
		t.Fatalf("revision after rejection = %d, err = %v", revision, err)
	}
}

// TestCrashRecoveryNilCallbackCannotCommitMissingArtifact verifies that a
// reset missing-artifact step never commits while the artifact is absent,
// even when the retry action callback returns nil for every step.
func TestCrashRecoveryNilCallbackCannotCommitMissingArtifact(t *testing.T) {
	store, artifact := crashRecoveryStore(t)
	approval, err := store.Approve(0, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	specs := crashRecoverySpecs(artifact)
	interruptCrashRun(t, store, approval, specs, artifact)

	if err := os.Remove(artifact); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Run(context.Background(), approval, specs, func(context.Context, state.Step) error {
		return nil
	}); err == nil {
		t.Fatal("no-op retry committed without the artifact")
	}
	journal, err := store.LoadJournal()
	if err != nil {
		t.Fatal(err)
	}
	if journal.Completed {
		t.Fatal("journal claims completion without the artifact")
	}

	if _, err := store.Run(context.Background(), approval, specs, func(_ context.Context, step state.Step) error {
		if step.ID == "copy" {
			return os.WriteFile(artifact, []byte("lab"), 0o600)
		}
		return nil
	}); err != nil {
		t.Fatalf("retry recreating artifact: %v", err)
	}
	data, err := os.ReadFile(artifact)
	if err != nil || string(data) != "lab" {
		t.Fatalf("artifact after recreate retry = %q, err = %v", data, err)
	}
	revision, err := store.CurrentRevision()
	if err != nil || revision != 1 {
		t.Fatalf("revision after recreate retry = %d, err = %v", revision, err)
	}
}

// TestCrashRecoveryCleanupKeepsArtifactRequirement verifies that cleanup's
// persisted intent survives interruptions: after a cleanup removed the
// artifact, a nil-callback retry must fail until the artifact is recreated,
// and the journal keeps requiring it.
func TestCrashRecoveryCleanupKeepsArtifactRequirement(t *testing.T) {
	store, artifact := crashRecoveryStore(t)
	approval, err := store.Approve(0, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	specs := crashRecoverySpecs(artifact)
	interruptCrashRun(t, store, approval, specs, artifact)

	removed, err := store.CleanupManaged(approval.OperationID)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if len(removed) != 1 || removed[0] != artifact {
		t.Fatalf("removed = %v", removed)
	}
	if _, err := store.Run(context.Background(), approval, specs, func(context.Context, state.Step) error {
		return nil
	}); err == nil {
		t.Fatal("nil-callback retry committed without the cleaned artifact")
	}
	journal, err := store.LoadJournal()
	if err != nil {
		t.Fatal(err)
	}
	if journal.Completed {
		t.Fatal("journal claims completion after cleanup removed the artifact")
	}
	var requiresArtifact bool
	for _, step := range journal.Steps {
		if step.ID == "copy" {
			requiresArtifact = step.ArtifactRequired && step.CreatedArtifact == "" && step.Status != state.StepCompleted
		}
	}
	if !requiresArtifact {
		t.Fatalf("copy step lost its artifact requirement: %#v", journal.Steps)
	}
}

func TestCleanupRetryProtectsNewOccupant(t *testing.T) {
	store, artifact := crashRecoveryStore(t)
	approval, err := store.Approve(0, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	specs := crashRecoverySpecs(artifact)
	interruptCrashRun(t, store, approval, specs, artifact)
	if _, err := store.CleanupManaged(approval.OperationID); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(artifact, []byte("user"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = store.Run(t.Context(), approval, specs, func(context.Context, state.Step) error {
		t.Fatal("retry invoked an action with an occupied artifact path")
		return nil
	})
	if !errors.Is(err, state.ErrJournalMismatch) {
		t.Fatalf("retry returned %v", err)
	}
}

// Simulate a replacement that has the same device, inode, length and mtime.
// Rewriting in place makes this deterministic even when unlink would free the inode.
func TestCleanupAndRetryProtectChangedContents(t *testing.T) {
	store, artifact := crashRecoveryStore(t)
	approval, err := store.Approve(0, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	specs := crashRecoverySpecs(artifact)
	interruptCrashRun(t, store, approval, specs, artifact)
	info, err := os.Stat(artifact)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(artifact, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(artifact, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	removed, err := store.CleanupManaged(approval.OperationID)
	if err != nil || len(removed) != 0 {
		t.Fatalf("cleanup removed %v, error %v", removed, err)
	}
	_, err = store.Run(t.Context(), approval, specs, func(context.Context, state.Step) error {
		t.Fatal("retry ran an action despite changed contents")
		return nil
	})
	if !errors.Is(err, state.ErrJournalMismatch) {
		t.Fatalf("retry error = %v", err)
	}
	if data, err := os.ReadFile(artifact); err != nil || string(data) != "new" {
		t.Fatalf("changed file was not preserved: %q, %v", data, err)
	}
}
