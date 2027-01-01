package inventory

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
)

// Component identifies the kind of local copy being discovered.
type Component string

const (
	ComponentOllama    Component = "ollama"
	ComponentCodex     Component = "codex"
	ComponentChatModel Component = "chat-model"
	ComponentEmbedding Component = "embedding-model"
)

// Ownership records who may change a copy. It is never inferred from a name.
type Ownership string

const (
	OwnershipManaged  Ownership = "managed"
	OwnershipExternal Ownership = "external"
)

// CatalogEntry describes a supported local component, not an installed copy.
type CatalogEntry struct {
	ID            string
	Component     Component
	Name          string
	Version       string
	Summary       string
	DownloadBytes uint64
	DiskBytes     uint64
	MinRAMBytes   uint64
	MinVRAMBytes  uint64
	ToolSupport   bool
	Chat          bool
}

// ProbeResult contains only facts returned by an injected read-only probe.
type ProbeResult struct {
	Found         bool
	Identity      string
	Version       string
	Compatible    bool
	Local         bool
	Tools         bool
	ContextTokens int
	Models        []string
}

// ProbeRequest identifies the candidate supplied to a probe. Model names the
// selected installed model a probe should verify; it is empty when no specific
// model was selected.
type ProbeRequest struct {
	Component Component
	Path      string
	Endpoint  string
	Model     string
}

// Probe observes one candidate without changing the host.
type Probe func(context.Context, ProbeRequest) (ProbeResult, error)

// Candidate is one possible local copy discovered by path or endpoint.
type Candidate struct {
	Component Component
	Path      string
}

// DiscoveryInput carries trusted ownership facts and injected probes.
type DiscoveryInput struct {
	Endpoint     string
	Model        string
	Candidates   []Candidate
	ManagedRoots []string
	Managed      map[Component]string
	Probes       map[Component]Probe
}

// Copy is an observed local copy with ownership established by identity and path.
type Copy struct {
	Entry     CatalogEntry
	Ownership Ownership
	Identity  string
	Path      string
	Version   string
	Models    []string
	// Compatible and Tools carry verified facts reported by the discovery
	// probe. They are never inferred from the candidate path, the catalog or
	// an executable's execute bit alone.
	Compatible bool
	Tools      bool
}

// Inventory is the read-only result of discovery.
type Inventory struct {
	Copies []Copy
}

var curatedCatalog = []CatalogEntry{
	{
		ID: "ollama-native", Component: ComponentOllama, Name: "Ollama", Version: "native",
		Summary: "Native loopback model runtime", DownloadBytes: 1_610_612_736, DiskBytes: 1_610_612_736,
	},
	{
		ID: "codex-personal", Component: ComponentCodex, Name: "Codex", Version: "personal",
		Summary: "Personal tool-capable coding agent", DownloadBytes: 0, DiskBytes: 0,
	},
	{
		ID: "qwen3.5:4b", Component: ComponentChatModel, Name: "Qwen 3.5 4B", Version: "4b",
		Summary: "Lightweight local chat and tool calls", DownloadBytes: 3_324_173_934,
		DiskBytes: 3_324_173_934, MinRAMBytes: 16 << 30, ToolSupport: true, Chat: true,
	},
	{
		ID: "qwen3.5:2b", Component: ComponentChatModel, Name: "Qwen 3.5 2B", Version: "2b",
		Summary: "Lightweight local chat and tool calls for 8 GiB machines", DownloadBytes: 1_610_612_736,
		DiskBytes: 1_610_612_736, MinRAMBytes: 8 << 30, ToolSupport: true, Chat: true,
	},
	{
		ID: "qwen3.5:0.8b", Component: ComponentChatModel, Name: "Qwen 3.5 0.8B", Version: "0.8b",
		Summary: "Compact local chat and tool calls for low-memory laptops", DownloadBytes: 536_870_912,
		DiskBytes: 536_870_912, MinRAMBytes: 4 << 30, ToolSupport: true, Chat: true,
	},
	{
		ID: "qwen3.5:9b", Component: ComponentChatModel, Name: "Qwen 3.5 9B", Version: "9b",
		Summary: "Fast daily local chat and tool calls", DownloadBytes: 6_550_825_550,
		DiskBytes: 6_550_825_550, MinRAMBytes: 16 << 30, ToolSupport: true, Chat: true,
	},
	{
		ID: "gemma4:e2b", Component: ComponentChatModel, Name: "Gemma 4 E2B", Version: "e2b",
		Summary: "Lightweight local vision chat", DownloadBytes: 4_587_156_505,
		DiskBytes: 4_587_156_505, MinRAMBytes: 16 << 30, ToolSupport: true, Chat: true,
	},
}

// Catalog returns a copy of the curated component catalog.
func Catalog() []CatalogEntry {
	return append([]CatalogEntry(nil), curatedCatalog...)
}

// LookupCatalog finds a curated entry by its stable identifier.
func LookupCatalog(id string) (CatalogEntry, bool) {
	for _, entry := range curatedCatalog {
		if entry.ID == id {
			return entry, true
		}
	}
	return CatalogEntry{}, false
}

// Discover observes candidates read-only and records ownership from identity and path.
func Discover(ctx context.Context, in DiscoveryInput) (Inventory, error) {
	candidates := append([]Candidate(nil), in.Candidates...)
	sort.SliceStable(candidates, func(left, right int) bool {
		if candidates[left].Component != candidates[right].Component {
			return candidates[left].Component < candidates[right].Component
		}
		return candidates[left].Path < candidates[right].Path
	})

	inventory := Inventory{Copies: make([]Copy, 0, len(candidates))}
	for _, candidate := range candidates {
		probe, ok := in.Probes[candidate.Component]
		if !ok {
			return Inventory{}, fmt.Errorf("discovery probe for %s is unavailable", candidate.Component)
		}
		result, err := probe(ctx, ProbeRequest{
			Component: candidate.Component,
			Path:      candidate.Path,
			Endpoint:  in.Endpoint,
			Model:     in.Model,
		})
		if err != nil {
			return Inventory{}, err
		}
		if !result.Found {
			continue
		}
		entry, ok := LookupCatalog(candidate.componentCatalogID(result))
		if !ok {
			entry = CatalogEntry{ID: string(candidate.Component), Component: candidate.Component}
		}
		inventory.Copies = append(inventory.Copies, Copy{
			Entry:      entry,
			Ownership:  classifyOwnership(result, candidate.Path, in.Managed[candidate.Component], in.ManagedRoots),
			Identity:   result.Identity,
			Path:       candidate.Path,
			Version:    result.Version,
			Models:     append([]string(nil), result.Models...),
			Compatible: result.Compatible,
			Tools:      result.Tools,
		})
	}
	return inventory, nil
}

func classifyOwnership(result ProbeResult, path string, managedIdentity string, managedRoots []string) Ownership {
	if result.Identity != "" && result.Identity == managedIdentity && pathBelowAny(path, managedRoots) {
		return OwnershipManaged
	}
	return OwnershipExternal
}

func pathBelowAny(path string, roots []string) bool {
	for _, root := range roots {
		if pathBelow(root, path) {
			return true
		}
	}
	return false
}

func pathBelow(root, path string) bool {
	if root == "" || path == "" || !filepath.IsAbs(root) || !filepath.IsAbs(path) {
		return false
	}
	relative, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return false
	}
	return relative != "." && relative != ".." && !filepath.IsAbs(relative) &&
		!strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func (candidate Candidate) componentCatalogID(result ProbeResult) string {
	if result.Identity != "" {
		return result.Identity
	}
	return string(candidate.Component)
}

// NativeInput carries the inputs for read-only native discovery.
type NativeInput struct {
	Endpoint      string
	CLIPath       string
	ManagedPath   string
	ManagedSHA256 string
	Client        *http.Client
}

// NativeReport is the result of native discovery.
type NativeReport struct {
	Endpoint       string
	CLIPath        string
	Version        string
	Status         string
	Recommendation string
	Ownership      Ownership
	Models         []string
}

var ErrProbeUnavailable = errors.New("discovery probe is unavailable")
