<div align="center">

<h1>Local AI Lab</h1>

<p><strong>Terminal-first control center for a private local AI workstation.</strong></p>

<p>Models, coding agents, web search, workspace knowledge, images, and monitoring. No paid API required.</p>

<p>By <a href="https://github.com/master-bogdan">Bogdan Shchavinskyi</a> at <a href="https://bogdanlabs.dev">bogdanlabs.dev</a>.</p>

<p><a href="#install">Install</a> · <a href="#requirements">Requirements</a> · <a href="#models">Models</a> · <a href="#community-models">Uncensored models</a> · <a href="#comfyui-image-packs">Image packs</a> · <a href="#upgrading-from-v02">Upgrade</a></p>

<picture>
  <source media="(prefers-reduced-motion: reduce)" srcset="assets/tui-models.png">
  <img src="assets/tui-demo.gif" width="1200" alt="Local AI Lab model picker showing Qwen 4, Gemma 4, embeddings and the a key that reveals uncensored community models">
</picture>

</div>

## Install

Download and run the native installer for your host. It is a self-contained Go binary with no runtime dependency.

### Linux amd64

```bash
curl -fsSL https://github.com/master-bogdan/local-ai-lab/releases/latest/download/local-ai-lab-installer_linux_amd64 -o /tmp/local-ai-lab-installer
chmod 700 /tmp/local-ai-lab-installer
/tmp/local-ai-lab-installer
```

### Linux ARM64

```bash
curl -fsSL https://github.com/master-bogdan/local-ai-lab/releases/latest/download/local-ai-lab-installer_linux_arm64 -o /tmp/local-ai-lab-installer
chmod 700 /tmp/local-ai-lab-installer
/tmp/local-ai-lab-installer
```

### Apple Silicon macOS

```bash
curl -fsSL https://github.com/master-bogdan/local-ai-lab/releases/latest/download/local-ai-lab-installer_darwin_arm64 -o /tmp/local-ai-lab-installer
chmod 700 /tmp/local-ai-lab-installer
/tmp/local-ai-lab-installer
```

### Launch the control center

The installer shows the exact version, platform, application path, and command path before writing. It verifies SHA-256 checksums and also verifies GitHub release integrity and build provenance when `gh` is available. It installs only the control center. You choose [models](#models) and services on first launch.

Run it from any directory.

```bash
local-ai-lab
```

## Requirements

| Host | Minimum | Status |
|---|---|---|
| Linux amd64 with NVIDIA or AMD GPU | 6 GiB VRAM, 16 GiB RAM | supported |
| Linux amd64 with Vulkan-capable AMD or Intel GPU | 6 GiB VRAM, 16 GiB RAM | experimental |
| Linux ARM64 with a supported GPU runtime | service-dependent | experimental |
| Apple Silicon macOS | 24 GiB unified memory | supported |

Fedora, Ubuntu, and Arch Linux are supported. CPU-only systems, Intel Macs, Windows, and WSL are rejected. GPU drivers must already work on the host. Linux setup can install Docker and supported container runtime packages after showing exact commands and receiving confirmation. macOS requires Homebrew and Docker Desktop.

## Use

1. Choose **Install Local AI Lab**. The hardware check measures memory and disk space before recommending [models](#models).
2. Review the models, services, paths and system changes. Setup leaves all services stopped.
3. Choose **Start or switch workload** for coding, image generation, infrastructure or both engines. Open **Service status and URLs** to find running services.

Use **Optional setup** to configure ComfyUI, monitoring or OpenCode. Choose **Index a workspace** to make a Git repository searchable by local agents.

When you exit, you can keep services running or stop them. Reopen `local-ai-lab` to inspect logs or stop services later.

## Upgrading from v0.2

1. Stop lab services and back up your data directory. The default is `data` under the [local data root](#local-data). Include the entire `qdrant` directory if you use workspace search or Open WebUI.
2. Choose **Application** → **Check for updates** and restart `local-ai-lab`. Existing model selections stay in place. Choose **Manage models** to download [additional models](#models).
3. On the first start with existing Qdrant collections, confirm the upgrade after checking your backup. The lab runs Qdrant 1.19.2 and 1.20.4 in order before starting 1.21.0. If interrupted, start again to resume from the last completed step. Fresh installations skip these steps.

The [Qdrant upgrade](https://qdrant.tech/documentation/upgrades/) changes the index on disk. Rolling back the application leaves databases at their newer versions. Restore the matching backup before starting older services.

## Included Tools

| Tool | Purpose |
|---|---|
| Ollama | local model runtime |
| OpenCode | terminal coding agent installed separately and configured in the TUI |
| Open WebUI | browser chat and local RAG |
| SearXNG | local web-search gateway |
| Qdrant | workspace vector search |
| ComfyUI | separate image-generation flow |
| Prometheus, Grafana, cAdvisor | predefined metrics, alerts, and dashboard |

## Models

During setup, choose **Minimal** for one fast chat model, **Coding agent** for repository work, or **Vision** for screenshots. **General and reasoning** adds a reasoning model when it fits. **Complete lab** combines coding, reasoning, vision and retrieval. **Custom** starts with an empty selection.

In the picker, press **Tab** to filter by task, **a** to browse [uncensored community models](#community-models), **Space** to toggle a model and **Enter** to review your choices. To add a model later, open **Manage models** → **Install model** and enter the exact name from the table, such as `gemma4:12b`.

### How to read the tables

- **Download** is the estimated size of the model files. Leave extra disk space for services and imports.
- **Linux** lists minimum GPU VRAM / system RAM in GiB. **Mac** lists minimum unified memory in GiB for Apple Silicon.
- **Native tokens** shows the model's maximum context. The lab selects a working context of up to 65,536 tokens based on available memory.

The picker rates each model for your hardware. `FAST` fits with memory to spare. `TIGHT` leaves little headroom. `HYBRID` uses system memory and CPU offload. `UNSUPPORTED` disables selection.

### Coding and reasoning

For a 6 GiB GPU with 16 GiB RAM, start with `qwen3.5:4b`. The coding preset recommends Qwen 4 when the picker rates it `FAST`. Otherwise it offers Devstral Small 2 when compatible.

| Model | Use | Download | Linux | Mac | Native tokens |
|---|---|---:|---:|---:|---:|
| `qwen3.5:4b` | Lightweight coding | 3.1 GiB | 6 / 16 | 24 | 262,144 |
| `qwen3.5:9b` | Daily coding and tools | 6.1 GiB | 8 / 16 | 24 | 262,144 |
| `devstral-small-2:24b` | Repository tasks | 14.1 GiB | 12 / 32 | 32 | 393,216 |
| `qwen3.8:27b` | Coding, vision and tools | 16.5 GiB | 12 / 48 | 48 | 262,144 |
| `qwen3.6:35b` | Coding and reasoning | 21.1 GiB | 16 / 64 | 64 | 262,144 |
| `qwen4:35b-a3b` | Long-context coding and vision | 34.4 GiB | 16 / 64 | 48 | 1,048,576 |
| `qwen3-coder-next` | Large repositories | 48.2 GiB | 24 / 64 | 64 | 262,144 |
| `gpt-oss:20b` | Reasoning and agents | 12.8 GiB | 12 / 32 | 32 | 131,072 |
| `gpt-oss:120b` | Large reasoning tasks | 60.9 GiB | 48 / 96 | 96 | 131,072 |

### Vision and workspace search

Vision presets prefer Gemma 4 12B and fall back to E2B on smaller systems. Workspace search uses an embedding model to find related text. Setup adds `qwen3-embedding:0.6b` if you enable knowledge or Open WebUI without selecting an embedding model.

| Model | Use | Download | Linux | Mac | Native tokens |
|---|---|---:|---:|---:|---:|
| `gemma4:e2b` | Lightweight vision | 4.3 GiB | 6 / 16 | 24 | 131,072 |
| `gemma4:12b` | Screenshots and tools | 7.5 GiB | 8 / 24 | 24 | 262,144 |
| `gemma3:12b` | Legacy vision and chat | 7.6 GiB | 8 / 24 | 24 | 131,072 |
| `qwen3-embedding:0.6b` | Fast retrieval | 609.5 MiB | 6 / 16 | 24 | 32,768 |
| `qwen3-embedding:4b` | Complete lab retrieval | 2.3 GiB | 8 / 24 | 24 | 40,960 |
| `qwen3-embedding:8b` | Large embedding model | 4.4 GiB | 8 / 24 | 24 | 40,960 |

### Community models

To see all five **uncensored models**, set the task filter to **All** with **Tab**. Press **a** to cycle through **Standard** → **Uncensored** → **All**.

Presets never select these models. They require explicit confirmation and tool calling is unverified. The lab downloads each file from a [pinned revision](internal/models/catalog.go) and verifies its SHA-256 checksum before importing it into Ollama. Allow space for both the download and the import.

| Model | Publisher | Download | Linux | Mac | Native tokens |
|---|---|---:|---:|---:|---:|
| `qwen3.5-9b-abliterated:q4_k_m` | lukey03 | 5.2 GiB | 8 / 16 | 24 | 256,000 |
| `gpt-oss-20b-uncensored:mxfp4` | HauhauCS | 11.3 GiB | 12 / 32 | 32 | 128,000 |
| `devstral-small-2-24b-abliterated:q4_k_m` | mradermacher | 13.3 GiB | 12 / 32 | 32 | 384,000 |
| `qwen3.8-27b-heretic:q4_k_m` | 0bserverx | 15.4 GiB | 16 / 48 | 48 | 256,000 |
| `qwen3.8-27b-heretic:q5_k_m` | 0bserverx | 17.9 GiB | 20 / 48 | 48 | 256,000 |

### ComfyUI image packs

Choose **Optional setup** → **Image generation** to configure ComfyUI on Linux with CUDA or ROCm, or on Apple Silicon. The lab recommends a [starter pack](internal/comfy/catalog.go) for your GPU and asks before downloading it.

| Pack | Contents | Download | Recommended for |
|---|---|---:|---|
| `sd15` | Stable Diffusion 1.5 FP16 | 2.0 GiB | Linux GPUs below 8 GiB VRAM |
| `flux2-klein-4b` | FLUX.2 Klein 4B FP8, Qwen 3 4B text encoder and FLUX.2 VAE | 11.6 GiB | Linux GPUs with 8 GiB VRAM or more and Apple Silicon |

## Local Data

The default root depends on your platform.

- Linux: `${XDG_DATA_HOME:-~/.local/share}/local-ai-lab`
- macOS: `~/Library/Application Support/local-ai-lab`

Application versions, configuration, models, indexes, cached searches, generated images, service data, and monitoring history remain local. Services bind to `127.0.0.1`. Other processes running as your user can still access localhost APIs. Web searches and downloads use the internet.

A preserved reinstall receipt can restore model and service choices. It excludes secrets, prompts, search history, logs and indexed workspace paths.

Choose **Application** → **Uninstall** for application-only removal, full removal with reinstall choices preserved, or absolute removal. Docker, GPU drivers, Homebrew, native apps, and shared upstream container images are never removed.

## Development

Use the Go version in [go.mod](go.mod). From a source checkout, run the control center or the tests with Make.

```bash
make start
make test
```

`make start` builds a repository-local development binary and uses the same lab data as an installed release. It does not install a global command.

`make check` verifies dependencies, formatting, static analysis, race tests and known Go vulnerabilities. `make check-deploy` checks Compose configurations, the Grafana dashboard and Prometheus rules with Docker Compose and jq.

To test the Qdrant upgrade, leave loopback port 6333 free and run the following command. It creates a disposable Compose project, writes a sample vector under Qdrant 1.18.3 and searches for it after the upgrade.

```bash
go test -count=1 -tags=integration -run TestQdrantUpgradePreservesWorkspaceSearch ./internal/runtime
```

## License

Local AI Lab source and configuration are MIT licensed. See [LICENSE](LICENSE). Downloaded models, containers, applications, and dependencies retain their upstream licenses.
