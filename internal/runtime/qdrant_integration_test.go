//go:build integration

package runtime_test

import (
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/master-bogdan/local-ai-lab/internal/config"
	"github.com/master-bogdan/local-ai-lab/internal/knowledge"
	labruntime "github.com/master-bogdan/local-ai-lab/internal/runtime"
)

// Requires Docker Compose and an unused loopback port 6333. A separate
// Compose project and a scratch directory isolate this from installed labs.
func TestQdrantUpgradePreservesWorkspaceSearch(t *testing.T) {
	root, plan := startLegacyQdrant(t)
	const endpoint = "http://127.0.0.1:6333"
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"embeddings":[[0.3,0.4]]}`)
	}))
	defer ollama.Close()
	client := &http.Client{Timeout: 3 * time.Second}
	store := knowledge.NewStore(ollama.URL, endpoint, "test", client)
	point := knowledge.Point{
		ID: "17d6713b-0323-4e09-aca4-20d6d86517d8", Vector: []float64{0.3, 0.4},
		Path: "example.go", Content: "package example",
	}
	if err := store.Upsert(t.Context(), point); err != nil {
		t.Fatal(err)
	}
	executor := labruntime.CommandExecutor{Dir: root, AllowQdrantUpgrade: true, Stdout: os.Stdout, Stderr: os.Stderr}
	if err := executor.Execute(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	// The first query after start must succeed without another readiness check.
	matches, err := store.Search(t.Context(), "example", 1)
	if err != nil || len(matches) != 1 || matches[0].Path != point.Path || matches[0].Content != point.Content {
		t.Fatalf("search after upgrade: %v, %v", matches, err)
	}
	if pending, err := plan.QdrantUpgrades(); err != nil || len(pending) != 0 {
		t.Fatalf("upgrades still pending: %v, %v", pending, err)
	}
}

func startLegacyQdrant(t *testing.T) (string, labruntime.Plan) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("COMPOSE_PROJECT_NAME", "lab-test-"+strings.ToLower(rand.Text()))
	if err := os.CopyFS(filepath.Join(root, "deploy"), os.DirFS("../../deploy")); err != nil {
		t.Fatal(err)
	}
	storage := filepath.Join(root, "qdrant")
	if err := os.Mkdir(storage, 0o700); err != nil {
		t.Fatal(err)
	}

	// Use the test user's ID so the test can remove all database files.
	base := filepath.Join(root, "deploy", "compose.yaml")
	data, err := os.ReadFile(base)
	if err != nil {
		t.Fatal(err)
	}
	settings := fmt.Sprintf(`  qdrant:
    user: "%d:%d"
    environment:
      QDRANT__STORAGE__SNAPSHOTS_PATH: /tmp/snapshots
      QDRANT__TELEMETRY_DISABLED: "true"
`, os.Getuid(), os.Getgid())
	if err := os.WriteFile(base, []byte(strings.Replace(string(data), "  qdrant:\n", settings, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	const old = `services:
  qdrant:
    image: qdrant/qdrant:v1.18.3@sha256:0bd98fa7977f1e75694779359ca4e212822e5a71334e28421182f72f209d5286
`
	if err := os.WriteFile(filepath.Join(root, "old.yaml"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	plan := labruntime.StartPlan(config.Installation{
		Platform: "linux", DataDir: root, Services: config.Services{Knowledge: true},
		Secrets: config.Secrets{SearXNG: "test", Grafana: "test"},
	}, labruntime.Infrastructure)
	compose := func(args ...string) {
		t.Helper()
		cmd := exec.Command("docker", append([]string{"compose"}, args...)...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), plan.Environment...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("compose %v: %v\n%s", args, err, out)
		}
		t.Logf("compose %v\n%s", args, out)
	}
	t.Cleanup(func() { compose("down", "--volumes") })
	t.Cleanup(func() {
		if t.Failed() {
			compose("logs", "--tail=50", "qdrant")
		}
	})
	compose("-f", "deploy/compose.yaml", "-f", "old.yaml", "up", "-d", "--wait", "qdrant")

	ready := labruntime.Plan{Steps: []labruntime.Step{{Kind: labruntime.WaitHTTP, URL: "http://127.0.0.1:6333/readyz"}}}
	if err := (labruntime.CommandExecutor{}).Execute(t.Context(), ready); err != nil {
		t.Fatal(err)
	}
	return root, plan
}
