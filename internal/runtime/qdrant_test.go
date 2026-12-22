package runtime_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/master-bogdan/local-ai-lab/internal/config"
	labruntime "github.com/master-bogdan/local-ai-lab/internal/runtime"
)

func TestExistingQdrantRequiresOrderedUpgradesBeforeAnyStart(t *testing.T) {
	root := t.TempDir()
	storage := filepath.Join(root, "qdrant")
	if err := os.MkdirAll(filepath.Join(storage, "collections", "workspace"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, platform := range []string{"linux", "darwin"} {
		installation := config.Installation{Platform: platform, DataDir: root, Services: config.Services{Knowledge: true}}
		for _, plan := range []labruntime.Plan{
			labruntime.StartPlan(installation, labruntime.Infrastructure),
			labruntime.SwitchPlan(installation, labruntime.Images, labruntime.Coding),
			labruntime.KnowledgeStartPlan(installation),
		} {
			upgrades, err := plan.QdrantUpgrades()
			if err != nil || !slices.Equal(upgrades, []string{"1.19.2", "1.20.4"}) {
				t.Fatalf("%s: upgrades = %v, %v", platform, upgrades, err)
			}
			last := plan.Steps[len(plan.Steps)-1]
			if last.Kind != labruntime.WaitHTTP || last.URL != "http://127.0.0.1:6333/readyz" {
				t.Errorf("%s: plan returns before Qdrant is ready for search: %+v", platform, last)
			}
		}
	}
}

func TestQdrantUpgradeRequiresConfirmationAndResumesFromCheckpoint(t *testing.T) {
	root := t.TempDir()
	plan := labruntime.KnowledgeStartPlan(config.Installation{DataDir: root, Platform: "linux"})
	if err := os.MkdirAll(filepath.Join(root, "qdrant", "collections", "legacy"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	if err := (labruntime.CommandExecutor{}).Execute(t.Context(), plan); err == nil || !strings.Contains(err.Error(), "confirmation") {
		t.Fatalf("unconfirmed upgrade reached Docker: %v", err)
	}
	checkpoint := filepath.Join(root, "qdrant", ".local-ai-lab-upgraded-through")
	if _, err := os.Stat(checkpoint); !os.IsNotExist(err) {
		t.Fatalf("unconfirmed upgrade changed the checkpoint: %v", err)
	}
	for _, tc := range []struct {
		version string
		want    []string
	}{
		{"1.19.2", []string{"1.20.4"}},
		{"1.20.4", nil},
	} {
		if err := os.WriteFile(checkpoint, []byte(tc.version+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if versions, err := plan.QdrantUpgrades(); err != nil || !slices.Equal(versions, tc.want) {
			t.Errorf("after %s, upgrades = %v, %v", tc.version, versions, err)
		}
	}
	if err := os.WriteFile(checkpoint, []byte("unknown"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := plan.QdrantUpgrades(); err == nil {
		t.Error("unknown checkpoint must not start a potentially older Qdrant")
	}
}

func TestFreshQdrantStoreNeverRunsOlderImages(t *testing.T) {
	root := t.TempDir()
	plan := labruntime.StartPlan(config.Installation{
		Platform: "linux", DataDir: root, Services: config.Services{Knowledge: true},
	}, labruntime.Infrastructure)
	if versions, err := plan.QdrantUpgrades(); err != nil || len(versions) != 0 {
		t.Fatalf("fresh store needs upgrades %v, %v", versions, err)
	}
	// A Docker failure before first start must leave a retryable store.
	t.Setenv("PATH", t.TempDir())
	if err := (labruntime.CommandExecutor{}).Execute(t.Context(), plan); err == nil || !strings.Contains(err.Error(), "run docker compose up") {
		t.Fatalf("expected direct start with current image: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "qdrant", "collections", "new"), 0o700); err != nil {
		t.Fatal(err)
	}
	if versions, err := plan.QdrantUpgrades(); err != nil || len(versions) != 0 {
		t.Fatalf("current store would be downgraded: %v, %v", versions, err)
	}
}

func TestOtherPlansDoNotTouchExistingQdrantCollections(t *testing.T) {
	installation := config.Installation{Platform: "linux", DataDir: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(installation.DataDir, "qdrant", "collections", "old"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, plan := range []labruntime.Plan{
		labruntime.StartPlan(installation, labruntime.Coding),
		labruntime.OllamaStartPlan(installation),
		labruntime.StopPlan(installation),
		labruntime.StatusPlan(installation),
	} {
		if versions, err := plan.QdrantUpgrades(); err != nil || len(versions) != 0 {
			t.Fatalf("unexpected upgrade %v, %v for %v", versions, err, plan.Steps)
		}
	}
}
