package comfy_test

import (
	"encoding/hex"
	"path"
	"regexp"
	"testing"

	"github.com/master-bogdan/local-ai-lab/internal/comfy"
	"github.com/master-bogdan/local-ai-lab/internal/hardware"
)

func TestStarterPackMatchesAvailableAcceleratorMemory(t *testing.T) {
	limited := comfy.StarterPack(hardware.Report{GPU: hardware.GPU{VRAMBytes: 6 * hardware.GiB}})
	if limited.Name != "sd15" {
		t.Fatalf("expected sd15 for 6 GiB GPU, got %q", limited.Name)
	}
	standard := comfy.StarterPack(hardware.Report{GPU: hardware.GPU{VRAMBytes: 16 * hardware.GiB}})
	if standard.Name != "flux2-klein-4b" {
		t.Fatalf("expected Flux.2 Klein for 16 GiB GPU, got %q", standard.Name)
	}
}

func TestCatalogUsesPinnedDownloadsWithExactSizes(t *testing.T) {
	// The downloader rejects even a single byte above the declared limit.
	sizes := map[string]uint64{
		"v1-5-pruned-emaonly-fp16.safetensors": 2_132_696_762,
		"flux-2-klein-4b-fp8.safetensors":      4_070_624_520,
		"qwen_3_4b.safetensors":                8_044_982_048,
		"flux2-vae.safetensors":                336_211_292,
	}
	pinned := regexp.MustCompile("^https://huggingface[.]co/[^/]+/[^/]+/resolve/[a-f0-9]{40}/")
	for _, pack := range comfy.Catalog() {
		for _, asset := range pack.Assets {
			if !pinned.MatchString(asset.URL) || path.Base(asset.URL) != asset.Name || path.Base(asset.Path) != asset.Name {
				t.Errorf("%s: inconsistent or unpinned URL %q for %q", pack.Name, asset.URL, asset.Path)
			}
			if digest, err := hex.DecodeString(asset.SHA256); err != nil || len(digest) != 32 {
				t.Errorf("%s: invalid SHA-256", asset.Name)
			}
			if want, ok := sizes[asset.Name]; !ok || asset.SizeBytes != want {
				t.Errorf("%s: size = %d, want %d", asset.Name, asset.SizeBytes, want)
			}
			delete(sizes, asset.Name)
		}
	}
	if len(sizes) > 0 {
		t.Errorf("missing assets: %v", sizes)
	}
}
