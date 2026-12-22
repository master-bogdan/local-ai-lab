package runtime_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

type composeService struct {
	Image       string            `yaml:"image"`
	Environment map[string]string `yaml:"environment"`
}

func loadServices(t *testing.T, file string) map[string]composeService {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "deploy", file))
	if err != nil {
		t.Fatal(err)
	}
	var compose struct {
		Services map[string]composeService `yaml:"services"`
	}
	if err := yaml.Load(data, &compose); err != nil {
		t.Fatal(err)
	}
	return compose.Services
}

func TestOpenWebUIConnectsToLocalSearchAndEmbeddings(t *testing.T) {
	env := loadServices(t, "compose.yaml")["open-webui"].Environment
	for key, want := range map[string]string{
		"ENABLE_WEB_SEARCH":       "true",
		"WEB_SEARCH_ENGINE":       "searxng",
		"WEB_SEARCH_RESULT_COUNT": "5",
		"SEARXNG_QUERY_URL":       "http://searxng:8080/search?q=<query>",
		"VECTOR_DB":               "qdrant",
		"QDRANT_URI":              "http://qdrant:6333",
		"EMBEDDING_ENGINE":        "ollama",
		"EMBEDDING_MODEL":         "${EMBEDDING_MODEL:-qwen3-embedding:0.6b}",
	} {
		if env[key] != want {
			t.Errorf("Open WebUI %s = %q, want %q", key, env[key], want)
		}
	}
}

func TestPinnedImagesAcrossRuntimes(t *testing.T) {
	pin := regexp.MustCompile("^[^@:]+:[^@:]+@sha256:[0-9a-f]{64}$")
	check := func(name, image string) {
		t.Helper()
		if !pin.MatchString(image) || strings.Contains(image, ":latest@") {
			t.Errorf("%s must use a version and digest, got %q", name, image)
		}
	}
	for name, service := range loadServices(t, "compose.yaml") {
		check(name, service.Image)
	}
	for _, version := range []string{"1.19.2", "1.20.4"} {
		services := loadServices(t, "upgrades/qdrant-"+version+".yaml")
		image := services["qdrant"].Image
		check("Qdrant "+version, image)
		if len(services) != 1 || !strings.HasPrefix(image, "qdrant/qdrant:v"+version+"@") {
			t.Errorf("wrong Qdrant upgrade overlay for %s: %+v", version, services)
		}
	}
	nvidia := loadServices(t, "compose.nvidia.yaml")
	rocm := loadServices(t, "compose.rocm.yaml")
	vulkan := loadServices(t, "compose.vulkan.yaml")
	check("Ollama", nvidia["ollama"].Image)
	check("Ollama ROCm", rocm["ollama"].Image)
	if nvidia["ollama"].Image != vulkan["ollama"].Image {
		t.Error("NVIDIA and Vulkan must use the same Ollama image")
	}
	base, _, _ := strings.Cut(nvidia["ollama"].Image, "@")
	if !strings.HasPrefix(rocm["ollama"].Image, base+"-rocm@") {
		t.Error("ROCm must use the matching Ollama release")
	}
	var commit string
	for backend, services := range map[string]map[string]composeService{"cuda": nvidia, "rocm": rocm} {
		data, err := os.ReadFile(filepath.Join("..", "..", "deploy", "comfy", "Dockerfile."+backend))
		if err != nil {
			t.Fatal(err)
		}
		first, _, _ := strings.Cut(string(data), "\n")
		check("ComfyUI "+backend, strings.TrimPrefix(first, "FROM "))
		match := regexp.MustCompile("(?m)^ARG COMFYUI_VERSION=v([0-9]+[.][0-9]+[.][0-9]+)\nARG COMFYUI_COMMIT=([0-9a-f]{40})$").FindStringSubmatch(string(data))
		if match == nil {
			t.Fatalf("%s missing ComfyUI release or commit", backend)
		}
		if commit != "" && commit != match[2] {
			t.Error("ComfyUI commits differ across GPU backends")
		}
		commit = match[2]
		if services["comfyui"].Image != "local-ai-lab/comfyui-"+backend+":"+match[1] {
			t.Errorf("%s ComfyUI image doesn't match the build version", backend)
		}
	}
}
