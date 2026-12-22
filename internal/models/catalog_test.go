package models_test

import (
	"encoding/hex"
	"strings"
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
		"gemma4:12b",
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
	for _, workload := range []models.Workload{models.Minimal, models.General, models.Coding, models.Vision, models.Complete, models.Custom} {
		for _, model := range models.Recommend(discreteHost(80, 128), workload) {
			if model.Selected && model.Alignment == models.Uncensored {
				t.Errorf("preset %s auto-selected %s", workload, model.Name)
			}
		}
	}
}

func TestCommunityModelDownloadsArePinned(t *testing.T) {
	wanted := map[string]string{
		"qwen3.5-9b-abliterated:q4_k_m":           "Q4_K_M",
		"gpt-oss-20b-uncensored:mxfp4":            "MXFP4",
		"devstral-small-2-24b-abliterated:q4_k_m": "Q4_K_M",
		"qwen3.8-27b-heretic:q4_k_m":              "Q4_K_M",
		"qwen3.8-27b-heretic:q5_k_m":              "Q5_K_M",
	}
	for _, model := range models.Recommend(discreteHost(24, 64), models.Custom) {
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
		asset := model.Artifact
		revision, revErr := hex.DecodeString(asset.Revision)
		digest, hashErr := hex.DecodeString(asset.SHA256)
		if revErr != nil || len(revision) != 20 || hashErr != nil || len(digest) != 32 ||
			!strings.Contains(asset.URL, "/resolve/"+asset.Revision+"/") || asset.License == "" {
			t.Fatalf("%s artifact is not pinned: %#v", model.Name, asset)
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

func TestVisionPresetUsesGemma4ThatFitsTheHost(t *testing.T) {
	limited := models.Recommend(discreteHost(6, 16), models.Vision)
	assertSelected(t, limited, []string{"gemma4:e2b"})
	assertModel(t, limited, "gemma4:e2b", models.Tight, 16384)
	assertModel(t, limited, "gemma4:12b", models.Unsupported, 0)

	standard := models.Recommend(discreteHost(16, 64), models.Vision)
	assertSelected(t, standard, []string{"qwen3.5:9b", "gemma4:12b"})
	assertModel(t, standard, "gemma4:12b", models.Fast, 32768)
}

func TestCodingPresetReservesQwen4ForFastHosts(t *testing.T) {
	hybrid := models.Recommend(discreteHost(24, 64), models.Coding)
	assertModel(t, hybrid, "qwen4:35b-a3b", models.Hybrid, 16384)
	assertSelected(t, hybrid, []string{"qwen3.5:9b", "devstral-small-2:24b", "qwen3-embedding:0.6b"})

	high := models.Recommend(discreteHost(48, 96), models.Coding)
	assertModel(t, high, "qwen4:35b-a3b", models.Fast, 65536)
	assertSelected(t, high, []string{"qwen3.5:9b", "qwen4:35b-a3b", "qwen3-embedding:0.6b"})

	mac := hardware.Report{OS: hardware.MacOS, GPU: hardware.GPU{Vendor: hardware.Apple, Usable: true}}
	for _, tc := range []struct {
		memory  uint64
		fit     models.Fit
		context int
	}{{32, models.Unsupported, 0}, {48, models.Tight, 65536}, {64, models.Fast, 65536}} {
		mac.MemoryBytes = tc.memory * hardware.GiB
		assertModel(t, models.Recommend(mac, models.Coding), "qwen4:35b-a3b", tc.fit, tc.context)
	}
}

func TestCurrentOllamaModelsUseLocalManifestSizesAndNativeContexts(t *testing.T) {
	for _, tc := range []struct {
		name    string
		size    uint64
		context int
	}{
		{"qwen4:35b-a3b", 36_981_025_364, 1048576},
		{"gemma4:12b", 8_021_618_941, 262144},
		{"gemma4:e2b", 4_587_156_505, 131072},
		{"qwen3-embedding:0.6b", 639_150_858, 32768},
		{"qwen3-embedding:4b", 2_496_704_041, 40960},
		{"qwen3-embedding:8b", 4_676_805_193, 40960},
	} {
		model, ok := models.Lookup(tc.name)
		if !ok || model.Alignment != models.Standard || model.Artifact != nil ||
			model.SizeBytes != tc.size || model.NativeContext != tc.context {
			t.Errorf("unexpected registry metadata for %s: %+v", tc.name, model)
		}
	}
}
