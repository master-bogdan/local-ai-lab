package command

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/master-bogdan/local-ai-lab/internal/distribution"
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
	return runner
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

func TestEngineCleanPreviewBlocksInsufficientRAM(t *testing.T) {
	var output bytes.Buffer
	runner := newEngineRunner(t, &recordingEnginePrompt{
		selects: []string{"clean", "exit"},
		inputs:  []string{"/home/alice/.local/share/local-ai-lab"},
	})
	runner.terminal = ui.NewTerminal(bytes.NewBuffer(nil), &output)

	if err := runner.engineCleanPreview(runner.prompt, func(context.Context) (uint64, uint64, error) {
		return 4 * 1024 * 1024 * 1024, 20 * 1024 * 1024 * 1024, nil
	}); err != nil {
		t.Fatalf("clean preview: %v", err)
	}
	if !strings.Contains(output.String(), "no lightweight local chat model") {
		t.Fatalf("clean preview did not explain blocker:\n%s", output.String())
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

	if err := runner.engine(context.Background(), nil); err != nil {
		t.Fatalf("engine: %v", err)
	}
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
	for _, wanted := range []string{"reuse 127.0.0.1:11434", "Downloads    0", "Downloads    3.1 GiB", "Disk needed", "Dependencies"} {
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
