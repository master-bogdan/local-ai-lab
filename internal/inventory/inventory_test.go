package inventory

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestCatalogIsCuratedAndImmutable(t *testing.T) {
	catalog := Catalog()
	if len(catalog) == 0 {
		t.Fatal("catalog is empty")
	}
	catalog[0].Name = "changed"

	again := Catalog()
	if again[0].Name == "changed" {
		t.Fatal("catalog mutation escaped the package")
	}
	entry, ok := LookupCatalog("qwen3.5:4b")
	if !ok || entry.Component != ComponentChatModel || !entry.Chat || !entry.ToolSupport {
		t.Fatalf("lightweight chat lookup = %#v, ok=%t", entry, ok)
	}
	if _, ok := LookupCatalog("does-not-exist"); ok {
		t.Fatal("unknown catalog entry was found")
	}
}

func TestDiscoveryDistinguishesManagedAndExternalByIdentityAndPath(t *testing.T) {
	managedRoot := "/home/alice/.local/share/local-ai-lab"
	externalPath := "/home/alice/.codex/bin/codex"
	managedPath := managedRoot + "/agents/codex/bin/codex"
	probes := map[Component]Probe{
		ComponentCodex: func(_ context.Context, request ProbeRequest) (ProbeResult, error) {
			if request.Path != externalPath && request.Path != managedPath {
				return ProbeResult{}, errors.New("unexpected path")
			}
			return ProbeResult{
				Found: true, Identity: "codex-identity-123", Version: "1.0",
				Compatible: true,
			}, nil
		},
	}

	got, err := Discover(context.Background(), DiscoveryInput{
		Candidates: []Candidate{
			{Component: ComponentCodex, Path: externalPath},
			{Component: ComponentCodex, Path: managedPath},
		},
		ManagedRoots: []string{managedRoot},
		Managed:      map[Component]string{ComponentCodex: "codex-identity-123"},
		Probes:       probes,
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(got.Copies) != 2 {
		t.Fatalf("copies = %#v", got.Copies)
	}
	if got.Copies[0].Ownership != OwnershipExternal || got.Copies[0].Path != externalPath {
		t.Fatalf("external copy = %#v", got.Copies[0])
	}
	if got.Copies[1].Ownership != OwnershipManaged || got.Copies[1].Path != managedPath {
		t.Fatalf("managed copy = %#v", got.Copies[1])
	}
	if got.Copies[0].Identity != got.Copies[1].Identity {
		t.Fatalf("identities differ: %#v", got.Copies)
	}
}

func TestDiscoveryDoesNotInferOwnershipFromName(t *testing.T) {
	managedRoot := "/managed"
	probes := map[Component]Probe{
		ComponentCodex: func(context.Context, ProbeRequest) (ProbeResult, error) {
			return ProbeResult{Found: true, Identity: "unknown-identity"}, nil
		},
	}

	got, err := Discover(context.Background(), DiscoveryInput{
		Candidates: []Candidate{{
			Component: ComponentCodex,
			Path:      managedRoot + "/local-ai-lab/managed/codex",
		}},
		ManagedRoots: []string{managedRoot},
		Managed:      map[Component]string{ComponentCodex: "different-identity"},
		Probes:       probes,
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(got.Copies) != 1 || got.Copies[0].Ownership != OwnershipExternal {
		t.Fatalf("ownership was inferred from name or path: %#v", got.Copies)
	}
}

func TestDiscoveryRequiresProbesAndPropagatesProbeErrors(t *testing.T) {
	_, err := Discover(context.Background(), DiscoveryInput{
		Candidates: []Candidate{{Component: ComponentCodex, Path: "/codex"}},
	})
	if err == nil || !errors.Is(err, ErrProbeUnavailable) && !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("missing probe error = %v", err)
	}

	injected := errors.New("probe failed")
	_, err = Discover(context.Background(), DiscoveryInput{
		Candidates: []Candidate{{Component: ComponentCodex, Path: "/codex"}},
		Probes: map[Component]Probe{
			ComponentCodex: func(context.Context, ProbeRequest) (ProbeResult, error) {
				return ProbeResult{}, injected
			},
		},
	})
	if !errors.Is(err, injected) {
		t.Fatalf("probe error = %v, want %v", err, injected)
	}
}

func TestDiscoveryIsReadOnlyAndDeterministic(t *testing.T) {
	calls := 0
	probe := func(context.Context, ProbeRequest) (ProbeResult, error) {
		calls++
		return ProbeResult{Found: true, Identity: "identity", Version: "1"}, nil
	}
	input := DiscoveryInput{
		Candidates: []Candidate{
			{Component: ComponentCodex, Path: "/z/codex"},
			{Component: ComponentCodex, Path: "/a/codex"},
			{Component: ComponentOllama, Path: "/a/ollama"},
		},
		Probes: map[Component]Probe{
			ComponentCodex:  probe,
			ComponentOllama: probe,
		},
	}

	first, err := Discover(context.Background(), input)
	if err != nil {
		t.Fatalf("first Discover: %v", err)
	}
	second, err := Discover(context.Background(), input)
	if err != nil {
		t.Fatalf("second Discover: %v", err)
	}
	if calls != 6 {
		t.Fatalf("probe calls = %d, want one per candidate per discovery", calls)
	}
	if len(first.Copies) != len(second.Copies) {
		t.Fatalf("discovery is not deterministic: %#v, %#v", first.Copies, second.Copies)
	}
	for index := range first.Copies {
		if !reflect.DeepEqual(first.Copies[index], second.Copies[index]) {
			t.Fatalf("copy %d differs: %#v, %#v", index, first.Copies[index], second.Copies[index])
		}
	}
	if first.Copies[0].Path != "/a/codex" || first.Copies[1].Path != "/z/codex" || first.Copies[2].Path != "/a/ollama" {
		t.Fatalf("discovery order = %#v", first.Copies)
	}
}
