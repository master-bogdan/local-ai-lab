package command

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/master-bogdan/local-ai-lab/internal/hardware"
	"github.com/master-bogdan/local-ai-lab/internal/inventory"
	"github.com/master-bogdan/local-ai-lab/internal/planner"
	"github.com/master-bogdan/local-ai-lab/internal/ui"
)

type enginePrompt interface {
	Select(label string, options []ui.Option, defaultValue string) (string, error)
	Review(title, subtitle, body, confirmLabel string, dangerous bool) (bool, error)
	Input(label, defaultValue string) (string, error)
}

func (r Runner) engine(ctx context.Context, args []string) error {
	if len(args) == 2 && args[0] == "offline" {
		switch args[1] {
		case "existing":
			return r.engineOfflineExisting()
		case "clean":
			return r.engineOfflineClean()
		default:
			return fmt.Errorf("unknown offline engine example %q", args[1])
		}
	}
	if len(args) != 0 {
		return fmt.Errorf("unknown engine arguments; use local-ai-lab engine or local-ai-lab engine offline existing|clean")
	}
	return r.engineMenu(ctx, r.prompt)
}

func engineMenuOptions() []ui.Option {
	return []ui.Option{
		{Label: "Existing Ollama + Codex", Description: "Preview reuse with zero downloads", Value: "existing"},
		{Label: "Clean CPU-only laptop", Description: "Preview native Ollama and one fitting chat model", Value: "clean"},
		{Label: "Exit", Description: "Return without changing the host", Value: "exit"},
	}
}

func (r Runner) engineMenu(_ context.Context, prompt enginePrompt) error {
	for {
		choice, err := prompt.Select("Engine foundation", engineMenuOptions(), "existing")
		if errors.Is(err, ui.ErrInterrupted) {
			return nil
		}
		if err != nil {
			return err
		}
		switch choice {
		case "existing":
			if err := r.engineExistingPreview(prompt); err != nil && !errors.Is(err, ui.ErrInterrupted) {
				return err
			}
		case "clean":
			if err := r.engineCleanPreview(prompt, r.engineResources); err != nil && !errors.Is(err, ui.ErrInterrupted) {
				return err
			}
		case "exit":
			return nil
		default:
			return fmt.Errorf("unknown engine choice %q", choice)
		}
	}
}

func (r Runner) engineResources(_ context.Context) (uint64, uint64, error) {
	report, err := hardware.NewDetector(hardware.HostSystem{}).Detect(context.Background(), r.layout.DefaultDataDir)
	if err != nil {
		return 0, 0, err
	}
	return report.MemoryBytes, report.DiskBytes, nil
}

func (r Runner) engineExistingPreview(prompt enginePrompt) error {
	in := planner.Input{
		Endpoint:      "127.0.0.1:11434",
		CodexPath:     "/usr/local/bin/codex",
		LabRoot:       r.layout.DefaultDataDir,
		Model:         "qwen3.5:4b",
		ContextTokens: 0,
	}
	var err error
	if in.Endpoint, err = prompt.Input("Ollama endpoint", in.Endpoint); err != nil {
		return err
	}
	if in.CodexPath, err = prompt.Input("Personal Codex executable", in.CodexPath); err != nil {
		return err
	}
	if in.LabRoot, err = prompt.Input("Private Lab root", in.LabRoot); err != nil {
		return err
	}
	if in.Model, err = prompt.Input("Installed local model", in.Model); err != nil {
		return err
	}
	contextText, err := prompt.Input("Model context tokens (0 = unknown)", "0")
	if err != nil {
		return err
	}
	if in.ContextTokens, err = strconv.Atoi(contextText); err != nil {
		return errors.New("context tokens must be a decimal number")
	}
	in.Running, in.Compatible, in.Local, in.Tools = true, true, true, true

	plan, err := planner.PlanCodex(in)
	if err != nil {
		r.terminal.Warn("Existing Ollama + Codex preview blocked: %v", err)
		return nil
	}
	body := engineExistingBody(plan, in.LabRoot)
	confirmed, err := prompt.Review(
		"Existing Ollama + Codex",
		"Preview only; no host changes will be made",
		body,
		"Continue",
		false,
	)
	if err != nil {
		return err
	}
	if !confirmed {
		return ui.ErrInterrupted
	}
	r.terminal.Info("Preview acknowledged. No downloads, services, settings or Git state were changed.")
	return nil
}

func (r Runner) engineCleanPreview(prompt enginePrompt, resources func(context.Context) (uint64, uint64, error)) error {
	ramBytes, diskBytes, err := resources(context.Background())
	if err != nil {
		return err
	}
	labRoot := r.layout.DefaultDataDir
	if labRoot, err = prompt.Input("Private Lab root", labRoot); err != nil {
		return err
	}
	plan := planner.PlanClean(planner.CleanInput{
		RAMBytes:      ramBytes,
		DiskFreeBytes: diskBytes,
		Catalog:       inventory.Catalog(),
	})
	body := engineCleanBody(plan, labRoot)
	if len(plan.Blockers) > 0 {
		r.terminal.Warn("Clean CPU-only preview blocked:\n%s", strings.Join(plan.Blockers, "\n"))
		return nil
	}
	confirmed, err := prompt.Review(
		"Clean CPU-only laptop",
		"Preview only; no host changes will be made",
		body,
		"Continue",
		false,
	)
	if err != nil {
		return err
	}
	if !confirmed {
		return ui.ErrInterrupted
	}
	r.terminal.Info("Preview acknowledged. No downloads, services, settings or Git state were changed.")
	return nil
}

func engineExistingBody(plan planner.Plan, labRoot string) string {
	var body strings.Builder
	body.WriteString("Ollama       reuse " + plan.Endpoint + "\n")
	body.WriteString("Codex        reuse " + plan.CodexPath + "\n")
	body.WriteString("Model        " + plan.Model + "\n")
	body.WriteString("Lab settings " + plan.CodexHome + "\n")
	body.WriteString("Downloads    0\n")
	body.WriteString("Docker       not used\n")
	body.WriteString("GPU gate     none\n")
	if plan.WarnContext {
		body.WriteString("Context      warning: fewer than 65536 tokens or unknown\n")
	} else {
		body.WriteString("Context      65536 tokens or more\n")
	}
	body.WriteString("Lab root     " + labRoot)
	return body.String()
}

func engineCleanBody(plan planner.CleanPlan, labRoot string) string {
	var body strings.Builder
	body.WriteString("Runtime      " + plan.Runtime.Name + " " + plan.Runtime.Version + "\n")
	if plan.Model.ID == "" {
		body.WriteString("Model        blocked\n")
	} else {
		body.WriteString("Model        " + plan.Model.Name + " " + plan.Model.Version + "\n")
	}
	body.WriteString("Lab root     " + labRoot + "\n")
	body.WriteString("Downloads    " + engineFormatBytes(plan.DownloadBytes) + "\n")
	body.WriteString("Disk needed  " + engineFormatBytes(plan.RequiredDiskBytes) + "\n")
	body.WriteString("Disk free    " + engineFormatBytes(plan.AvailableBytes) + "\n")
	body.WriteString("Docker       not used\n")
	body.WriteString("GPU gate     none\n")
	body.WriteString("Dependencies " + strings.Join(plan.Dependencies, ", ") + "\n")
	if len(plan.Blockers) > 0 {
		body.WriteString("Blockers     " + strings.Join(plan.Blockers, "; "))
	}
	return body.String()
}

func (r Runner) engineOfflineExisting() error {
	plan, err := planner.PlanCodex(planner.Input{
		Endpoint:      "127.0.0.1:11434",
		CodexPath:     "/opt/example/bin/codex",
		LabRoot:       "/srv/example/local-ai-lab",
		Model:         "qwen3.5:4b",
		Running:       true,
		Compatible:    true,
		Local:         true,
		Tools:         true,
		ContextTokens: 65536,
	})
	if err != nil {
		return err
	}
	r.terminal.Heading("Offline example · existing Ollama + Codex")
	r.terminal.Info("%s", engineExistingBody(plan, "/srv/example/local-ai-lab"))
	return nil
}

func (r Runner) engineOfflineClean() error {
	plan := planner.PlanClean(planner.CleanInput{
		RAMBytes:      16 * hardware.GiB,
		DiskFreeBytes: 20 * hardware.GiB,
		Catalog:       inventory.Catalog(),
	})
	r.terminal.Heading("Offline example · clean CPU-only laptop")
	r.terminal.Info("%s", engineCleanBody(plan, "/srv/example/local-ai-lab"))
	return nil
}

func engineFormatBytes(bytes uint64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	units := []string{"KiB", "MiB", "GiB", "TiB"}
	value := float64(bytes)
	index := -1
	for value >= unit && index < len(units)-1 {
		value /= unit
		index++
	}
	return fmt.Sprintf("%.1f %s", value, units[index])
}
