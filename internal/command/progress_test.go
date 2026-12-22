package command

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/master-bogdan/local-ai-lab/internal/config"
	labruntime "github.com/master-bogdan/local-ai-lab/internal/runtime"
	"github.com/master-bogdan/local-ai-lab/internal/ui"
)

func TestQdrantUpgradeReviewDefaultsToCancel(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "qdrant", "collections", "workspace"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	var output bytes.Buffer
	executor := interactivePlanExecutor{terminal: ui.NewTerminal(strings.NewReader("\r"), &output)}
	plan := labruntime.KnowledgeStartPlan(config.Installation{DataDir: root, Platform: "linux"})
	if err := executor.Execute(t.Context(), plan); !errors.Is(err, ui.ErrInterrupted) {
		t.Fatalf("default selection should cancel the upgrade: %v", err)
	}
	for _, want := range []string{"Qdrant", "1.19.2", "1.20.4", "backup"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("upgrade review missing %q", want)
		}
	}
}

func TestPlanPresentationNamesUserOperation(t *testing.T) {
	installation := config.Installation{Platform: "linux"}
	tests := []struct {
		name, wantTitle, wantSuccess string
		plan                         labruntime.Plan
	}{
		{name: "install", plan: labruntime.InstallPlan(config.Installation{Platform: "linux", Models: []string{"qwen3.5:9b"}}), wantTitle: "Install Local AI Lab", wantSuccess: "Installation complete"},
		{name: "model", plan: labruntime.ModelPullPlan(installation, "qwen3.5:9b"), wantTitle: "Download qwen3.5:9b", wantSuccess: "Model ready"},
		{name: "start", plan: labruntime.StartPlan(installation, labruntime.Coding), wantTitle: "Start coding workload", wantSuccess: "Coding workload running"},
		{name: "status", plan: labruntime.StatusPlan(installation), wantTitle: "Service status", wantSuccess: "Status refreshed"},
		{name: "logs", plan: labruntime.LogsPlan(installation), wantTitle: "Service logs", wantSuccess: "Log stream closed"},
		{name: "stop", plan: labruntime.StopPlan(installation), wantTitle: "Stop services", wantSuccess: "Services stopped"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			title, success := planPresentation(test.plan)
			if title != test.wantTitle || success != test.wantSuccess {
				t.Fatalf("presentation = %q / %q, want %q / %q", title, success, test.wantTitle, test.wantSuccess)
			}
		})
	}
}
