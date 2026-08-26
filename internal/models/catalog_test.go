package models_test

import (
	"testing"

	"github.com/master-bogdan/local-ai-lab/internal/hardware"
	"github.com/master-bogdan/local-ai-lab/internal/models"
)

func TestRecommendBuildsCodingPresetForRTX4090Laptop(t *testing.T) {
	report := discreteHost(16, 64)
	report.GPU.VRAMBytes = 16376 * 1024 * 1024

	catalog := models.Recommend(report, models.Coding)

	assertSelected(t, catalog, []string{
		"qwen3.5:9b",
		"devstral-small-2:24b",
		"qwen3-embedding:0.6b",
	})
	assertModel(t, catalog, "qwen3.5:9b", models.Fast, 32768)
	assertModel(t, catalog, "devstral-small-2:24b", models.Tight, 16384)
	assertModel(t, catalog, "qwen3-coder-next", models.Unsupported, 0)
}

func TestRecommendUsesSmallCapableModelOnSixGiBGPU(t *testing.T) {
	catalog := models.Recommend(discreteHost(6, 16), models.Minimal)

	assertSelected(t, catalog, []string{"qwen3.5:4b"})
	assertModel(t, catalog, "qwen3.5:4b", models.Fast, 16384)
	assertModel(t, catalog, "qwen3.5:9b", models.Unsupported, 0)
}

func TestRecommendRequiresTwentyFourGiBAppleUnifiedMemory(t *testing.T) {
	report := hardware.Report{
		OS:          hardware.MacOS,
		MemoryBytes: 16 * hardware.GiB,
		GPU: hardware.GPU{
			Vendor: hardware.Apple, Runtime: hardware.Metal, Usable: true,
		},
	}

	catalog := models.Recommend(report, models.General)

	for _, model := range catalog {
		if model.Fit != models.Unsupported || model.Selected {
			t.Fatalf("%s should be disabled on 16 GiB Apple Silicon: %#v", model.Name, model)
		}
	}
}

func TestRecommendCompletePresetStaysSmallAndPurposeful(t *testing.T) {
	catalog := models.Recommend(discreteHost(24, 96), models.Complete)

	assertSelected(t, catalog, []string{
		"qwen3.5:9b",
		"gpt-oss:20b",
		"gemma3:12b",
		"qwen3-embedding:4b",
	})
	if len(catalog) < 10 {
		t.Fatalf("expected broad curated catalog, got %d models", len(catalog))
	}
	for _, model := range catalog {
		if model.Context > model.NativeContext {
			t.Fatalf("%s configured context %d exceeds native context %d", model.Name, model.Context, model.NativeContext)
		}
	}
}

func TestRecommendCustomPresetSelectsNothing(t *testing.T) {
	catalog := models.Recommend(discreteHost(24, 96), models.Custom)

	assertSelected(t, catalog, nil)
}

func discreteHost(vramGiB, ramGiB uint64) hardware.Report {
	return hardware.Report{
		OS:          hardware.Linux,
		MemoryBytes: ramGiB * hardware.GiB,
		GPU: hardware.GPU{
			Vendor: hardware.NVIDIA, Runtime: hardware.CUDA,
			VRAMBytes: vramGiB * hardware.GiB, Usable: true,
		},
	}
}

func assertSelected(t *testing.T, catalog []models.Model, want []string) {
	t.Helper()
	got := make([]string, 0, len(want))
	for _, model := range catalog {
		if model.Selected {
			got = append(got, model.Name)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("selected models = %v, want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("selected models = %v, want %v", got, want)
		}
	}
}

func assertModel(t *testing.T, catalog []models.Model, name string, fit models.Fit, context int) {
	t.Helper()
	for _, model := range catalog {
		if model.Name != name {
			continue
		}
		if model.Fit != fit || model.Context != context {
			t.Fatalf("%s fit/context = %s/%d, want %s/%d", name, model.Fit, model.Context, fit, context)
		}
		if model.Reason == "" {
			t.Fatalf("%s has no recommendation reason", name)
		}
		return
	}
	t.Fatalf("model %s is missing", name)
}

func TestCatalogKeepsCommunityUncensoredModelsOutOfPresets(t *testing.T) {
	catalog := models.Recommend(hardware.Report{
		MemoryBytes: 64 * hardware.GiB,
		GPU: hardware.GPU{
			Vendor: hardware.NVIDIA, VRAMBytes: 24 * hardware.GiB, Usable: true,
		},
	}, models.Coding)

	wanted := map[string]string{
		"qwen3.5-9b-abliterated:q4_k_m":           "Q4_K_M",
		"gpt-oss-20b-uncensored:mxfp4":            "MXFP4",
		"devstral-small-2-24b-abliterated:q4_k_m": "Q4_K_M",
		"qwen3.8-27b-heretic:q4_k_m":              "Q4_K_M",
		"qwen3.8-27b-heretic:q5_k_m":              "Q5_K_M",
	}
	for _, model := range catalog {
		quantization, exists := wanted[model.Name]
		if !exists {
			continue
		}
		if model.Alignment != models.Uncensored || model.Selected {
			t.Fatalf("%s alignment/selected = %q/%t", model.Name, model.Alignment, model.Selected)
		}
		if model.Quantization != quantization || model.Artifact == nil {
			t.Fatalf("%s missing quantization or artifact metadata: %#v", model.Name, model)
		}
		if model.Artifact.Revision == "" || model.Artifact.SHA256 == "" || model.Artifact.License == "" {
			t.Fatalf("%s artifact is not pinned: %#v", model.Name, model.Artifact)
		}
		delete(wanted, model.Name)
	}
	if len(wanted) != 0 {
		t.Fatalf("uncensored catalog entries are missing: %v", wanted)
	}
}

func TestCatalogIncludesCurrentStandardQwen38(t *testing.T) {
	model, ok := models.Lookup("qwen3.8:27b")
	if !ok {
		t.Fatal("qwen3.8:27b is missing")
	}
	if model.Alignment != models.Standard || model.Artifact != nil {
		t.Fatalf("unexpected standard model metadata: %#v", model)
	}
}
