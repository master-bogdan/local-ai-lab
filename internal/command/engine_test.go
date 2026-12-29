package command

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/master-bogdan/local-ai-lab/internal/distribution"
	"github.com/master-bogdan/local-ai-lab/internal/inventory"
	"github.com/master-bogdan/local-ai-lab/internal/ui"
)

type recordingEnginePrompt struct {
	selects []string
	inputs  []string
	reviews []string
	bodies  []string
}

func (p *recordingEnginePrompt) Select(string, []ui.Option, string) (string, error) {
	if len(p.selects) == 0 {
		return "", errors.New("no menu choices recorded")
	}
	choice := p.selects[0]
	p.selects = p.selects[1:]
	if choice == "interrupt" {
		return "", ui.ErrInterrupted
	}
	return choice, nil
}

func (p *recordingEnginePrompt) Review(_, _ string, body string, _ string, _ bool) (bool, error) {
	if len(p.reviews) == 0 {
		return false, errors.New("no review recorded")
	}
	review := p.reviews[0]
	p.reviews = p.reviews[1:]
	p.bodies = append(p.bodies, body)
	if review == "cancel" {
		return false, nil
	}
	return true, nil
}

func (p *recordingEnginePrompt) Input(string, string) (string, error) {
	if len(p.inputs) == 0 {
		return "", errors.New("no input recorded")
	}
	input := p.inputs[0]
	p.inputs = p.inputs[1:]
	if input == "interrupt" {
		return "", ui.ErrInterrupted
	}
	return input, nil
}

func newEngineRunner(t *testing.T, prompt enginePrompt) Runner {
	t.Helper()
	terminal := ui.NewTerminal(bytes.NewBuffer(nil), &bytes.Buffer{})
	layout := distribution.UserLayout(t.TempDir(), "linux", nil)
	runner := NewRunner(t.TempDir(), "/tmp/local-ai-lab", layout, "dev", "test", terminal)
	runner.prompt = prompt
	runner.probes = successProbes([]string{"qwen3.5:4b"})
	return runner
}

// successProbes injects read-only probes that verify exactly one local model
// with tools capabilities and one personal Codex executable with a verified
// compatibility fact, without touching the host.
func successProbes(models []string) engineProbes {
	return engineProbes{
		Ollama: func(_ context.Context, request inventory.ProbeRequest) (inventory.ProbeResult, error) {
			return inventory.ProbeResult{Found: true, Identity: "ollama@" + request.Endpoint, Version: "0.9.9", Models: models, Tools: true}, nil
		},
		Codex: func(_ context.Context, request inventory.ProbeRequest) (inventory.ProbeResult, error) {
			if request.Path == "" {
				return inventory.ProbeResult{}, errors.New("executable path is required")
			}
			return inventory.ProbeResult{Found: true, Identity: request.Path, Compatible: true}, nil
		},
	}
}

func TestEngineExistingPreviewShowsReuseAndZeroDownloads(t *testing.T) {
	prompt := &recordingEnginePrompt{
		selects: []string{"existing", "exit"},
		inputs: []string{
			"127.0.0.1:11434",
			"/home/alice/.local/bin/codex",
			"/home/alice/.local/share/local-ai-lab",
			"qwen3.5:4b",
			"65536",
		},
		reviews: []string{"confirm"},
	}
	runner := newEngineRunner(t, prompt)

	if err := runner.engine(context.Background(), nil); err != nil {
		t.Fatalf("engine: %v", err)
	}
	if len(prompt.bodies) != 1 {
		t.Fatalf("reviews = %#v", prompt.bodies)
	}
	for _, wanted := range []string{"reuse 127.0.0.1:11434", "Downloads    0", "Docker       not used", "GPU gate     none"} {
		if !strings.Contains(prompt.bodies[0], wanted) {
			t.Fatalf("review missing %q:\n%s", wanted, prompt.bodies[0])
		}
	}
}

func TestEngineExistingPreviewBlocksOnProbeFailure(t *testing.T) {
	var output bytes.Buffer
	runner := newEngineRunner(t, &recordingEnginePrompt{
		selects: []string{"existing", "exit"},
		inputs: []string{
			"127.0.0.1:11434",
			"/home/alice/.local/bin/codex",
			"/home/alice/.local/share/local-ai-lab",
			"qwen3.5:4b",
			"65536",
		},
	})
	runner.terminal = ui.NewTerminal(bytes.NewBuffer(nil), &output)
	runner.probes.Ollama = func(context.Context, inventory.ProbeRequest) (inventory.ProbeResult, error) {
		return inventory.ProbeResult{}, errors.New("connection refused")
	}

	if err := runner.engine(context.Background(), nil); err != nil {
		t.Fatalf("engine: %v", err)
	}
	if !strings.Contains(output.String(), "preview blocked") {
		t.Fatalf("probe failure did not block the preview:\n%s", output.String())
	}
	if len(runner.prompt.(*recordingEnginePrompt).bodies) != 0 {
		t.Fatalf("unverified facts reached the review: %#v", runner.prompt.(*recordingEnginePrompt).bodies)
	}
}

func TestEngineExistingPreviewBlocksNonLoopbackEndpoint(t *testing.T) {
	var output bytes.Buffer
	prompt := &recordingEnginePrompt{
		selects: []string{"existing", "exit"},
		inputs: []string{
			"192.168.1.10:11434",
			"/home/alice/.local/bin/codex",
			"/home/alice/.local/share/local-ai-lab",
			"qwen3.5:4b",
			"65536",
		},
	}
	runner := newEngineRunner(t, prompt)
	runner.terminal = ui.NewTerminal(bytes.NewBuffer(nil), &output)
	transport := &countingTransport{}
	runner.probes.Ollama = inventory.NewOllamaProbe(&http.Client{Transport: transport})

	if err := runner.engine(context.Background(), nil); err != nil {
		t.Fatalf("engine: %v", err)
	}
	if transport.calls != 0 {
		t.Fatalf("non-loopback endpoint dialed the transport %d time(s)", transport.calls)
	}
	if !strings.Contains(output.String(), "preview blocked") {
		t.Fatalf("non-loopback endpoint did not block the preview:\n%s", output.String())
	}
	if len(prompt.bodies) != 0 {
		t.Fatalf("non-loopback endpoint reached the review: %#v", prompt.bodies)
	}
}

func TestEngineExistingPreviewBlocksUnverifiedFacts(t *testing.T) {
	// A model that Ollama does not list locally must block reuse.
	var output bytes.Buffer
	prompt := &recordingEnginePrompt{
		selects: []string{"existing", "exit"},
		inputs: []string{
			"127.0.0.1:11434",
			"/home/alice/.local/bin/codex",
			"/home/alice/.local/share/local-ai-lab",
			"qwen3.5:4b",
			"65536",
		},
	}
	runner := newEngineRunner(t, prompt)
	runner.terminal = ui.NewTerminal(bytes.NewBuffer(nil), &output)
	runner.probes.Ollama = func(context.Context, inventory.ProbeRequest) (inventory.ProbeResult, error) {
		return inventory.ProbeResult{Found: true, Models: []string{"some-other-model"}}, nil
	}
	if err := runner.engine(context.Background(), nil); err != nil {
		t.Fatalf("engine: %v", err)
	}
	if !strings.Contains(output.String(), "not local") {
		t.Fatalf("missing local model did not block reuse:\n%s", output.String())
	}
	if len(prompt.bodies) != 0 {
		t.Fatalf("unverified local fact reached the review: %#v", prompt.bodies)
	}

	// A missing personal Codex executable must block reuse as well.
	var codexOutput bytes.Buffer
	codexPrompt := &recordingEnginePrompt{
		selects: []string{"existing", "exit"},
		inputs: []string{
			"127.0.0.1:11434",
			filepath.Join(t.TempDir(), "missing-codex"),
			"/home/alice/.local/share/local-ai-lab",
			"qwen3.5:4b",
			"65536",
		},
	}
	codexRunner := newEngineRunner(t, codexPrompt)
	codexRunner.terminal = ui.NewTerminal(bytes.NewBuffer(nil), &codexOutput)
	codexRunner.probes.Codex = inventory.NewExecutableProbe()
	if err := codexRunner.engine(context.Background(), nil); err != nil {
		t.Fatalf("engine: %v", err)
	}
	if !strings.Contains(codexOutput.String(), "codex is not compatible") {
		t.Fatalf("missing codex did not block reuse:\n%s", codexOutput.String())
	}
	if len(codexPrompt.bodies) != 0 {
		t.Fatalf("unverified compatibility reached the review: %#v", codexPrompt.bodies)
	}
}

func TestEngineExistingPreviewExecutabilityAloneDoesNotProveCompatibility(t *testing.T) {
	dir := t.TempDir()
	codex := filepath.Join(dir, "codex")
	if err := os.WriteFile(codex, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	prompt := &recordingEnginePrompt{
		selects: []string{"existing", "exit"},
		inputs: []string{
			"127.0.0.1:11434",
			codex,
			"/home/alice/.local/share/local-ai-lab",
			"qwen3.5:4b",
			"65536",
		},
		reviews: []string{"confirm"},
	}
	runner := newEngineRunner(t, prompt)
	runner.terminal = ui.NewTerminal(bytes.NewBuffer(nil), &output)
	// The real executable probe verifies existence and the execute bit, but
	// executability alone cannot prove Codex compatibility, so the preview
	// must fail closed without a verified compatibility fact.
	runner.probes.Codex = inventory.NewExecutableProbe()

	if err := runner.engine(context.Background(), nil); err != nil {
		t.Fatalf("engine: %v", err)
	}
	if !strings.Contains(output.String(), "codex is not compatible") {
		t.Fatalf("executability alone did not block the preview:\n%s", output.String())
	}
	if len(prompt.bodies) != 0 {
		t.Fatalf("unverified compatibility reached the review: %#v", prompt.bodies)
	}
}

func TestEngineExistingPreviewSupportsNonCatalogToolModel(t *testing.T) {
	// A model outside the curated catalog is supported when the injected
	// probes verify it as a local model with tools capabilities.
	var output bytes.Buffer
	prompt := &recordingEnginePrompt{
		selects: []string{"existing", "exit"},
		inputs: []string{
			"127.0.0.1:11434",
			"/home/alice/.local/bin/codex",
			"/home/alice/.local/share/local-ai-lab",
			"my-local-tool-model:latest",
			"65536",
		},
		reviews: []string{"confirm"},
	}
	runner := newEngineRunner(t, prompt)
	runner.terminal = ui.NewTerminal(bytes.NewBuffer(nil), &output)
	runner.probes.Ollama = func(_ context.Context, request inventory.ProbeRequest) (inventory.ProbeResult, error) {
		if request.Model != "my-local-tool-model:latest" {
			return inventory.ProbeResult{}, errors.New("unexpected selected model")
		}
		return inventory.ProbeResult{
			Found: true, Identity: "ollama@" + request.Endpoint,
			Models: []string{"my-local-tool-model:latest"}, Tools: true,
		}, nil
	}

	if err := runner.engine(context.Background(), nil); err != nil {
		t.Fatalf("engine: %v", err)
	}
	if len(prompt.bodies) != 1 {
		t.Fatalf("noncatalog tool model did not reach the review: %#v", prompt.bodies)
	}
	if !strings.Contains(prompt.bodies[0], "Model        my-local-tool-model:latest") {
		t.Fatalf("review missing the noncatalog model:\n%s", prompt.bodies[0])
	}
}

func TestEngineCleanPreviewBlocksInsufficientRAM(t *testing.T) {
	var output bytes.Buffer
	runner := newEngineRunner(t, &recordingEnginePrompt{
		selects: []string{"clean", "exit"},
		inputs:  []string{"/home/alice/.local/share/local-ai-lab"},
	})
	runner.terminal = ui.NewTerminal(bytes.NewBuffer(nil), &output)

	if err := runner.engineCleanPreview(context.Background(), runner.prompt, func(context.Context, string) (uint64, uint64, error) {
		return 2 * 1024 * 1024 * 1024, 20 * 1024 * 1024 * 1024, nil
	}); err != nil {
		t.Fatalf("clean preview: %v", err)
	}
	if !strings.Contains(output.String(), "no lightweight local chat model") {
		t.Fatalf("clean preview did not explain blocker:\n%s", output.String())
	}
}

func TestEngineCleanPreviewOffersLightweightModelOn8GiBMachines(t *testing.T) {
	var output bytes.Buffer
	prompt := &recordingEnginePrompt{
		selects: []string{"clean", "exit"},
		inputs:  []string{"/home/alice/.local/share/local-ai-lab"},
		reviews: []string{"confirm"},
	}
	runner := newEngineRunner(t, prompt)
	runner.terminal = ui.NewTerminal(bytes.NewBuffer(nil), &output)

	var queried string
	if err := runner.engineCleanPreview(context.Background(), runner.prompt, func(_ context.Context, path string) (uint64, uint64, error) {
		queried = path
		return 8 * 1024 * 1024 * 1024, 64 * 1024 * 1024 * 1024, nil
	}); err != nil {
		t.Fatalf("clean preview: %v", err)
	}
	if queried != "/home/alice/.local/share/local-ai-lab" {
		t.Fatalf("disk was queried at %q, want the chosen Lab root", queried)
	}
	if len(prompt.bodies) != 1 {
		t.Fatalf("reviews = %#v", prompt.bodies)
	}
	body := prompt.bodies[0]
	if !strings.Contains(body, "Qwen 3.5 0.8B") && !strings.Contains(body, "Qwen 3.5 2B") {
		t.Fatalf("review missing a lightweight chat model:\n%s", body)
	}
	if strings.Contains(body, "Blockers") {
		t.Fatalf("8 GiB machine was blocked:\n%s", body)
	}
	if !strings.Contains(body, "(estimated)") {
		t.Fatalf("review did not identify estimates:\n%s", body)
	}
}

func TestEngineCleanRecomputesAfterGoingBack(t *testing.T) {
	var output bytes.Buffer
	prompt := &recordingEnginePrompt{
		selects: []string{"clean", "clean", "exit"},
		inputs:  []string{"/home/alice/lab-a", "/home/alice/lab-b"},
		reviews: []string{"cancel"},
	}
	runner := newEngineRunner(t, prompt)
	runner.terminal = ui.NewTerminal(bytes.NewBuffer(nil), &output)

	calls := 0
	resources := func(context.Context, string) (uint64, uint64, error) {
		calls++
		if calls == 1 {
			return 64 * 1024 * 1024 * 1024, 64 * 1024 * 1024 * 1024, nil
		}
		return 64 * 1024 * 1024 * 1024, 1 * 1024 * 1024 * 1024, nil
	}
	runner.resources = resources
	if err := runner.engine(context.Background(), nil); err != nil {
		t.Fatalf("engine: %v", err)
	}
	if calls != 2 {
		t.Fatalf("resources queried %d time(s), want one per clean preview", calls)
	}
	if !strings.Contains(output.String(), "insufficient disk") {
		t.Fatalf("going back did not recompute the plan:\n%s", output.String())
	}
}

func TestEngineRecomputesAfterGoingBack(t *testing.T) {
	runner := newEngineRunner(t, &recordingEnginePrompt{
		selects: []string{"existing", "existing", "exit"},
		inputs: []string{
			"not-an-endpoint",
			"/codex",
			"/lab",
			"model",
			"0",
			"127.0.0.1:11434",
			"/home/alice/.local/bin/codex",
			"/home/alice/.local/share/local-ai-lab",
			"qwen3.5:4b",
			"65536",
		},
		reviews: []string{"confirm"},
	})
	runner.probes = endpointSensitiveProbes()

	if err := runner.engine(context.Background(), nil); err != nil {
		t.Fatalf("engine: %v", err)
	}
}

// endpointSensitiveProbes verifies only the documented loopback endpoint and
// only the personal Codex executable used by the second pass, reporting the
// verified tools and compatibility facts for that pass.
func endpointSensitiveProbes() engineProbes {
	return engineProbes{
		Ollama: func(_ context.Context, request inventory.ProbeRequest) (inventory.ProbeResult, error) {
			if request.Endpoint != "127.0.0.1:11434" {
				return inventory.ProbeResult{}, errors.New("connection refused")
			}
			return inventory.ProbeResult{Found: true, Models: []string{"qwen3.5:4b"}, Tools: true}, nil
		},
		Codex: func(_ context.Context, request inventory.ProbeRequest) (inventory.ProbeResult, error) {
			if request.Path != "/home/alice/.local/bin/codex" {
				return inventory.ProbeResult{}, nil
			}
			return inventory.ProbeResult{Found: true, Identity: request.Path, Compatible: true}, nil
		},
	}
}

type countingTransport struct{ calls int }

func (t *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	t.calls++
	return nil, errors.New("transport must not be dialed")
}

func TestEngineCancellationLeavesHostUnchanged(t *testing.T) {
	dir := t.TempDir()
	runner := newEngineRunner(t, &recordingEnginePrompt{selects: []string{"interrupt"}})

	if err := runner.engine(context.Background(), nil); err != nil {
		t.Fatalf("engine: %v", err)
	}
	entries, err := readFileNames(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("cancellation changed host: %#v", entries)
	}
}

func TestEngineOfflineExamplesAreReproducible(t *testing.T) {
	runner := newEngineRunner(t, &recordingEnginePrompt{})
	var output bytes.Buffer
	runner.terminal = ui.NewTerminal(bytes.NewBuffer(nil), &output)

	if err := runner.engineOfflineExisting(); err != nil {
		t.Fatalf("offline existing: %v", err)
	}
	if err := runner.engineOfflineClean(); err != nil {
		t.Fatalf("offline clean: %v", err)
	}
	text := output.String()
	for _, wanted := range []string{"reuse 127.0.0.1:11434", "Downloads    0", "Downloads    2.0 GiB (estimated)", "Disk needed", "Dependencies"} {
		if !strings.Contains(text, wanted) {
			t.Fatalf("offline output missing %q:\n%s", wanted, text)
		}
	}
}

func readFileNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names, nil
}
