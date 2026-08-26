package runtime

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/master-bogdan/local-ai-lab/internal/models"
)

func TestArtifactImportCommandUsesDockerOllamaPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "local-ai-lab")
	step := Step{
		Model: "community:q4_k_m", Root: root, Platform: "linux",
		Artifact: &models.Artifact{Path: "models/ollama/imports/community/model.gguf"},
	}

	command, args, modelfile, err := artifactImportCommand(step)
	if err != nil {
		t.Fatal(err)
	}
	wantArgs := []string{
		"compose", "exec", "-T", "ollama", "ollama", "create", "community:q4_k_m",
		"-f", "/root/.ollama/imports/community/Modelfile",
	}
	if command != "docker" || !slices.Equal(args, wantArgs) {
		t.Fatalf("import command = %s %#v, want docker %#v", command, args, wantArgs)
	}
	wantModelfile := filepath.Join(root, "models", "ollama", "imports", "community", "Modelfile")
	if modelfile != wantModelfile {
		t.Fatalf("Modelfile = %q, want %q", modelfile, wantModelfile)
	}
}

func TestArtifactImportCommandUsesNativeMacPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Local AI Lab")
	step := Step{
		Model: "community:q5_k_m", Root: root, Platform: "darwin",
		Artifact: &models.Artifact{Path: "models/ollama/imports/community/model.gguf"},
	}

	command, args, modelfile, err := artifactImportCommand(step)
	if err != nil {
		t.Fatal(err)
	}
	wantModelfile := filepath.Join(root, "models", "ollama", "imports", "community", "Modelfile")
	wantArgs := []string{"create", "community:q5_k_m", "-f", wantModelfile}
	if command != "ollama" || !slices.Equal(args, wantArgs) || modelfile != wantModelfile {
		t.Fatalf("native import = %s %#v %q", command, args, modelfile)
	}
}

func TestArtifactImportCommandRejectsPathOutsideOllamaRoot(t *testing.T) {
	step := Step{
		Model: "unsafe", Root: t.TempDir(), Platform: "linux",
		Artifact: &models.Artifact{Path: "models/community/model.gguf"},
	}

	if _, _, _, err := artifactImportCommand(step); err == nil {
		t.Fatal("artifact outside Ollama root was accepted")
	}
}
