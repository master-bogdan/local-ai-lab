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
	Schema      int                       `json:"schema"`
	Revision    uint64                    `json:"revision"`
	OperationID string                    `json:"operationID,omitempty"`
	Components  map[string]ComponentState `json:"components,omitempty"`
	UpdatedAt   time.Time                 `json:"updatedAt"`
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

	journal, err := s.loadJournal()
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return Journal{}, err
		}
		journal = Journal{
			OperationID: approval.OperationID,
			Revision:    approval.Revision,
			Steps:       make([]Step, 0, len(specs)),
			CreatedAt:   s.now(),
			UpdatedAt:   s.now(),
		}
		for _, spec := range specs {
			journal.Steps = append(journal.Steps, Step{
				ID: spec.ID, Description: spec.Description, Ownership: spec.Ownership,
				Path: spec.Path, Status: StepPending,
			})
		}
		if err := s.writeJournal(journal); err != nil {
			return Journal{}, err
		}
	} else {
		if journal.OperationID != approval.OperationID || journal.Revision != approval.Revision {
			return Journal{}, ErrJournalMismatch
		}
		if journal.Completed {
			return journal, nil
		}
		if len(journal.Steps) != len(specs) {
			return Journal{}, ErrJournalMismatch
		}
		for index, spec := range specs {
			if journal.Steps[index].ID != spec.ID {
				return Journal{}, ErrJournalMismatch
			}
		}
	}

	for index := range specs {
		step := journal.Steps[index]
		if step.Status == StepCompleted {
			continue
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
		journal.Steps[index] = step
		journal.UpdatedAt = s.now()
		if err := s.writeJournal(journal); err != nil {
			return journal, err
		}
	}

	current.Schema = SchemaVersion
	current.Revision++
	current.OperationID = ""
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

func (s *Store) CleanupManaged(operationID string) ([]string, error) {
	if operationID == "" {
		return nil, ErrCleanupNotAllowed
	}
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

	removed := make([]string, 0)
	for _, step := range journal.Steps {
		if step.Ownership != inventory.OwnershipManaged || step.Path == "" {
			continue
		}
		path := filepath.Clean(step.Path)
		if !s.pathInsideStore(path) {
			continue
		}
		if path == s.StatePath() || path == s.JournalPath() {
			continue
		}
		info, err := os.Lstat(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return removed, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return removed, err
		}
		removed = append(removed, path)
	}
	sort.Strings(removed)
	return removed, nil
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
