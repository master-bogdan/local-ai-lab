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
	if err := os.WriteFile(managedPath, []byte("managed"), 0o600); err != nil {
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
	}, func(context.Context, Step) error { return nil })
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
