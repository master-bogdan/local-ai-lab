package models

import "github.com/master-bogdan/local-ai-lab/internal/hardware"

type Workload string

const (
	Coding   Workload = "coding"
	General  Workload = "general"
	Vision   Workload = "vision"
	Complete Workload = "complete"
	Minimal  Workload = "minimal"
	Custom   Workload = "custom"
)

type Fit string

const (
	Fast        Fit = "FAST"
	Tight       Fit = "TIGHT"
	Hybrid      Fit = "HYBRID"
	Unsupported Fit = "UNSUPPORTED"
)

type Kind string

const (
	Chat        Kind = "chat"
	CodingModel Kind = "coding"
	VisionModel Kind = "vision"
	Embedding   Kind = "embedding"
)

type Alignment string

const (
	Standard   Alignment = "STANDARD"
	Uncensored Alignment = "UNCENSORED"
)

type Artifact struct {
	URL        string
	Path       string
	Repository string
	Revision   string
	Filename   string
	SHA256     string
	License    string
	SizeBytes  uint64
}

type Model struct {
	Name          string
	Purpose       string
	Kind          Kind
	Alignment     Alignment
	Publisher     string
	Quantization  string
	ToolSupport   string
	Artifact      *Artifact
	SizeBytes     uint64
	NativeContext int
	Context       int
	MinVRAMBytes  uint64
	MinRAMBytes   uint64
	MinAppleBytes uint64
	Fit           Fit
	Selected      bool
	Compatible    bool
	Reason        string
	Warning       string
}

// Standard sizes include the model and all companion layers in the Ollama GGUF manifest.
var catalog = []Model{
	{
		Name: "qwen3.5:4b", Purpose: "lightweight coding and tool calls", Kind: CodingModel,
		SizeBytes: 3_324_173_934, NativeContext: 262144,
		MinVRAMBytes: 6 * hardware.GiB, MinRAMBytes: 16 * hardware.GiB, MinAppleBytes: 24 * hardware.GiB,
	},
	{
		Name: "qwen3.5:9b", Purpose: "fast daily coding and tool calls", Kind: CodingModel,
		SizeBytes: 6_550_825_550, NativeContext: 262144,
		MinVRAMBytes: 8 * hardware.GiB, MinRAMBytes: 16 * hardware.GiB, MinAppleBytes: 24 * hardware.GiB,
	},
	{
		Name: "gpt-oss:20b", Purpose: "reasoning and multi-step agents", Kind: Chat,
		SizeBytes: 13_793_441_566, NativeContext: 131072,
		MinVRAMBytes: 12 * hardware.GiB, MinRAMBytes: 32 * hardware.GiB, MinAppleBytes: 32 * hardware.GiB,
	},
	{
		Name: "devstral-small-2:24b", Purpose: "specialized repository-scale coding agent", Kind: CodingModel,
		SizeBytes: 15_177_374_099, NativeContext: 393216,
		MinVRAMBytes: 12 * hardware.GiB, MinRAMBytes: 32 * hardware.GiB, MinAppleBytes: 32 * hardware.GiB,
	},
	{
		Name: "qwen3.8:27b", Purpose: "high-quality coding, vision, and tool use", Kind: CodingModel,
		SizeBytes: 17_741_872_154, NativeContext: 262144,
		MinVRAMBytes: 12 * hardware.GiB, MinRAMBytes: 48 * hardware.GiB, MinAppleBytes: 48 * hardware.GiB,
	},
	{
		Name: "qwen4:35b-a3b", Purpose: "long-context coding, vision, and tool use", Kind: CodingModel,
		SizeBytes: 36_981_025_364, NativeContext: 1048576,
		MinVRAMBytes: 16 * hardware.GiB, MinRAMBytes: 64 * hardware.GiB, MinAppleBytes: 48 * hardware.GiB,
	},
	{
		Name: "qwen3.6:35b", Purpose: "heavy coding and reasoning", Kind: CodingModel,
		SizeBytes: 22_621_314_381, NativeContext: 262144,
		MinVRAMBytes: 16 * hardware.GiB, MinRAMBytes: 64 * hardware.GiB, MinAppleBytes: 64 * hardware.GiB,
	},
	{
		Name: "gemma4:e2b", Purpose: "lightweight vision and screenshots", Kind: VisionModel,
		SizeBytes: 4_587_156_505, NativeContext: 131072,
		MinVRAMBytes: 6 * hardware.GiB, MinRAMBytes: 16 * hardware.GiB, MinAppleBytes: 24 * hardware.GiB,
	},
	{
		Name: "gemma4:12b", Purpose: "vision, screenshots, and tool calls", Kind: VisionModel,
		SizeBytes: 8_021_618_941, NativeContext: 262144,
		MinVRAMBytes: 8 * hardware.GiB, MinRAMBytes: 24 * hardware.GiB, MinAppleBytes: 24 * hardware.GiB,
	},
	{
		Name: "gemma3:12b", Purpose: "previous-generation vision and chat", Kind: VisionModel,
		SizeBytes: 8_164_039_732, NativeContext: 131072,
		MinVRAMBytes: 8 * hardware.GiB, MinRAMBytes: 24 * hardware.GiB, MinAppleBytes: 24 * hardware.GiB,
	},
	{
		Name: "qwen3-coder-next", Purpose: "very large repository-scale coding", Kind: CodingModel,
		SizeBytes: 51_741_611_823, NativeContext: 262144,
		MinVRAMBytes: 24 * hardware.GiB, MinRAMBytes: 64 * hardware.GiB, MinAppleBytes: 64 * hardware.GiB,
	},
	{
		Name: "gpt-oss:120b", Purpose: "high-end local reasoning", Kind: Chat,
		SizeBytes: 65_369_819_583, NativeContext: 131072,
		MinVRAMBytes: 48 * hardware.GiB, MinRAMBytes: 96 * hardware.GiB, MinAppleBytes: 96 * hardware.GiB,
	},
	{
		Name: "qwen3-embedding:0.6b", Purpose: "fast workspace retrieval", Kind: Embedding,
		SizeBytes: 639_150_858, NativeContext: 32768,
		MinVRAMBytes: 6 * hardware.GiB, MinRAMBytes: 16 * hardware.GiB, MinAppleBytes: 24 * hardware.GiB,
	},
	{
		Name: "qwen3-embedding:4b", Purpose: "higher-quality workspace retrieval", Kind: Embedding,
		SizeBytes: 2_496_704_041, NativeContext: 40960,
		MinVRAMBytes: 8 * hardware.GiB, MinRAMBytes: 24 * hardware.GiB, MinAppleBytes: 24 * hardware.GiB,
	},
	{
		Name: "qwen3-embedding:8b", Purpose: "large workspace retrieval", Kind: Embedding,
		SizeBytes: 4_676_805_193, NativeContext: 40960,
		MinVRAMBytes: 8 * hardware.GiB, MinRAMBytes: 24 * hardware.GiB, MinAppleBytes: 24 * hardware.GiB,
	},
	communityModel(communitySpec{
		Name: "qwen3.5-9b-abliterated:q4_k_m", Purpose: "daily chat and coding with reduced refusals", Kind: CodingModel,
		Publisher: "lukey03", Quantization: "Q4_K_M", SizeBytes: 5627044704, NativeContext: 256000,
		MinVRAMGiB: 8, MinRAMGiB: 16, MinAppleGiB: 24,
		Repository: "lukey03/Qwen3.5-9B-abliterated-GGUF", Revision: "dac35c6385d79a6a9fe113d7a3b730348791d37f",
		Filename: "Qwen3.5-9B-abliterated-Q4_K_M.gguf", SHA256: "dba64d0e5cce0739e27535ee0a6b75249eb8006ce8b2d6c060e20750035c4695",
		License: "Apache-2.0", Directory: "qwen3.5-9b-abliterated-q4-k-m",
	}),
	communityModel(communitySpec{
		Name: "gpt-oss-20b-uncensored:mxfp4", Purpose: "balanced uncensored reasoning and general chat", Kind: Chat,
		Publisher: "HauhauCS", Quantization: "MXFP4", SizeBytes: 12109566656, NativeContext: 128000,
		MinVRAMGiB: 12, MinRAMGiB: 32, MinAppleGiB: 32,
		Repository: "HauhauCS/GPT-OSS-20B-Uncensored-HauhauCS-Balanced", Revision: "7a909785d6ac850c97860fb2b0b553bbe015cd81",
		Filename: "GPT-OSS-20B-Uncensored-HauhauCS-MXFP4-Balanced.gguf", SHA256: "0a80af8fbb5539696cfee74e2f525ad3d7a392606633533bb49cfb2a00fb4a8f",
		License: "Other (see model card)", Directory: "gpt-oss-20b-uncensored-mxfp4",
	}),
	communityModel(communitySpec{
		Name: "devstral-small-2-24b-abliterated:q4_k_m", Purpose: "repository-scale coding with reduced refusals", Kind: CodingModel,
		Publisher: "mradermacher", Quantization: "Q4_K_M", SizeBytes: 14333914176, NativeContext: 384000,
		MinVRAMGiB: 12, MinRAMGiB: 32, MinAppleGiB: 32,
		Repository: "mradermacher/Devstral-Small-2-24B-Instruct-abliterated-GGUF", Revision: "09dc967f831cfcd861e5a48323940df49392123f",
		Filename: "Devstral-Small-2-24B-Instruct-abliterated.Q4_K_M.gguf", SHA256: "6f906d34e49035b49079d6a98567ca95baa01b987f9838284628e5100a870ca1",
		License: "Apache-2.0", Directory: "devstral-small-2-24b-abliterated-q4-k-m",
	}),
	communityModel(communitySpec{
		Name: "qwen3.8-27b-heretic:q4_k_m", Purpose: "uncensored 27B coding and reasoning; balanced size", Kind: CodingModel,
		Publisher: "0bserverx", Quantization: "Q4_K_M", SizeBytes: 16547399968, NativeContext: 256000,
		MinVRAMGiB: 16, MinRAMGiB: 48, MinAppleGiB: 48,
		Repository: "0bserverx/Qwen3.8-27B-Heretic-Abliterated-Uncensored-GGUF", Revision: "ab8d7bd81d03117501e4da60cccdff4c80f0eea0",
		Filename: "RVN-Q4_K_M.gguf", SHA256: "6c6789d3eac010a66dd14fc2e77b83b344d82d541937777cff4ea7b8e91d0a95",
		License: "Apache-2.0", Directory: "qwen3.8-27b-heretic-q4-k-m",
	}),
	communityModel(communitySpec{
		Name: "qwen3.8-27b-heretic:q5_k_m", Purpose: "uncensored 27B coding and reasoning; higher quality", Kind: CodingModel,
		Publisher: "0bserverx", Quantization: "Q5_K_M", SizeBytes: 19231099168, NativeContext: 256000,
		MinVRAMGiB: 20, MinRAMGiB: 48, MinAppleGiB: 48,
		Repository: "0bserverx/Qwen3.8-27B-Heretic-Abliterated-Uncensored-GGUF", Revision: "ab8d7bd81d03117501e4da60cccdff4c80f0eea0",
		Filename: "RVN-Q5_K_M.gguf", SHA256: "3996e017c40d7389a865453e2887d6d2952cbefe44c167bac47f0d9f454b9af0",
		License: "Apache-2.0", Directory: "qwen3.8-27b-heretic-q5-k-m",
	}),
}

type communitySpec struct {
	Name, Purpose, Publisher, Quantization string
	Repository, Revision, Filename, SHA256 string
	License, Directory                     string
	Kind                                   Kind
	SizeBytes                              uint64
	NativeContext                          int
	MinVRAMGiB, MinRAMGiB, MinAppleGiB     uint64
}

func communityModel(spec communitySpec) Model {
	return Model{
		Name: spec.Name, Purpose: spec.Purpose, Kind: spec.Kind, Alignment: Uncensored,
		Publisher: spec.Publisher, Quantization: spec.Quantization, ToolSupport: "UNVERIFIED",
		SizeBytes: spec.SizeBytes, NativeContext: spec.NativeContext,
		MinVRAMBytes: spec.MinVRAMGiB * hardware.GiB, MinRAMBytes: spec.MinRAMGiB * hardware.GiB, MinAppleBytes: spec.MinAppleGiB * hardware.GiB,
		Artifact: &Artifact{
			URL:        "https://huggingface.co/" + spec.Repository + "/resolve/" + spec.Revision + "/" + spec.Filename + "?download=true",
			Path:       "models/ollama/imports/" + spec.Directory + "/" + spec.Filename,
			Repository: spec.Repository, Revision: spec.Revision, Filename: spec.Filename,
			SHA256: spec.SHA256, License: spec.License, SizeBytes: spec.SizeBytes,
		},
	}
}

func Recommend(report hardware.Report, workload Workload) []Model {
	result := make([]Model, len(catalog))
	copy(result, catalog)
	for index := range result {
		if result[index].Artifact != nil {
			artifact := *result[index].Artifact
			result[index].Artifact = &artifact
		}
		if result[index].Alignment == "" {
			result[index].Alignment = Standard
		}
		classify(&result[index], report)
	}
	selectPreset(result, workload)
	return result
}

func Lookup(name string) (Model, bool) {
	for _, model := range catalog {
		if model.Name != name {
			continue
		}
		if model.Alignment == "" {
			model.Alignment = Standard
		}
		if model.Artifact != nil {
			artifact := *model.Artifact
			model.Artifact = &artifact
		}
		return model, true
	}
	return Model{}, false
}

func classify(model *Model, report hardware.Report) {
	model.Fit = Unsupported
	model.Reason = "hardware does not meet this model's minimum memory"
	if !report.GPU.Usable {
		return
	}
	if report.GPU.Vendor == hardware.Apple {
		classifyApple(model, report)
		return
	}
	vram := hardware.NormalizedVRAM(report.GPU.VRAMBytes)
	if vram < model.MinVRAMBytes || report.MemoryBytes < model.MinRAMBytes {
		return
	}

	fastCapacity := vram - min(vram, hardware.GiB)
	for _, context := range contextCandidates(vram, model.NativeContext) {
		required := model.SizeBytes + contextReserve(context)
		switch {
		case required <= fastCapacity:
			setFit(model, Fast, context, "model and context stay GPU-resident")
			return
		case required <= vram:
			setFit(model, Tight, context, "fits VRAM with limited runtime headroom")
			return
		}
	}
	if model.SizeBytes+contextReserve(16384) <= report.MemoryBytes-8*hardware.GiB {
		setFit(model, Hybrid, min(16384, model.NativeContext), "runs with CPU and system-memory offload")
	}
}

func classifyApple(model *Model, report hardware.Report) {
	if report.MemoryBytes < model.MinAppleBytes || report.MemoryBytes < 24*hardware.GiB {
		return
	}
	usable := report.MemoryBytes - 8*hardware.GiB
	for _, context := range contextCandidates(usable, model.NativeContext) {
		required := model.SizeBytes + contextReserve(context)
		switch {
		case required <= usable*3/4:
			setFit(model, Fast, context, "fits comfortably in unified memory")
			return
		case required <= usable:
			setFit(model, Tight, context, "fits unified memory with limited system headroom")
			return
		}
	}
}

func setFit(model *Model, fit Fit, context int, reason string) {
	model.Fit = fit
	model.Context = context
	model.Compatible = true
	model.Reason = reason
	if fit == Tight || fit == Hybrid {
		model.Warning = reason
	}
}

func contextCandidates(capacity uint64, native int) []int {
	maximum := 16384
	switch {
	case capacity >= 24*hardware.GiB:
		maximum = 65536
	case capacity >= 8*hardware.GiB:
		maximum = 32768
	}
	candidates := []int{maximum}
	if maximum > 32768 {
		candidates = append(candidates, 32768)
	}
	if maximum > 16384 {
		candidates = append(candidates, 16384)
	}
	for index, context := range candidates {
		candidates[index] = min(context, native)
	}
	return candidates
}

func contextReserve(context int) uint64 {
	switch {
	case context > 32768:
		return 4 * hardware.GiB
	case context > 16384:
		return 2 * hardware.GiB
	default:
		return hardware.GiB
	}
}

func selectPreset(models []Model, workload Workload) {
	coder := "devstral-small-2:24b"
	if model := find(models, "qwen4:35b-a3b"); model != nil && model.Fit == Fast {
		coder = model.Name
	}
	vision := "gemma4:12b"
	if model := find(models, vision); model == nil || !model.Compatible {
		vision = "gemma4:e2b"
	}
	preferred := map[Workload][]string{
		Coding:   {"qwen3.5:9b", coder, "qwen3-embedding:0.6b"},
		General:  {"qwen3.5:9b", "gpt-oss:20b", "qwen3-embedding:0.6b"},
		Vision:   {vision, "qwen3.5:9b"},
		Complete: {"qwen3.5:9b", "gpt-oss:20b", vision, "qwen3-embedding:4b"},
	}
	if workload == Minimal {
		selectMinimal(models)
		return
	}
	for _, name := range preferred[workload] {
		if model := find(models, name); model != nil && model.Compatible {
			model.Selected = true
		}
	}
	if workload != Custom && !hasSelectedChatModel(models) {
		selectMinimal(models)
	}
}

func selectMinimal(models []Model) {
	for _, name := range []string{"qwen3.5:9b", "qwen3.5:4b"} {
		if model := find(models, name); model != nil && model.Fit == Fast {
			model.Selected = true
			return
		}
	}
}

func hasSelectedChatModel(models []Model) bool {
	for _, model := range models {
		if model.Selected && model.Kind != Embedding {
			return true
		}
	}
	return false
}

func find(models []Model, name string) *Model {
	for index := range models {
		if models[index].Name == name {
			return &models[index]
		}
	}
	return nil
}
