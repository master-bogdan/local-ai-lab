package planner

import (
	"fmt"
	"github.com/master-bogdan/local-ai-lab/internal/inventory"
	"math"
	"sort"
)

// CleanInput describes a CPU-only laptop and the catalog available to it.
type CleanInput struct {
	RAMBytes      uint64
	DiskFreeBytes uint64
	Catalog       []inventory.CatalogEntry
}

// CleanPlan previews a native Ollama setup and one fitting lightweight chat model.
type CleanPlan struct {
	Runtime           inventory.CatalogEntry
	Model             inventory.CatalogEntry
	DownloadBytes     uint64
	RequiredDiskBytes uint64
	AvailableBytes    uint64
	Blockers          []string
	Dependencies      []string
}

// PlanClean previews a CPU-only setup without Docker, GPU requirements or host changes.
func PlanClean(in CleanInput) CleanPlan {
	catalog := in.Catalog
	if len(catalog) == 0 {
		catalog = inventory.Catalog()
	}

	plan := CleanPlan{AvailableBytes: in.DiskFreeBytes}
	var downloadOverflow, diskOverflow bool
	var runtimeDiskBytes uint64
	runtime, haveRuntime := findComponent(catalog, inventory.ComponentOllama)
	if haveRuntime {
		plan.Runtime = runtime
		plan.DownloadBytes, downloadOverflow = saturatingAdd(plan.DownloadBytes, runtime.DownloadBytes)
		plan.RequiredDiskBytes, diskOverflow = saturatingAdd(plan.RequiredDiskBytes, runtime.DiskBytes)
		runtimeDiskBytes = runtime.DiskBytes
		plan.Dependencies = append(plan.Dependencies, runtime.Name+" native runtime")
	} else {
		plan.Blockers = append(plan.Blockers, "native Ollama runtime is unavailable in the catalog")
	}

	model, haveModel := selectChatModel(catalog, in.RAMBytes, runtimeDiskBytes, in.DiskFreeBytes)
	if haveModel {
		plan.Model = model
		var overflow bool
		plan.DownloadBytes, overflow = saturatingAdd(plan.DownloadBytes, model.DownloadBytes)
		downloadOverflow = downloadOverflow || overflow
		plan.RequiredDiskBytes, overflow = saturatingAdd(plan.RequiredDiskBytes, model.DiskBytes)
		diskOverflow = diskOverflow || overflow
		plan.Dependencies = append(plan.Dependencies, model.Name+" chat model")
	} else {
		plan.Blockers = append(plan.Blockers, fmt.Sprintf(
			"no lightweight local chat model fits %s RAM", formatBytes(in.RAMBytes),
		))
	}

	if diskOverflow || plan.RequiredDiskBytes > plan.AvailableBytes {
		plan.Blockers = append(plan.Blockers, fmt.Sprintf(
			"insufficient disk: %s required, %s available",
			formatBytes(plan.RequiredDiskBytes), formatBytes(plan.AvailableBytes),
		))
	}
	if downloadOverflow {
		plan.Blockers = append(plan.Blockers, "download size overflow: total download exceeds the uint64 range")
	}
	return plan
}

func findComponent(catalog []inventory.CatalogEntry, component inventory.Component) (inventory.CatalogEntry, bool) {
	for _, entry := range catalog {
		if entry.Component == component {
			return entry, true
		}
	}
	return inventory.CatalogEntry{}, false
}

func saturatingAdd(left, right uint64) (uint64, bool) {
	if left > math.MaxUint64-right {
		return math.MaxUint64, true
	}
	return left + right, false
}

func selectChatModel(catalog []inventory.CatalogEntry, ramBytes, runtimeDiskBytes, diskFreeBytes uint64) (inventory.CatalogEntry, bool) {
	var candidates []inventory.CatalogEntry
	for _, entry := range catalog {
		if entry.Component == inventory.ComponentChatModel && entry.Chat && entry.MinRAMBytes <= ramBytes {
			candidates = append(candidates, entry)
		}
	}
	if len(candidates) == 0 {
		return inventory.CatalogEntry{}, false
	}
	sort.SliceStable(candidates, func(left, right int) bool {
		if candidates[left].DownloadBytes != candidates[right].DownloadBytes {
			return candidates[left].DownloadBytes < candidates[right].DownloadBytes
		}
		if candidates[left].DiskBytes != candidates[right].DiskBytes {
			return candidates[left].DiskBytes < candidates[right].DiskBytes
		}
		return candidates[left].ID < candidates[right].ID
	})
	for _, candidate := range candidates {
		requiredDisk, overflow := saturatingAdd(runtimeDiskBytes, candidate.DiskBytes)
		if !overflow && requiredDisk <= diskFreeBytes {
			return candidate, true
		}
	}
	return candidates[0], true
}

func formatBytes(bytes uint64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	units := []string{"KiB", "MiB", "GiB", "TiB"}
	value := float64(bytes)
	index := -1
	for value >= unit && index < len(units)-1 {
		value /= unit
		index++
	}
	return fmt.Sprintf("%.1f %s", value, units[index])
}
