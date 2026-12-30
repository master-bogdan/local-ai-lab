package command

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/master-bogdan/local-ai-lab/internal/inventory"
)

// codexPlatformForTest maps the current platform onto the npm distribution
// platform suffix and native Rust target triple used by the official
// @openai/codex package, mirroring the probe's supported scope.
func codexPlatformForTest() (string, string, bool) {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "linux/amd64":
		return "linux-x64", "x86_64-unknown-linux-musl", true
	case "linux/arm64":
		return "linux-arm64", "aarch64-unknown-linux-musl", true
	case "darwin/amd64":
		return "darwin-x64", "x86_64-apple-darwin", true
	case "darwin/arm64":
		return "darwin-arm64", "aarch64-apple-darwin", true
	}
	return "", "", false
}

// writeEngineCodexInstall builds a synthetic official @openai/codex npm
// installation and returns the path of a symlink that stands in for a bin
// directory entry. The launcher script would create trapMarker if anything
// ever executed it.
func writeEngineCodexInstall(t *testing.T, platform, triple string) (string, string) {
	t.Helper()
	root := t.TempDir()
	pkgDir := filepath.Join(root, "node_modules", "@openai", "codex")
	arch := platform[strings.Index(platform, "-")+1:]
	trapMarker := filepath.Join(root, "trap-marker")
	write := func(path, content string, mode os.FileMode) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(pkgDir, "bin", "codex.js"), "#!/bin/sh\ntouch "+trapMarker+"\n", 0o700)
	write(filepath.Join(pkgDir, "package.json"),
		`{"name":"@openai/codex","version":"0.180.0","bin":{"codex":"bin/codex.js"}}`, 0o600)
	platformDir := filepath.Join(pkgDir, "node_modules", "@openai", "codex-"+platform)
	write(filepath.Join(platformDir, "package.json"),
		`{"name":"@openai/codex","version":"0.180.0-`+platform+`","os":["`+runtime.GOOS+`"],"cpu":["`+arch+`"]}`, 0o600)
	write(filepath.Join(platformDir, "vendor", triple, "bin", "codex"), "native", 0o700)
	link := filepath.Join(root, "usr", "local", "bin", "codex")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(pkgDir, "bin", "codex.js"), link); err != nil {
		t.Fatal(err)
	}
	return link, trapMarker
}

func TestEngineExistingPreviewReusesVerifiedCodexInstall(t *testing.T) {
	platform, triple, supported := codexPlatformForTest()
	if !supported {
		t.Skipf("platform %s/%s is not a supported Codex install", runtime.GOOS, runtime.GOARCH)
	}
	codex, trapMarker := writeEngineCodexInstall(t, platform, triple)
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
	runner.probes.Codex = inventory.NewExecutableProbe()

	if err := runner.engine(context.Background(), nil); err != nil {
		t.Fatalf("engine: %v", err)
	}
	if len(prompt.bodies) != 1 {
		t.Fatalf("verified Codex install did not reach the review: %#v", prompt.bodies)
	}
	if !strings.Contains(prompt.bodies[0], "Codex        reuse "+codex) {
		t.Fatalf("review missing the Codex reuse line:\n%s", prompt.bodies[0])
	}
	if _, err := os.Stat(trapMarker); err == nil {
		t.Fatal("the engine executed the Codex launcher")
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
