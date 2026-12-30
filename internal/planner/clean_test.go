package planner

import (
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/master-bogdan/local-ai-lab/internal/inventory"
)

func cleanRuntimeEntry(download, disk uint64) inventory.CatalogEntry {
	return inventory.CatalogEntry{ID: "ollama", Component: inventory.ComponentOllama, Name: "Ollama", DownloadBytes: download, DiskBytes: disk}
}

func cleanChatModel(id string, download, disk, minRAM uint64) inventory.CatalogEntry {
	return inventory.CatalogEntry{ID: id, Component: inventory.ComponentChatModel, Name: id, Chat: true, ToolSupport: true, DownloadBytes: download, DiskBytes: disk, MinRAMBytes: minRAM}
}

func testCleanCatalog() []inventory.CatalogEntry {
	return []inventory.CatalogEntry{
		{ID: "ollama", Component: inventory.ComponentOllama, Name: "Ollama", DownloadBytes: 1 << 30, DiskBytes: 2 << 30},
		{ID: "small", Component: inventory.ComponentChatModel, Name: "Small chat", Chat: true, ToolSupport: true, DownloadBytes: 3 << 30, DiskBytes: 3 << 30, MinRAMBytes: 8 << 30},
		{ID: "large", Component: inventory.ComponentChatModel, Name: "Large chat", Chat: true, ToolSupport: true, DownloadBytes: 9 << 30, DiskBytes: 9 << 30, MinRAMBytes: 16 << 30},
		{ID: "embedding", Component: inventory.ComponentEmbedding, Name: "Embedding", Chat: false, DownloadBytes: 1 << 30, DiskBytes: 1 << 30, MinRAMBytes: 0},
	}
}

func TestPlanCleanSelectsSmallestFittingChatModelWithoutGPUGate(t *testing.T) {
	plan := PlanClean(CleanInput{
		RAMBytes:      16 << 30,
		DiskFreeBytes: 20 << 30,
		Catalog:       testCleanCatalog(),
	})

	if plan.Runtime.ID != "ollama" {
		t.Fatalf("runtime = %#v", plan.Runtime)
	}
	if plan.Model.ID != "small" {
		t.Fatalf("model = %#v", plan.Model)
	}
	if plan.DownloadBytes != 4<<30 || plan.RequiredDiskBytes != 5<<30 {
		t.Fatalf("totals = downloads %d, disk %d", plan.DownloadBytes, plan.RequiredDiskBytes)
	}
	if len(plan.Blockers) != 0 {
		t.Fatalf("blockers = %#v", plan.Blockers)
	}
	if len(plan.Dependencies) != 2 {
		t.Fatalf("dependencies = %#v", plan.Dependencies)
	}
}

func TestPlanCleanBlocksWhenRAMIsInsufficient(t *testing.T) {
	plan := PlanClean(CleanInput{
		RAMBytes:      4 << 30,
		DiskFreeBytes: 20 << 30,
		Catalog:       testCleanCatalog(),
	})

	if (plan.Model != inventory.CatalogEntry{}) {
		t.Fatalf("blocked plan selected model %#v", plan.Model)
	}
	if len(plan.Blockers) != 1 || !strings.Contains(plan.Blockers[0], "no lightweight local chat model") {
		t.Fatalf("blockers = %#v", plan.Blockers)
	}
	if plan.DownloadBytes != 1<<30 || plan.RequiredDiskBytes != 2<<30 {
		t.Fatalf("blocked totals = downloads %d, disk %d", plan.DownloadBytes, plan.RequiredDiskBytes)
	}
}

func TestPlanCleanBlocksWhenDiskIsInsufficient(t *testing.T) {
	plan := PlanClean(CleanInput{
		RAMBytes:      8 << 30,
		DiskFreeBytes: 3 << 30,
		Catalog:       testCleanCatalog(),
	})

	if plan.Model.ID != "small" {
		t.Fatalf("disk-blocked plan model = %#v", plan.Model)
	}
	if len(plan.Blockers) != 1 || !strings.Contains(plan.Blockers[0], "insufficient disk") {
		t.Fatalf("blockers = %#v", plan.Blockers)
	}
	if plan.DownloadBytes != 4<<30 || plan.RequiredDiskBytes != 5<<30 || plan.AvailableBytes != 3<<30 {
		t.Fatalf("plan = %#v", plan)
	}
}

func TestPlanCleanIsRepeatable(t *testing.T) {
	in := CleanInput{RAMBytes: 16 << 30, DiskFreeBytes: 20 << 30, Catalog: testCleanCatalog()}
	first := PlanClean(in)
	second := PlanClean(in)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("plans differ: %#v, %#v", first, second)
	}
}

func TestPlanCleanOffersLightweightModelsOn8GiBMachines(t *testing.T) {
	plan := PlanClean(CleanInput{
		RAMBytes:      8 << 30,
		DiskFreeBytes: 64 << 30,
		Catalog:       inventory.Catalog(),
	})
	if len(plan.Blockers) != 0 {
		t.Fatalf("8 GiB machine was blocked: %#v", plan.Blockers)
	}
	if plan.Runtime.ID != "ollama-native" {
		t.Fatalf("runtime = %#v", plan.Runtime)
	}
	if plan.Runtime.DownloadBytes == 0 {
		t.Fatal("native Ollama has no download estimate")
	}
	if plan.Model.ID != "qwen3.5:0.8b" && plan.Model.ID != "qwen3.5:2b" {
		t.Fatalf("model = %#v, want a lightweight Qwen 3.5 choice", plan.Model)
	}
	if plan.DownloadBytes == 0 {
		t.Fatal("clean plan has zero download bytes")
	}
	if plan.RequiredDiskBytes > plan.AvailableBytes {
		t.Fatalf("required disk %d exceeds available %d", plan.RequiredDiskBytes, plan.AvailableBytes)
	}
}

func TestPlanCleanBlocksGenuinelyInsufficientMachines(t *testing.T) {
	// 2 GiB RAM is below every curated chat model minimum.
	ramBlocked := PlanClean(CleanInput{
		RAMBytes:      2 << 30,
		DiskFreeBytes: 64 << 30,
		Catalog:       inventory.Catalog(),
	})
	if len(ramBlocked.Blockers) != 1 || !strings.Contains(ramBlocked.Blockers[0], "no lightweight local chat model") {
		t.Fatalf("memory blockers = %#v", ramBlocked.Blockers)
	}
	if (ramBlocked.Model != inventory.CatalogEntry{}) {
		t.Fatalf("blocked plan selected model %#v", ramBlocked.Model)
	}

	// 1 GiB free disk cannot hold the runtime plus the smallest chat model.
	diskBlocked := PlanClean(CleanInput{
		RAMBytes:      8 << 30,
		DiskFreeBytes: 1 << 30,
		Catalog:       inventory.Catalog(),
	})
	if len(diskBlocked.Blockers) != 1 || !strings.Contains(diskBlocked.Blockers[0], "insufficient disk") {
		t.Fatalf("disk blockers = %#v", diskBlocked.Blockers)
	}
}

func TestPlanCleanDiskFitRankingAndOverflow(t *testing.T) {
	const gib = 1 << 30
	tests := []struct {
		name                  string
		input                 CleanInput
		wantModelID           string
		wantDownloadBytes     uint64
		wantRequiredDisk      uint64
		wantBlockerSubstrings []string
	}{
		{
			name: "skips smallest download when its disk does not fit after runtime",
			input: CleanInput{RAMBytes: 8 * gib, DiskFreeBytes: 4 * gib, Catalog: []inventory.CatalogEntry{
				cleanRuntimeEntry(gib, gib),
				cleanChatModel("bulky", gib, 10*gib, 0),
				cleanChatModel("compact", 2*gib, 2*gib, 0),
			}},
			wantModelID: "compact", wantDownloadBytes: 3 * gib, wantRequiredDisk: 3 * gib,
		},
		{
			name: "exact disk fit counts",
			input: CleanInput{RAMBytes: 8 * gib, DiskFreeBytes: 5 * gib, Catalog: []inventory.CatalogEntry{
				cleanRuntimeEntry(gib, 2*gib),
				cleanChatModel("exact", 3*gib, 3*gib, 0),
			}},
			wantModelID: "exact", wantDownloadBytes: 4 * gib, wantRequiredDisk: 5 * gib,
		},
		{
			name: "ranks feasible models by disk on download tie",
			input: CleanInput{RAMBytes: 8 * gib, DiskFreeBytes: 10 * gib, Catalog: []inventory.CatalogEntry{
				cleanRuntimeEntry(gib, gib),
				cleanChatModel("zeta", 2*gib, 3*gib, 0),
				cleanChatModel("alpha", 2*gib, 2*gib, 0),
			}},
			wantModelID: "alpha", wantDownloadBytes: 3 * gib, wantRequiredDisk: 3 * gib,
		},
		{
			name: "ranks feasible models by ID on download and disk tie",
			input: CleanInput{RAMBytes: 8 * gib, DiskFreeBytes: 10 * gib, Catalog: []inventory.CatalogEntry{
				cleanRuntimeEntry(gib, gib),
				cleanChatModel("beta", 2*gib, 2*gib, 0),
				cleanChatModel("alpha", 2*gib, 2*gib, 0),
			}},
			wantModelID: "alpha", wantDownloadBytes: 3 * gib, wantRequiredDisk: 3 * gib,
		},
		{
			name: "retains ranked preview when no RAM-eligible model fits disk",
			input: CleanInput{RAMBytes: 8 * gib, DiskFreeBytes: 3 * gib, Catalog: []inventory.CatalogEntry{
				cleanRuntimeEntry(gib, 2*gib),
				cleanChatModel("small", 3*gib, 3*gib, 8*gib),
				cleanChatModel("large", 9*gib, 9*gib, 16*gib),
			}},
			wantModelID: "small", wantDownloadBytes: 4 * gib, wantRequiredDisk: 5 * gib,
			wantBlockerSubstrings: []string{"insufficient disk"},
		},
		{
			name: "runtime alone exceeding disk retains preview and blocks",
			input: CleanInput{RAMBytes: 8 * gib, DiskFreeBytes: 5 * gib, Catalog: []inventory.CatalogEntry{
				cleanRuntimeEntry(gib, 10*gib),
				cleanChatModel("zero-disk", gib, 0, 0),
			}},
			wantModelID: "zero-disk", wantDownloadBytes: 2 * gib, wantRequiredDisk: 10 * gib,
			wantBlockerSubstrings: []string{"insufficient disk"},
		},
		{
			name: "missing runtime still selects disk-fitting model",
			input: CleanInput{RAMBytes: 8 * gib, DiskFreeBytes: 5 * gib, Catalog: []inventory.CatalogEntry{
				cleanChatModel("only", 2*gib, 2*gib, 0),
			}},
			wantModelID: "only", wantDownloadBytes: 2 * gib, wantRequiredDisk: 2 * gib,
			wantBlockerSubstrings: []string{"native Ollama runtime is unavailable"},
		},
		{
			name: "missing runtime retains preview when disk does not fit",
			input: CleanInput{RAMBytes: 8 * gib, DiskFreeBytes: 5 * gib, Catalog: []inventory.CatalogEntry{
				cleanChatModel("only", 2*gib, 10*gib, 0),
			}},
			wantModelID: "only", wantDownloadBytes: 2 * gib, wantRequiredDisk: 10 * gib,
			wantBlockerSubstrings: []string{"native Ollama runtime is unavailable", "insufficient disk"},
		},
		{
			name: "low RAM keeps blocker and selects no model",
			input: CleanInput{RAMBytes: 4 * gib, DiskFreeBytes: 20 * gib, Catalog: []inventory.CatalogEntry{
				cleanRuntimeEntry(gib, 2*gib),
				cleanChatModel("needs-more", 2*gib, 2*gib, 16*gib),
			}},
			wantDownloadBytes: gib, wantRequiredDisk: 2 * gib,
			wantBlockerSubstrings: []string{"no lightweight local chat model"},
		},
		{
			name: "disk-overflow model cannot fit even when saturated total equals available",
			input: CleanInput{RAMBytes: 8 * gib, DiskFreeBytes: math.MaxUint64, Catalog: []inventory.CatalogEntry{
				cleanRuntimeEntry(gib, math.MaxUint64),
				cleanChatModel("overflowing", gib, 1, 0),
				cleanChatModel("fits", 2*gib, 0, 0),
			}},
			wantModelID: "fits", wantDownloadBytes: 3 * gib, wantRequiredDisk: math.MaxUint64,
		},
		{
			name: "disk-overflow preview saturates and blocks",
			input: CleanInput{RAMBytes: 8 * gib, DiskFreeBytes: math.MaxUint64, Catalog: []inventory.CatalogEntry{
				cleanRuntimeEntry(gib, math.MaxUint64),
				cleanChatModel("overflowing", gib, 1, 0),
			}},
			wantModelID: "overflowing", wantDownloadBytes: 2 * gib, wantRequiredDisk: math.MaxUint64,
			wantBlockerSubstrings: []string{"insufficient disk"},
		},
		{
			name: "download overflow saturates and blocks despite disk fit",
			input: CleanInput{RAMBytes: 8 * gib, DiskFreeBytes: 10 * gib, Catalog: []inventory.CatalogEntry{
				cleanRuntimeEntry(math.MaxUint64, gib),
				cleanChatModel("small", gib, gib, 0),
			}},
			wantModelID: "small", wantDownloadBytes: math.MaxUint64, wantRequiredDisk: 2 * gib,
			wantBlockerSubstrings: []string{"overflow"},
		},
		{
			name: "download and disk overflow saturate and block",
			input: CleanInput{RAMBytes: 8 * gib, DiskFreeBytes: math.MaxUint64, Catalog: []inventory.CatalogEntry{
				cleanRuntimeEntry(math.MaxUint64, math.MaxUint64),
				cleanChatModel("overflowing", gib, 1, 0),
			}},
			wantModelID: "overflowing", wantDownloadBytes: math.MaxUint64, wantRequiredDisk: math.MaxUint64,
			wantBlockerSubstrings: []string{"insufficient disk", "overflow"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			before := append([]inventory.CatalogEntry(nil), test.input.Catalog...)
			plan := PlanClean(test.input)
			if !reflect.DeepEqual(before, test.input.Catalog) {
				t.Fatalf("input catalog mutated: before %#v, after %#v", before, test.input.Catalog)
			}
			if plan.Model.ID != test.wantModelID {
				t.Fatalf("model = %#v, want ID %q", plan.Model, test.wantModelID)
			}
			if plan.DownloadBytes != test.wantDownloadBytes || plan.RequiredDiskBytes != test.wantRequiredDisk {
				t.Fatalf("totals = downloads %d, disk %d; want downloads %d, disk %d", plan.DownloadBytes, plan.RequiredDiskBytes, test.wantDownloadBytes, test.wantRequiredDisk)
			}
			if len(plan.Blockers) != len(test.wantBlockerSubstrings) {
				t.Fatalf("blockers = %#v, want %d blockers matching %q", plan.Blockers, len(test.wantBlockerSubstrings), test.wantBlockerSubstrings)
			}
			for _, substring := range test.wantBlockerSubstrings {
				found := false
				for _, blocker := range plan.Blockers {
					if strings.Contains(blocker, substring) {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("blockers = %#v, want one containing %q", plan.Blockers, substring)
				}
			}
		})
	}
}
