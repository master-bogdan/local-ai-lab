package planner

import (
	"strings"
	"testing"
)

func validInput() Input {
	return Input{
		Endpoint:      "127.0.0.1:11434",
		CodexPath:     "/home/alice/.local/bin/codex",
		LabRoot:       "/home/alice/.local/share/local-ai-lab",
		Model:         "qwen3.5:4b",
		Running:       true,
		Compatible:    true,
		Local:         true,
		Tools:         true,
		ContextTokens: 65536,
	}
}

func TestPlanCodexReusesBothExternalCopies(t *testing.T) {
	in := validInput()

	got, err := PlanCodex(in)
	if err != nil {
		t.Fatalf("PlanCodex: %v", err)
	}
	want := Plan{
		Endpoint:    in.Endpoint,
		CodexPath:   in.CodexPath,
		Model:       in.Model,
		CodexHome:   in.LabRoot + "/agents/codex",
		ReuseOllama: true,
		ReuseCodex:  true,
		WarnContext: false,
	}
	if got != want {
		t.Fatalf("plan = %#v, want %#v", got, want)
	}
}

func TestPlanCodexIsRepeatable(t *testing.T) {
	in := validInput()
	first, err := PlanCodex(in)
	if err != nil {
		t.Fatalf("first PlanCodex: %v", err)
	}
	second, err := PlanCodex(in)
	if err != nil {
		t.Fatalf("second PlanCodex: %v", err)
	}
	if first != second {
		t.Fatalf("plans differ: %#v then %#v", first, second)
	}
}

func TestPlanCodexAcceptsValidEndpoints(t *testing.T) {
	for _, endpoint := range []string{
		"127.0.0.1:1",
		"127.0.1.1:11434",
		"127.255.255.254:65535",
		"127.0.0.1:021",
		"127.0.0.1:011434",
		"127.0.0.1:00001",
		"[::1]:9000",
		"[::1]:1",
		"[::1]:011434",
	} {
		in := validInput()
		in.Endpoint = endpoint
		plan, err := PlanCodex(in)
		if err != nil {
			t.Fatalf("endpoint %q: %v", endpoint, err)
		}
		if plan.Endpoint != endpoint {
			t.Fatalf("endpoint = %q, want %q", plan.Endpoint, endpoint)
		}
	}
}

func TestPlanCodexRejectsInvalidEndpoints(t *testing.T) {
	for _, endpoint := range []string{
		"",
		"127.0.0.1",
		"127.0.0.1:",
		"127.0.0.1:0",
		"127.0.0.1:65536",
		"127.0.0.1:00000",
		"127.0.0.1:655350",
		"127.0.0.1:99999999999999999999",
		"127.0.0.1:+1",
		"127.0.0.1:11434/path",
		"http://127.0.0.1:11434",
		"localhost:11434",
		"0.0.0.0:11434",
		"192.168.1.10:11434",
		"[::1]",
		"[::1]:0",
		"[::1]:65536",
		"[fe80::1%eth0]:11434",
		"[::ffff:127.0.0.1]:11434",
		"[::ffff:7f00:1]:2",
		"[::ffff:7f00:1]:11434",
		"127.0.0.1:11434\n",
		"127.0.0.1:11434\r",
		"127.0.0.1:11434\x00",
	} {
		in := validInput()
		in.Endpoint = endpoint
		plan, err := PlanCodex(in)
		if err == nil {
			t.Fatalf("endpoint %q returned plan %#v", endpoint, plan)
		}
		if plan != (Plan{}) {
			t.Fatalf("endpoint %q returned non-zero plan %#v", endpoint, plan)
		}
		if endpoint != "" && strings.Contains(err.Error(), endpoint) {
			t.Fatalf("endpoint %q leaked into error %q", endpoint, err)
		}
	}
}

func TestPlanCodexRejectsInvalidPrivatePaths(t *testing.T) {
	for _, path := range []string{
		"",
		"relative/path",
		"/",
		"/tmp/",
		"/tmp//codex",
		"/tmp/./codex",
		"/tmp/../etc/passwd",
		"/tmp/codex\n",
		"/tmp/codex\r",
		"/tmp/codex\x00",
	} {
		in := validInput()
		in.CodexPath = path
		plan, err := PlanCodex(in)
		if err == nil || plan != (Plan{}) {
			t.Fatalf("Codex path %q returned plan %#v, err %v", path, plan, err)
		}

		in = validInput()
		in.LabRoot = path
		plan, err = PlanCodex(in)
		if err == nil || plan != (Plan{}) {
			t.Fatalf("Lab root %q returned plan %#v, err %v", path, plan, err)
		}
	}
}

func TestPlanCodexAcceptsInteriorSpaces(t *testing.T) {
	in := validInput()
	in.CodexPath = "/home/alice/My Tools/codex"
	in.LabRoot = "/home/alice/My Lab Data"

	plan, err := PlanCodex(in)
	if err != nil {
		t.Fatalf("PlanCodex with interior spaces: %v", err)
	}
	if plan.CodexPath != in.CodexPath || plan.CodexHome != in.LabRoot+"/agents/codex" {
		t.Fatalf("paths were not preserved: %#v", plan)
	}
}

func TestPlanCodexRejectsInvalidModels(t *testing.T) {
	for _, model := range []string{
		"",
		"qwen 4b",
		"qwen\n4b",
		"qwen\t4b",
		"qwen\x004b",
		"model-cloud",
		"MODEL-CLOUD",
		"model:cloud",
		"model:Cloud",
	} {
		in := validInput()
		in.Model = model
		plan, err := PlanCodex(in)
		if err == nil || plan != (Plan{}) {
			t.Fatalf("model %q returned plan %#v, err %v", model, plan, err)
		}
	}
}

func TestPlanCodexRequiresEveryDiscoveryFact(t *testing.T) {
	for _, field := range []string{"Running", "Compatible", "Local", "Tools"} {
		in := validInput()
		switch field {
		case "Running":
			in.Running = false
		case "Compatible":
			in.Compatible = false
		case "Local":
			in.Local = false
		case "Tools":
			in.Tools = false
		}
		plan, err := PlanCodex(in)
		if err == nil || plan != (Plan{}) {
			t.Fatalf("%s=false returned plan %#v, err %v", field, plan, err)
		}
	}
}

func TestPlanCodexContextBoundary(t *testing.T) {
	for _, testCase := range []struct {
		tokens int
		warn   bool
	}{
		{0, true},
		{1, true},
		{65535, true},
		{65536, false},
		{65537, false},
	} {
		in := validInput()
		in.ContextTokens = testCase.tokens
		plan, err := PlanCodex(in)
		if err != nil {
			t.Fatalf("context tokens %d: %v", testCase.tokens, err)
		}
		if plan.WarnContext != testCase.warn {
			t.Fatalf("context tokens %d warning = %t, want %t", testCase.tokens, plan.WarnContext, testCase.warn)
		}
	}

	in := validInput()
	in.ContextTokens = -1
	plan, err := PlanCodex(in)
	if err == nil || plan != (Plan{}) {
		t.Fatalf("negative context returned plan %#v, err %v", plan, err)
	}
}
