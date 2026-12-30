package state

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/master-bogdan/local-ai-lab/internal/fileutil"
	"github.com/master-bogdan/local-ai-lab/internal/inventory"
)

const SchemaVersion = 1

var (
	ErrStaleApproval     = errors.New("approval is stale")
	ErrExpiredApproval   = errors.New("approval has expired")
	ErrJournalMismatch   = errors.New("operation journal does not match approval")
	ErrJournalNotFound   = errors.New("operation journal was not found")
	ErrCleanupNotAllowed = errors.New("cleanup is not allowed for this operation")
	ErrBusy              = errors.New("operation is already running")
	ErrArtifactMissing   = errors.New("managed artifact is missing after its action succeeded")
)

type StepStatus string

const (
	StepPending   StepStatus = "pending"
	StepRunning   StepStatus = "running"
	StepCompleted StepStatus = "completed"
	StepFailed    StepStatus = "failed"
)

type ComponentState struct {
	Identity    string              `json:"identity"`
	Path        string              `json:"path"`
	Ownership   inventory.Ownership `json:"ownership"`
	CompletedAt time.Time           `json:"completedAt"`
}

type State struct {
	Schema      int    `json:"schema"`
	Revision    uint64 `json:"revision"`
	OperationID string `json:"operationID,omitempty"`
	// CommittedOperations retains the identity of every operation that
	// committed, so a crashed or replayed journal can be reconciled and
	// committed actions are never rerun.
	CommittedOperations []string                  `json:"committedOperations,omitempty"`
	Components          map[string]ComponentState `json:"components,omitempty"`
	UpdatedAt           time.Time                 `json:"updatedAt"`
}

type StepSpec struct {
	ID          string
	Description string
	Ownership   inventory.Ownership
	Path        string
}

type Step struct {
	ID          string              `json:"id"`
	Description string              `json:"description"`
	Ownership   inventory.Ownership `json:"ownership"`
	Path        string              `json:"path"`
	Status      StepStatus          `json:"status"`
	Attempt     int                 `json:"attempt"`
	// PreExisted records that the step path already existed when the current
	// attempt started; it is recomputed on every attempt. Pre-existing files,
	// user files created between attempts, external, pending, replaced, shared
	// and symlinked files are never removed by cleanup.
	PreExisted bool `json:"preExisted,omitempty"`
	// CreatedArtifact is the platform identity of a regular file that this
	// operation verified it created. Cleanup removes only artifacts whose
	// recorded identity still matches the file on disk.
	CreatedArtifact string `json:"createdArtifact,omitempty"`
	// ArtifactRequired records that a completed step's managed artifact was
	// found missing and the step was reset to pending, so the retry must
	// recreate the artifact as a regular file before the operation can
	// commit, even if the action callback returns nil.
	ArtifactRequired bool `json:"artifactRequired,omitempty"`
}

type Journal struct {
	OperationID string    `json:"operationID"`
	Revision    uint64    `json:"revision"`
	Steps       []Step    `json:"steps"`
	Completed   bool      `json:"completed"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

type Approval struct {
	Revision    uint64
	OperationID string
	ExpiresAt   time.Time
}

type StepFunc func(context.Context, Step) error

type Store struct {
	dir string
	mu  sync.Mutex
	now func() time.Time
}

func Open(dir string) (*Store, error) {
	if dir == "" {
		return nil, errors.New("state directory is required")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create state directory: %w", err)
	}
	store := &Store{dir: dir, now: time.Now}
	if _, err := store.LoadState(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return store, nil
}

func (s *Store) Dir() string         { return s.dir }
func (s *Store) StatePath() string   { return filepath.Join(s.dir, "state.json") }
func (s *Store) JournalPath() string { return filepath.Join(s.dir, "journal.json") }
func (s *Store) LockPath() string    { return filepath.Join(s.dir, "operation.lock") }

func (s *Store) LoadState() (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadState()
}

func (s *Store) CurrentRevision() (uint64, error) {
	current, err := s.LoadState()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	return current.Revision, nil
}

func (s *Store) Approve(revision uint64, ttl time.Duration) (Approval, error) {
	if ttl <= 0 {
		return Approval{}, errors.New("approval lifetime must be positive")
	}
	current, err := s.CurrentRevision()
	if err != nil {
		return Approval{}, err
	}
	if current != revision {
		return Approval{}, ErrStaleApproval
	}
	operationID, err := newOperationID()
	if err != nil {
		return Approval{}, err
	}
	return Approval{
		Revision:    revision,
		OperationID: operationID,
		ExpiresAt:   s.now().Add(ttl),
	}, nil
}

func (s *Store) LoadJournal() (Journal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadJournal()
}

func (s *Store) Run(ctx context.Context, approval Approval, specs []StepSpec, action StepFunc) (Journal, error) {
	if action == nil {
		return Journal{}, errors.New("operation action is required")
	}
	if approval.OperationID == "" {
		return Journal{}, errors.New("approval operation ID is required")
	}
	lockFile, err := acquireFileLock(s.LockPath())
	if err != nil {
		return Journal{}, err
	}
	defer releaseFileLock(lockFile)
	return s.runLocked(ctx, approval, specs, action)
}

func (s *Store) runLocked(ctx context.Context, approval Approval, specs []StepSpec, action StepFunc) (Journal, error) {
	current, err := s.loadState()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Journal{}, err
	}
	if current.Revision != approval.Revision {
		return Journal{}, ErrStaleApproval
	}
	if !s.now().Before(approval.ExpiresAt) {
		return Journal{}, ErrExpiredApproval
	}
	if containsCommittedOperation(current.CommittedOperations, approval.OperationID) {
		// This operation already committed; never rerun its actions.
		return Journal{}, ErrStaleApproval
	}

	journal, err := s.loadJournal()
	switch {
	case err == nil:
		switch {
		case journal.OperationID == approval.OperationID:
			// A same-ID retry whose persisted journal carries a different
			// revision is rejected before any action runs.
			if journal.Revision != approval.Revision {
				return Journal{}, ErrJournalMismatch
			}
			if err := validateJournalSpecs(journal.Steps, specs); err != nil {
				return Journal{}, err
			}
			// A crash between a cleanup unlink and the journal save can
			// leave a completed step whose recorded artifact is missing or
			// replaced. Reconcile recorded artifacts before any action runs:
			// missing artifacts reset to pending so the retry recreates
			// them, replaced artifacts fail closed.
			if _, err := reconcileCompletedArtifacts(journal.Steps); err != nil {
				return Journal{}, err
			}
			if journal.Completed {
				return journal, nil
			}
		case journal.Revision < approval.Revision &&
			(journal.Completed || containsCommittedOperation(current.CommittedOperations, journal.OperationID)):
			// Consecutive operation: the previous journal belongs to an
			// already committed operation at an older revision. Start a fresh
			// journal for the new operation.
			journal = newJournal(approval, specs, s.now)
			if err := s.writeJournal(journal); err != nil {
				return Journal{}, err
			}
		default:
			return Journal{}, ErrJournalMismatch
		}
	case errors.Is(err, os.ErrNotExist):
		journal = newJournal(approval, specs, s.now)
		if err := s.writeJournal(journal); err != nil {
			return Journal{}, err
		}
	default:
		return Journal{}, err
	}

	for index := range specs {
		step := journal.Steps[index]
		if step.Status == StepCompleted {
			continue
		}
		// Recomputed on every attempt so files that exist at attempt start,
		// including user files created after a failed attempt, are never
		// recorded as artifacts created by this operation.
		step.PreExisted = pathPreExisted(step.Path)
		if step.ArtifactRequired && step.PreExisted {
			// A file already occupies the path that must hold the recreated
			// artifact (for example a user file created after cleanup
			// removed it). Fail closed before any action runs, so the user
			// file is preserved and the operation never commits over it.
			return journal, ErrJournalMismatch
		}
		step.Status = StepRunning
		step.Attempt++
		journal.Steps[index] = step
		journal.UpdatedAt = s.now()
		if err := s.writeJournal(journal); err != nil {
			return journal, err
		}
		if err := action(ctx, step); err != nil {
			step.Status = StepFailed
			journal.Steps[index] = step
			journal.UpdatedAt = s.now()
			if writeErr := s.writeJournal(journal); writeErr != nil {
				return journal, writeErr
			}
			return journal, err
		}
		step.Status = StepCompleted
		if !step.PreExisted {
			step.CreatedArtifact = fileIdentity(step.Path)
		}
		if step.ArtifactRequired && step.CreatedArtifact == "" {
			step.Status = StepFailed
			journal.Steps[index] = step
			journal.UpdatedAt = s.now()
			if writeErr := s.writeJournal(journal); writeErr != nil {
				return journal, writeErr
			}
			return journal, ErrArtifactMissing
		}
		journal.Steps[index] = step
		journal.UpdatedAt = s.now()
		if err := s.writeJournal(journal); err != nil {
			return journal, err
		}
	}

	current.Schema = SchemaVersion
	current.Revision++
	current.OperationID = ""
	current.CommittedOperations = appendCommittedOperation(current.CommittedOperations, approval.OperationID)
	current.UpdatedAt = s.now()
	if current.Components == nil {
		current.Components = make(map[string]ComponentState)
	}
	for _, step := range journal.Steps {
		current.Components[step.ID] = ComponentState{
			Identity: step.ID, Path: step.Path, Ownership: step.Ownership,
			CompletedAt: s.now(),
		}
	}
	if err := s.writeState(current); err != nil {
		return journal, err
	}
	journal.Completed = true
	journal.UpdatedAt = s.now()
	if err := s.writeJournal(journal); err != nil {
		return journal, err
	}
	return journal, nil
}

// CleanupManaged removes only verified new artifacts that this operation
// actually created. Each removed step is un-recorded in the journal: it
// returns to pending with no created artifact, so a same-approval retry must
// run its action again and recreate the artifact before the operation can
// commit. Paths that are pre-existing, external, pending, replaced, shared
// across steps, symlinked, outside the store or uncertain in any other way
// fail closed and stay untouched.
func (s *Store) CleanupManaged(operationID string) ([]string, error) {
	if operationID == "" {
		return nil, ErrCleanupNotAllowed
	}
	lockFile, err := acquireFileLock(s.LockPath())
	if err != nil {
		return nil, err
	}
	defer releaseFileLock(lockFile)
	s.mu.Lock()
	defer s.mu.Unlock()

	journal, err := s.loadJournal()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrJournalNotFound
		}
		return nil, err
	}
	if journal.OperationID != operationID {
		return nil, ErrJournalMismatch
	}

	uses := make(map[string]int)
	for _, step := range journal.Steps {
		if step.Path != "" {
			uses[filepath.Clean(step.Path)]++
		}
	}

	type cleanupCandidate struct {
		path     string
		identity string
	}
	candidates := make([]cleanupCandidate, 0)
	for index, step := range journal.Steps {
		if step.Ownership != inventory.OwnershipManaged || step.Path == "" {
			continue
		}
		// Only verified new artifacts actually created by this operation are
		// removed. Pre-existing, external, pending, replaced, shared and
		// symlinked files fail closed and stay untouched.
		if step.CreatedArtifact == "" {
			continue
		}
		path := filepath.Clean(step.Path)
		if !s.pathInsideStore(path) {
			continue
		}
		if path == s.StatePath() || path == s.JournalPath() || path == s.LockPath() {
			continue
		}
		if uses[path] > 1 {
			continue
		}
		if fileIdentity(path) != step.CreatedArtifact {
			continue
		}
		recorded := step.CreatedArtifact
		// Un-record the artifact before unlinking: the step returns to
		// pending so a same-approval retry must run its action again and
		// recreate the artifact before the operation can commit. User
		// files that were never recorded as created artifacts are never
		// touched.
		step.Status = StepPending
		step.CreatedArtifact = ""
		step.ArtifactRequired = true
		journal.Steps[index] = step
		candidates = append(candidates, cleanupCandidate{path: path, identity: recorded})
	}
	removed := make([]string, 0)
	if len(candidates) > 0 {
		journal.UpdatedAt = s.now()
		if err := s.writeJournal(journal); err != nil {
			return nil, err
		}
		// The cleanup intent is persisted before any unlink, so a crash
		// between unlink and journal save leaves a journal that never
		// claims a completed step with a missing artifact: the retry
		// recreates it instead of committing without it.
		for _, candidate := range candidates {
			// Recheck the recorded identity after the journal write: a file
			// replaced or swapped after the intent was persisted is skipped,
			// and only actual removals are reported.
			if fileIdentity(candidate.path) != candidate.identity {
				continue
			}
			if err := os.Remove(candidate.path); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				return removed, err
			}
			removed = append(removed, candidate.path)
		}
	}
	sort.Strings(removed)
	return removed, nil
}

func newJournal(approval Approval, specs []StepSpec, now func() time.Time) Journal {
	journal := Journal{
		OperationID: approval.OperationID,
		Revision:    approval.Revision,
		Steps:       make([]Step, 0, len(specs)),
		CreatedAt:   now(),
		UpdatedAt:   now(),
	}
	for _, spec := range specs {
		journal.Steps = append(journal.Steps, Step{
			ID: spec.ID, Description: spec.Description, Ownership: spec.Ownership,
			Path: spec.Path, Status: StepPending,
		})
	}
	return journal
}

// validateJournalSpecs verifies that a persisted or replayed journal still
// matches the requested step identities, destinations and ownership.
func validateJournalSpecs(steps []Step, specs []StepSpec) error {
	if len(steps) != len(specs) {
		return ErrJournalMismatch
	}
	for index, spec := range specs {
		step := steps[index]
		if step.ID != spec.ID || step.Path != spec.Path || step.Ownership != spec.Ownership {
			return ErrJournalMismatch
		}
	}
	return nil
}

// reconcileCompletedArtifacts revalidates the artifacts recorded by
// completed steps before any action runs. A missing artifact resets the
// step to pending so a same-approval retry runs its action again and
// recreates the artifact before the operation can commit. A replaced
// artifact (different platform identity) fails closed with
// ErrJournalMismatch, so a completed operation is never committed over a
// file this operation did not create. Steps without a recorded artifact
// are untouched. It reports whether any step was reset to pending.
func reconcileCompletedArtifacts(steps []Step) (bool, error) {
	changed := false
	for index, step := range steps {
		if step.Status != StepCompleted || step.CreatedArtifact == "" || step.Path == "" {
			continue
		}
		info, err := os.Lstat(step.Path)
		switch {
		case errors.Is(err, os.ErrNotExist):
			// The recorded artifact is missing: reset the step so the retry
			// must recreate it as a regular file before committing.
			step.Status = StepPending
			step.CreatedArtifact = ""
			step.ArtifactRequired = true
			steps[index] = step
			changed = true
		case err != nil || !info.Mode().IsRegular():
			// Symlinks, devices and other uncertain identities fail closed
			// before any action runs.
			return changed, ErrJournalMismatch
		case fileIdentityFromInfo(info) != step.CreatedArtifact:
			return changed, ErrJournalMismatch
		}
	}
	return changed, nil
}

func containsCommittedOperation(operations []string, operationID string) bool {
	for _, committed := range operations {
		if committed == operationID {
			return true
		}
	}
	return false
}

func appendCommittedOperation(operations []string, operationID string) []string {
	if containsCommittedOperation(operations, operationID) {
		return operations
	}
	return append(operations, operationID)
}

// pathPreExisted reports whether a step path already existed when an attempt
// started. Anything other than a definitive absence is treated as pre-existing
// so cleanup fails closed.
func pathPreExisted(path string) bool {
	if path == "" {
		return false
	}
	if _, err := os.Lstat(path); err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	return true
}

func (s *Store) loadState() (State, error) {
	var loaded State
	if err := readJSON(s.StatePath(), &loaded); err != nil {
		return State{}, err
	}
	if loaded.Schema != SchemaVersion {
		return State{}, fmt.Errorf("state schema %d is not supported", loaded.Schema)
	}
	return loaded, nil
}

func (s *Store) loadJournal() (Journal, error) {
	var journal Journal
	if err := readJSON(s.JournalPath(), &journal); err != nil {
		return Journal{}, err
	}
	return journal, nil
}

func (s *Store) writeState(value State) error {
	value.Schema = SchemaVersion
	if err := writeJSON(s.StatePath(), value); err != nil {
		return err
	}
	return s.syncDir()
}

func (s *Store) writeJournal(value Journal) error {
	if err := writeJSON(s.JournalPath(), value); err != nil {
		return err
	}
	return s.syncDir()
}

func (s *Store) syncDir() error {
	directory, err := os.Open(s.dir)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

func (s *Store) pathInsideStore(path string) bool {
	relative, err := filepath.Rel(filepath.Clean(s.dir), filepath.Clean(path))
	if err != nil {
		return false
	}
	return relative != "." && relative != ".." && !filepath.IsAbs(relative) &&
		relative != "" && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func writeJSON(path string, value any) error {
	payload, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	return fileutil.WriteAtomic(path, payload, 0o600)
}

func readJSON(path string, target any) error {
	payload, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(payload, target)
}

func newOperationID() (string, error) {
	payload := make([]byte, 16)
	if _, err := rand.Read(payload); err != nil {
		return "", fmt.Errorf("generate operation ID: %w", err)
	}
	return hex.EncodeToString(payload), nil
}
