package command

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"slices"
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

// engineProbes carries the read-only discovery probes used by the interactive
// previews. They are injectable for tests; the defaults never write to the host.
type engineProbes struct {
	Ollama inventory.Probe
	Codex  inventory.Probe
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
	if len(args) >= 1 && args[0] == "discover" {
		endpoint := ""
		switch len(args) {
		case 1:
			// valid, endpoint is ""
		case 2:
			if args[1] == "" {
				return fmt.Errorf("discover requires a non-empty endpoint")
			}
			endpoint = args[1]
		default:
			return fmt.Errorf("unknown engine arguments; use local-ai-lab engine or local-ai-lab engine offline existing|clean|discover [host:port]")
		}
		return r.engineDiscover(ctx, endpoint, nil)
	}
	if len(args) != 0 {
		return fmt.Errorf("unknown engine arguments; use local-ai-lab engine or local-ai-lab engine offline existing|clean|discover [host:port]")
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

func (r Runner) engineMenu(ctx context.Context, prompt enginePrompt) error {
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
			if err := r.engineExistingPreview(ctx, prompt); err != nil && !errors.Is(err, ui.ErrInterrupted) {
				return err
			}
		case "clean":
			if err := r.engineCleanPreview(ctx, prompt, r.resources); err != nil && !errors.Is(err, ui.ErrInterrupted) {
				return err
			}
		case "exit":
			return nil
		default:
			return fmt.Errorf("unknown engine choice %q", choice)
		}
	}
}

func (r Runner) engineResources(_ context.Context, path string) (uint64, uint64, error) {
	report, err := hardware.NewDetector(hardware.HostSystem{}).Detect(context.Background(), path)
	if err != nil {
		return 0, 0, err
	}
	return report.MemoryBytes, report.DiskBytes, nil
}

func (r Runner) engineExistingPreview(ctx context.Context, prompt enginePrompt) error {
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
	if err := r.engineDiscoverExisting(ctx, &in); err != nil {
		r.terminal.Warn("Existing Ollama + Codex preview blocked: %v", err)
		return nil
	}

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

func (r Runner) engineCleanPreview(ctx context.Context, prompt enginePrompt, resources func(context.Context, string) (uint64, uint64, error)) error {
	labRoot := r.layout.DefaultDataDir
	var err error
	if labRoot, err = prompt.Input("Private Lab root", labRoot); err != nil {
		return err
	}
	// Query memory and free disk for the chosen destination after path selection.
	ramBytes, diskBytes, err := resources(ctx, labRoot)
	if err != nil {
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

func (r Runner) engineDiscoverExisting(ctx context.Context, in *planner.Input) error {
	probes := make(map[inventory.Component]inventory.Probe, 2)
	if r.probes.Ollama != nil {
		probes[inventory.ComponentOllama] = r.probes.Ollama
	}
	if r.probes.Codex != nil {
		probes[inventory.ComponentCodex] = r.probes.Codex
	}
	found, err := inventory.Discover(ctx, inventory.DiscoveryInput{
		Endpoint: in.Endpoint,
		Model:    in.Model,
		Candidates: []inventory.Candidate{
			{Component: inventory.ComponentOllama, Path: in.Endpoint},
			{Component: inventory.ComponentCodex, Path: in.CodexPath},
		},
		Probes: probes,
	})
	if err != nil {
		return err
	}
	for _, discovered := range found.Copies {
		switch discovered.Entry.Component {
		case inventory.ComponentOllama:
			in.Running = true
			in.Local = slices.Contains(discovered.Models, in.Model)
			in.Tools = discovered.Tools
		case inventory.ComponentCodex:
			in.Compatible = discovered.Compatible
		}
	}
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
	body.WriteString("Downloads    " + engineFormatBytes(plan.DownloadBytes) + " (estimated)\n")
	body.WriteString("Disk needed  " + engineFormatBytes(plan.RequiredDiskBytes) + " (estimated)\n")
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

func (r Runner) engineDiscover(ctx context.Context, endpoint string, client *http.Client) error {
	cliPath, _ := exec.LookPath("ollama")
	in := inventory.NativeInput{
		Endpoint: endpoint,
		CLIPath:  cliPath,
		Client:   client,
	}

	report, err := inventory.DiscoverNative(ctx, in)
	if err != nil {
		return err
	}

	r.terminal.Heading("Ollama discovery")
	r.terminal.Info("Status:         %s", report.Status)
	r.terminal.Info("Recommendation: %s", report.Recommendation)
	r.terminal.Info("Endpoint:       %s", report.Endpoint)
	r.terminal.Info("Version:        %s", report.Version)
	r.terminal.Info("CLI Ownership:  %s", report.Ownership)
	if report.CLIPath != "" {
		r.terminal.Info("CLI Path:       %s", report.CLIPath)
	}
	if len(report.Models) > 0 {
		r.terminal.Info("Models:         %s", strings.Join(report.Models, ", "))
	}

	return nil
}
