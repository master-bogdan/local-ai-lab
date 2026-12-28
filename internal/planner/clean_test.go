package planner

import (
	"reflect"
	"strings"
	"testing"

	"github.com/master-bogdan/local-ai-lab/internal/inventory"
)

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
