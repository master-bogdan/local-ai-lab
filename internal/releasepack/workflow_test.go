package releasepack_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func TestGitHubWorkflowsPinActionsAndUseProjectGoVersion(t *testing.T) {
	commit := regexp.MustCompile("^[0-9a-f]{40}$")
	projectDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ci.yml", "release.yml"} {
		t.Run(name, func(t *testing.T) {
			payload, err := os.ReadFile(filepath.Join(projectDir, ".github", "workflows", name))
			if err != nil {
				t.Fatal(err)
			}
			var workflow struct {
				Jobs map[string]struct {
					Steps []struct {
						Uses string            `yaml:"uses"`
						With map[string]string `yaml:"with"`
					} `yaml:"steps"`
				} `yaml:"jobs"`
			}
			if err := yaml.Load(payload, &workflow); err != nil {
				t.Fatalf("parse workflow: %v", err)
			}
			foundSetup := false
			for job, config := range workflow.Jobs {
				for _, step := range config.Steps {
					if step.Uses == "" {
						continue
					}
					action, revision, _ := strings.Cut(step.Uses, "@")
					if !commit.MatchString(revision) {
						t.Errorf("%s: unpinned action %q", job, step.Uses)
					}
					if action == "actions/setup-go" {
						foundSetup = true
						if step.With["go-version-file"] != "go.mod" || step.With["go-version"] != "" {
							t.Errorf("%s: Go version must come from go.mod", job)
						}
					}
				}
			}
			if !foundSetup {
				t.Error("missing Go setup")
			}
		})
	}
}
