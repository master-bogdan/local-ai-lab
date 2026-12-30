package state

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/master-bogdan/local-ai-lab/internal/inventory"
)

func TestStateIsVersionedPrivateAndRevisioned(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	current, err := store.CurrentRevision()
	if err != nil || current != 0 {
		t.Fatalf("initial revision = %d, err = %v", current, err)
	}
	approval, err := store.Approve(0, time.Hour)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	journal, err := store.Run(context.Background(), approval, []StepSpec{{
		ID: "model", Description: "simulate model", Ownership: inventory.OwnershipManaged,
	}}, func(context.Context, Step) error { return nil })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !journal.Completed || len(journal.Steps) != 1 {
		t.Fatalf("journal = %#v", journal)
	}

	loaded, err := store.LoadState()
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if loaded.Schema != SchemaVersion || loaded.Revision != 1 {
		t.Fatalf("state = %#v", loaded)
	}
	if _, err := os.Stat(store.StatePath()); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(store.StatePath())
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("state mode = %v", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("state directory mode = %v", dirInfo.Mode().Perm())
	}
}

func TestStaleApprovalIsRejectedAfterStateChanges(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	approval, err := store.Approve(0, time.Hour)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if _, err := store.Run(context.Background(), approval, []StepSpec{{ID: "one"}}, func(context.Context, Step) error { return nil }); err != nil {
		t.Fatalf("first Run: %v", err)
	}

	_, err = store.Run(context.Background(), approval, []StepSpec{{ID: "one"}}, func(context.Context, Step) error {
		t.Fatal("stale action ran")
		return nil
	})
	if !errors.Is(err, ErrStaleApproval) {
		t.Fatalf("stale approval error = %v", err)
	}
}

func TestExpiredApprovalIsRejected(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	fakeNow := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return fakeNow }
	approval, err := store.Approve(0, time.Minute)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	fakeNow = fakeNow.Add(time.Minute)

	_, err = store.Run(context.Background(), approval, []StepSpec{{ID: "one"}}, func(context.Context, Step) error {
		t.Fatal("expired action ran")
		return nil
	})
	if !errors.Is(err, ErrExpiredApproval) {
		t.Fatalf("expired approval error = %v", err)
	}
}

func TestInjectedInterruptionRecoversWithIdempotentRetry(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	approval, err := store.Approve(0, time.Hour)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	specs := []StepSpec{
		{ID: "one", Description: "first", Ownership: inventory.OwnershipManaged},
		{ID: "two", Description: "second", Ownership: inventory.OwnershipManaged},
		{ID: "three", Description: "third", Ownership: inventory.OwnershipManaged},
	}
	var mu sync.Mutex
	calls := make(map[string]int)
	interrupted := errors.New("injected interruption")
	first := func(_ context.Context, step Step) error {
		mu.Lock()
		calls[step.ID]++
		mu.Unlock()
		if step.ID == "two" {
			return interrupted
		}
		return nil
	}

	journal, err := store.Run(context.Background(), approval, specs, first)
	if !errors.Is(err, interrupted) {
		t.Fatalf("first Run error = %v, want injected interruption", err)
	}
	if !reflect.DeepEqual(stepIDs(journal.Steps), []StepStatus{StepCompleted, StepFailed, StepPending}) {
		t.Fatalf("interrupted journal = %#v", journal.Steps)
	}

	second := func(_ context.Context, step Step) error {
		mu.Lock()
		calls[step.ID]++
		mu.Unlock()
		return nil
	}
	journal, err = store.Run(context.Background(), approval, specs, second)
	if err != nil {
		t.Fatalf("recovery Run: %v", err)
	}
	if !journal.Completed {
		t.Fatalf("recovered journal = %#v", journal)
	}
	if !reflect.DeepEqual(calls, map[string]int{"one": 1, "two": 2, "three": 1}) {
		t.Fatalf("action calls = %#v", calls)
	}
}

func TestJournalIsPersistedBeforeSimulatedChange(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	approval, err := store.Approve(0, time.Hour)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}

	_, err = store.Run(context.Background(), approval, []StepSpec{{ID: "only"}}, func(context.Context, Step) error {
		journal, loadErr := store.LoadJournal()
		if loadErr != nil {
			return loadErr
		}
		if journal.OperationID != approval.OperationID || len(journal.Steps) != 1 {
			return errors.New("journal was not persisted before the action")
		}
		if journal.Steps[0].Status != StepRunning || journal.Steps[0].Attempt != 1 {
			return errors.New("running step was not persisted before the action")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestCleanupManagedRespectsExternalOwnership(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	managedPath := filepath.Join(dir, "managed", "model")
	externalPath := filepath.Join(dir, "external", "model")
	if err := os.MkdirAll(filepath.Dir(managedPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(externalPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(externalPath, []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}

	approval, err := store.Approve(0, time.Hour)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	journal, err := store.Run(context.Background(), approval, []StepSpec{
		{ID: "managed", Ownership: inventory.OwnershipManaged, Path: managedPath},
		{ID: "external", Ownership: inventory.OwnershipExternal, Path: externalPath},
	}, func(_ context.Context, step Step) error {
		if step.ID == "managed" {
			return os.WriteFile(step.Path, []byte("managed"), 0o600)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	removed, err := store.CleanupManaged(journal.OperationID)
	if err != nil {
		t.Fatalf("CleanupManaged: %v", err)
	}
	if !reflect.DeepEqual(removed, []string{managedPath}) {
		t.Fatalf("removed = %#v", removed)
	}
	if _, err := os.Stat(managedPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("managed file still exists: %v", err)
	}
	if _, err := os.Stat(externalPath); err != nil {
		t.Fatalf("external file was removed: %v", err)
	}
}

func TestConsecutiveOperationsAreSupported(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	specs := []StepSpec{{ID: "one", Description: "simulate", Ownership: inventory.OwnershipManaged}}
	var calls int
	action := func(context.Context, Step) error { calls++; return nil }

	approval1, err := store.Approve(0, time.Hour)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	journal1, err := store.Run(context.Background(), approval1, specs, action)
	if err != nil || !journal1.Completed {
		t.Fatalf("first Run: journal = %#v, err = %v", journal1, err)
	}
	if calls != 1 {
		t.Fatalf("first Run action calls = %d", calls)
	}

	approval2, err := store.Approve(1, time.Hour)
	if err != nil {
		t.Fatalf("Approve at new revision: %v", err)
	}
	journal2, err := store.Run(context.Background(), approval2, specs, action)
	if err != nil {
		t.Fatalf("second consecutive Run: %v", err)
	}
	if !journal2.Completed || journal2.OperationID != approval2.OperationID || journal2.Revision != 1 {
		t.Fatalf("second journal = %#v", journal2)
	}
	if calls != 2 {
		t.Fatalf("action calls = %d, want one per operation", calls)
	}

	loaded, err := store.LoadState()
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if loaded.Revision != 2 {
		t.Fatalf("state revision = %d", loaded.Revision)
	}
	if !reflect.DeepEqual(loaded.CommittedOperations, []string{approval1.OperationID, approval2.OperationID}) {
		t.Fatalf("committed operations = %#v", loaded.CommittedOperations)
	}

	// A superseded approval is rejected as stale and never reruns actions.
	if _, err := store.Run(context.Background(), approval1, specs, action); !errors.Is(err, ErrStaleApproval) {
		t.Fatalf("superseded approval error = %v", err)
	}
	if calls != 2 {
		t.Fatalf("action calls = %d, committed actions were rerun", calls)
	}
}

func TestCommittedOperationIdentityEnablesCrashReconciliation(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	specs := []StepSpec{{ID: "only", Ownership: inventory.OwnershipManaged}}

	approval1 := mustApprove(t, store, 0)
	if _, err := store.Run(context.Background(), approval1, specs, func(context.Context, Step) error {
		return nil
	}); err != nil {
		t.Fatalf("first Run: %v", err)
	}

	// Simulate a crash between committing state and marking the journal
	// completed: the journal reappears as an interrupted operation while the
	// committed identity is already retained in state.
	payload, err := os.ReadFile(store.JournalPath())
	if err != nil {
		t.Fatal(err)
	}
	tampered := strings.ReplaceAll(string(payload), `"completed": true`, `"completed": false`)
	if tampered == string(payload) {
		t.Fatal("journal did not contain a completed flag to tamper with")
	}
	if err := os.WriteFile(store.JournalPath(), []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}

	approval2, err := store.Approve(1, time.Hour)
	if err != nil {
		t.Fatalf("Approve at new revision: %v", err)
	}
	var calls int
	journal, err := store.Run(context.Background(), approval2, specs, func(context.Context, Step) error {
		calls++
		return nil
	})
	if err != nil {
		t.Fatalf("reconciled Run: %v", err)
	}
	if !journal.Completed || journal.OperationID != approval2.OperationID {
		t.Fatalf("reconciled journal = %#v", journal)
	}
	if calls != 1 {
		t.Fatalf("reconciled action calls = %d", calls)
	}
}

func TestReplayedJournalRejectsChangedIdentitiesAndDestinations(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	specs := []StepSpec{
		{ID: "one", Description: "first", Ownership: inventory.OwnershipManaged, Path: filepath.Join(store.Dir(), "one")},
		{ID: "two", Description: "second", Ownership: inventory.OwnershipManaged, Path: filepath.Join(store.Dir(), "two")},
	}
	interrupted := errors.New("injected interruption")
	approval := mustApprove(t, store, 0)
	_, err = store.Run(context.Background(), approval, specs, func(_ context.Context, step Step) error {
		if step.ID == "two" {
			return interrupted
		}
		return nil
	})
	if !errors.Is(err, interrupted) {
		t.Fatalf("interrupted Run error = %v", err)
	}

	// A replay that moves the failed step's destination must be rejected.
	moved := []StepSpec{
		specs[0],
		{ID: "two", Description: "second", Ownership: inventory.OwnershipManaged, Path: filepath.Join(store.Dir(), "elsewhere")},
	}
	if _, err := store.Run(context.Background(), approval, moved, func(context.Context, Step) error {
		t.Fatal("moved destination executed an action")
		return nil
	}); !errors.Is(err, ErrJournalMismatch) {
		t.Fatalf("moved destination error = %v", err)
	}

	// A replay that changes ownership must be rejected as well.
	reowned := []StepSpec{
		specs[0],
		{ID: "two", Description: "second", Ownership: inventory.OwnershipExternal, Path: specs[1].Path},
	}
	if _, err := store.Run(context.Background(), approval, reowned, func(context.Context, Step) error {
		t.Fatal("changed ownership executed an action")
		return nil
	}); !errors.Is(err, ErrJournalMismatch) {
		t.Fatalf("changed ownership error = %v", err)
	}

	// The original specs still resume, without rerunning the committed step.
	var resumed []string
	journal, err := store.Run(context.Background(), approval, specs, func(_ context.Context, step Step) error {
		resumed = append(resumed, step.ID)
		return nil
	})
	if err != nil {
		t.Fatalf("resumed Run: %v", err)
	}
	if !journal.Completed || !reflect.DeepEqual(resumed, []string{"two"}) {
		t.Fatalf("resumed journal = %#v, calls = %#v", journal, resumed)
	}
}

func TestSecondWriterIsBusyWithoutExecutingActions(t *testing.T) {
	dir := t.TempDir()
	store1, err := Open(dir)
	if err != nil {
		t.Fatalf("Open store1: %v", err)
	}
	store2, err := Open(dir)
	if err != nil {
		t.Fatalf("Open store2: %v", err)
	}
	approval, err := store1.Approve(0, time.Hour)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	specs := []StepSpec{{ID: "only", Ownership: inventory.OwnershipManaged}}

	release := make(chan struct{})
	entered := make(chan struct{})
	firstErr := make(chan error, 1)
	go func() {
		_, err := store1.Run(context.Background(), approval, specs, func(context.Context, Step) error {
			close(entered)
			<-release
			return nil
		})
		firstErr <- err
	}()

	<-entered
	if _, err := store2.Run(context.Background(), approval, specs, func(context.Context, Step) error {
		t.Fatal("second writer executed an action")
		return nil
	}); !errors.Is(err, ErrBusy) {
		t.Fatalf("second Run error = %v, want ErrBusy", err)
	}
	if _, err := store2.CleanupManaged(approval.OperationID); !errors.Is(err, ErrBusy) {
		t.Fatalf("second CleanupManaged error = %v, want ErrBusy", err)
	}

	close(release)
	if err := <-firstErr; err != nil {
		t.Fatalf("first Run: %v", err)
	}

	// After the first writer committed, the stale approval is rejected without
	// executing any action.
	if _, err := store2.Run(context.Background(), approval, specs, func(context.Context, Step) error {
		t.Fatal("stale writer executed an action")
		return nil
	}); !errors.Is(err, ErrStaleApproval) {
		t.Fatalf("stale Run error = %v, want ErrStaleApproval", err)
	}
}

func TestCleanupManagedProtectsUncertainAndPreExistingFiles(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// A pre-existing file inside the store for a managed step.
	preExisting := filepath.Join(dir, "pre-existing")
	if err := os.WriteFile(preExisting, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	// An external file that a managed-looking step must never touch.
	externalTarget := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(externalTarget, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	failing := errors.New("injected failure")
	specs := []StepSpec{
		{ID: "pre", Ownership: inventory.OwnershipManaged, Path: preExisting},
		{ID: "fresh", Ownership: inventory.OwnershipManaged, Path: filepath.Join(dir, "fresh")},
		{ID: "replaced", Ownership: inventory.OwnershipManaged, Path: filepath.Join(dir, "replaced")},
		{ID: "shared-a", Ownership: inventory.OwnershipManaged, Path: filepath.Join(dir, "shared")},
		{ID: "shared-b", Ownership: inventory.OwnershipManaged, Path: filepath.Join(dir, "shared")},
		{ID: "symlink", Ownership: inventory.OwnershipManaged, Path: filepath.Join(dir, "link")},
		{ID: "external", Ownership: inventory.OwnershipExternal, Path: externalTarget},
		{ID: "trigger", Ownership: inventory.OwnershipManaged},
		{ID: "pending", Ownership: inventory.OwnershipManaged, Path: filepath.Join(dir, "pending-file")},
	}
	journal, err := store.Run(context.Background(), mustApprove(t, store, 0), specs, func(_ context.Context, step Step) error {
		switch step.ID {
		case "fresh", "replaced":
			return os.WriteFile(step.Path, []byte("new"), 0o600)
		case "shared-a", "shared-b":
			if _, err := os.Lstat(step.Path); errors.Is(err, os.ErrNotExist) {
				return os.WriteFile(step.Path, []byte("shared"), 0o600)
			}
			return nil
		case "symlink":
			return os.Symlink(externalTarget, step.Path)
		case "trigger":
			return failing
		}
		return nil
	})
	if !errors.Is(err, failing) {
		t.Fatalf("Run error = %v, want injected failure", err)
	}

	// Replace the recorded artifact with a different file (new identity).
	replaced := filepath.Join(dir, "replaced")
	if err := os.Remove(replaced); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(replaced, []byte("different"), 0o600); err != nil {
		t.Fatal(err)
	}

	removed, err := store.CleanupManaged(journal.OperationID)
	if err != nil {
		t.Fatalf("CleanupManaged: %v", err)
	}
	if !reflect.DeepEqual(removed, []string{filepath.Join(dir, "fresh")}) {
		t.Fatalf("removed = %#v", removed)
	}

	for _, protected := range []string{preExisting, replaced, filepath.Join(dir, "shared"), filepath.Join(dir, "link"), externalTarget} {
		if _, err := os.Lstat(protected); err != nil {
			t.Fatalf("protected file %q was removed: %v", protected, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, "pending-file")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pending step file should never have been created: %v", err)
	}
	if _, err := os.Stat(store.JournalPath()); err != nil {
		t.Fatalf("journal file was removed: %v", err)
	}
}

func mustApprove(t *testing.T, store *Store, revision uint64) Approval {
	t.Helper()
	approval, err := store.Approve(revision, time.Hour)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	return approval
}

func TestStateDoesNotAcceptUnsupportedSchema(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := os.WriteFile(store.StatePath(), []byte(`{"schema":99,"revision":0}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = store.LoadState()
	if err == nil || !strings.Contains(err.Error(), "schema") {
		t.Fatalf("schema error = %v", err)
	}
}

func stepIDs(steps []Step) []StepStatus {
	statuses := make([]StepStatus, len(steps))
	for index, step := range steps {
		statuses[index] = step.Status
	}
	return statuses
}

func TestCleanupManagedForcesRetryToRecreateRemovedArtifacts(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	approval := mustApprove(t, store, 0)
	failing := errors.New("injected failure")
	donePath := filepath.Join(dir, "done")
	failedPath := filepath.Join(dir, "failed")
	specs := []StepSpec{
		{ID: "done", Ownership: inventory.OwnershipManaged, Path: donePath},
		{ID: "failed", Ownership: inventory.OwnershipManaged, Path: failedPath},
		{ID: "pending", Ownership: inventory.OwnershipManaged, Path: filepath.Join(dir, "pending")},
	}
	var mu sync.Mutex
	calls := make(map[string]int)

	journal, err := store.Run(context.Background(), approval, specs, func(_ context.Context, step Step) error {
		mu.Lock()
		calls[step.ID]++
		mu.Unlock()
		if step.ID == "done" {
			return os.WriteFile(step.Path, []byte("artifact"), 0o600)
		}
		if step.ID == "failed" {
			return failing
		}
		return nil
	})
	if !errors.Is(err, failing) {
		t.Fatalf("first Run error = %v, want injected failure", err)
	}

	// After the failed attempt the user creates their own files: one at the
	// failed step's path and one elsewhere in the store. Cleanup and the
	// following retry must preserve both.
	userFile := filepath.Join(dir, "user-file")
	if err := os.WriteFile(failedPath, []byte("user"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userFile, []byte("user"), 0o600); err != nil {
		t.Fatal(err)
	}

	removed, err := store.CleanupManaged(approval.OperationID)
	if err != nil {
		t.Fatalf("CleanupManaged: %v", err)
	}
	if !reflect.DeepEqual(removed, []string{donePath}) {
		t.Fatalf("removed = %#v, want only the verified created artifact", removed)
	}
	if _, err := os.Lstat(userFile); err != nil {
		t.Fatalf("user file was removed by cleanup: %v", err)
	}
	if _, err := os.Lstat(failedPath); err != nil {
		t.Fatalf("user file at the failed step path was removed by cleanup: %v", err)
	}

	// The retry must recreate the removed artifact before committing: the
	// cleanup-unrecorded step runs its action again even though the journal
	// had marked it completed.
	recreated := false
	journal, err = store.Run(context.Background(), approval, specs, func(_ context.Context, step Step) error {
		mu.Lock()
		calls[step.ID]++
		mu.Unlock()
		if step.ID == "done" {
			recreated = true
			return os.WriteFile(step.Path, []byte("artifact"), 0o600)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("retry Run: %v", err)
	}
	if !journal.Completed {
		t.Fatalf("retry journal = %#v", journal)
	}
	if !recreated {
		t.Fatal("retry did not re-run the step whose artifact cleanup removed")
	}
	if _, err := os.Stat(donePath); err != nil {
		t.Fatalf("removed artifact was not recreated before commit: %v", err)
	}
	if _, err := os.Lstat(failedPath); err != nil {
		t.Fatalf("user file at the failed step path did not survive the retry: %v", err)
	}
	if calls["done"] != 2 || calls["failed"] != 2 || calls["pending"] != 1 {
		t.Fatalf("action calls = %#v, want done=2 failed=2 pending=1", calls)
	}
}

func TestSameIDRetryWithMismatchedJournalRevisionIsRejected(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	approval := mustApprove(t, store, 0)
	failing := errors.New("injected failure")
	specs := []StepSpec{{ID: "one", Ownership: inventory.OwnershipManaged}}
	if _, err := store.Run(context.Background(), approval, specs, func(context.Context, Step) error {
		return failing
	}); !errors.Is(err, failing) {
		t.Fatalf("first Run error = %v, want injected failure", err)
	}

	// A same-ID retry whose persisted journal carries a different revision is
	// rejected before any action runs.
	payload, err := os.ReadFile(store.JournalPath())
	if err != nil {
		t.Fatal(err)
	}
	tampered := strings.Replace(string(payload), `"revision": 0`, `"revision": 7`, 1)
	if tampered == string(payload) {
		t.Fatal("journal did not contain a revision to tamper with")
	}
	if err := os.WriteFile(store.JournalPath(), []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}

	var calls int
	if _, err := store.Run(context.Background(), approval, specs, func(context.Context, Step) error {
		calls++
		return nil
	}); !errors.Is(err, ErrJournalMismatch) {
		t.Fatalf("mismatched journal revision error = %v, want ErrJournalMismatch", err)
	}
	if calls != 0 {
		t.Fatalf("mismatched journal revision ran %d action(s), want 0", calls)
	}
}

func TestCleanupManagedPreservesUserFileCreatedBetweenAttempts(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	approval := mustApprove(t, store, 0)
	failing := errors.New("injected failure")
	userPath := filepath.Join(dir, "artifact")
	specs := []StepSpec{{ID: "copy", Ownership: inventory.OwnershipManaged, Path: userPath}}
	if _, err := store.Run(context.Background(), approval, specs, func(context.Context, Step) error {
		return failing
	}); !errors.Is(err, failing) {
		t.Fatalf("first Run error = %v, want injected failure", err)
	}

	// The user creates their own file at the failed step's path after the
	// failure. The no-op retry succeeds; cleanup must never remove the user
	// file just because it appeared at a managed step path.
	if err := os.WriteFile(userPath, []byte("user"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Run(context.Background(), approval, specs, func(context.Context, Step) error {
		return nil
	}); err != nil {
		t.Fatalf("retry Run: %v", err)
	}

	removed, err := store.CleanupManaged(approval.OperationID)
	if err != nil {
		t.Fatalf("CleanupManaged: %v", err)
	}
	if len(removed) != 0 {
		t.Fatalf("removed = %#v, want the user file preserved", removed)
	}
	data, err := os.ReadFile(userPath)
	if err != nil || string(data) != "user" {
		t.Fatalf("user file = %q, read err = %v", data, err)
	}
}

func TestCleanupManagedPreservesPathSharedWithExternalStep(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	approval := mustApprove(t, store, 0)
	failing := errors.New("injected failure")
	shared := filepath.Join(dir, "shared")
	specs := []StepSpec{
		{ID: "managed", Ownership: inventory.OwnershipManaged, Path: shared},
		{ID: "external", Ownership: inventory.OwnershipExternal, Path: shared},
	}
	if _, err := store.Run(context.Background(), approval, specs, func(_ context.Context, step Step) error {
		if step.ID == "managed" {
			return os.WriteFile(step.Path, []byte("lab"), 0o600)
		}
		return failing
	}); !errors.Is(err, failing) {
		t.Fatalf("first Run error = %v, want injected failure", err)
	}

	// The managed path is shared with an external step, so cleanup must keep
	// the file even though the managed step completed and recorded it.
	removed, err := store.CleanupManaged(approval.OperationID)
	if err != nil {
		t.Fatalf("CleanupManaged: %v", err)
	}
	if len(removed) != 0 {
		t.Fatalf("removed = %#v, want the shared path preserved", removed)
	}
	data, err := os.ReadFile(shared)
	if err != nil || string(data) != "lab" {
		t.Fatalf("shared file = %q, read err = %v", data, err)
	}
}
