# Local AI Lab v1.0 technical blueprint

**Status — proposed implementation of the agreed v1 scope.** The [glossary](../GLOSSARY.md) defines the terms. The [decision records](adr/) explain the commitments. Package names, file layout and intermediate release boundaries below are proposals.

The first deliverable is a terminal installer that can complete two real setups without Docker. By v1.0, the Lab's own desktop application must be able to pick up the same installation, guide a beginner through setup and manage subsequent changes.

## Two acceptance scenarios

| | First chat on a small Linux laptop | Add Codex to an existing workstation |
|---|---|---|
| Discovery | CPU only, no Ollama, no Docker | Running local Ollama, a tool-capable model and personal Codex |
| User intent | Chat with AI | Code with AI in the current project |
| Review | Native Ollama, one model that fits, download and disk totals, chat entry point | Reuse exact server, model and executable. Show separate Lab settings and zero downloads |
| Apply | Install for this user, start Ollama locally, pull the selected model and demonstrate a first response | Create isolated Lab settings, verify the executable and model, and launch from the project |
| Must stay untouched | Docker, system services, agent settings | Personal Codex settings and history, existing server lifecycle and model files |

For the first walkthrough use native Ollama chat. Where a terminal session is required, the desktop milestone must also provide a tested graphical chat path through a compatible client. If nothing fits, show the limiting resource and let the user revise the selection before downloading.

## One engine, two interfaces

```mermaid
flowchart TD
    T[Terminal] --> E[Go application engine]
    D[Desktop setup and dashboard] --> E
    E --> I[Discover inventory and machine capabilities]
    I --> P[Plan from goal and choices]
    C[Bundled catalog] --> P
    P --> R[Review changes]
    R -->|Confirmed| A[Apply and verify]
    A --> H[Component handlers]
    A --> S[State and operation journal]
    S --> I
```

Use an in-process Go application layer. Keep navigation, rendering, prompts and window lifecycle in the two interfaces. Both pass typed requests and render the same plans, progress and failures. The desktop toolkit remains open. No background management API is required.

| Responsibility | Starting point | Proposed change |
|---|---|---|
| Setup | [Installer](../internal/app/install.go), [controller](../internal/app/controller.go) | Separate decisions from prompts. Keep orchestration in `internal/app` |
| Terminal | [Menu](../internal/command/menu.go), [commands](../internal/command/runner.go) | Translate answers into requests. Design commands around the new goals, agent shortcuts and optional MCP tools |
| Recommendations | [Hardware](../internal/hardware/assessment.go), [models](../internal/models/catalog.go) | Separate machine facts from full workstation requirements. Evaluate each candidate against the selected goal |
| Deployment | [Runtime plans](../internal/runtime/plan.go), [dependencies](../internal/command/dependencies.go) | Keep Compose behind a handler. Add native Ollama and client handlers. Run prerequisite checks only for selected steps |
| Persistence | [Store](../internal/config/store.go), [layout](../internal/distribution/layout.go), [receipt](../internal/distribution/receipt.go) | Use fresh managed state and discover inventory independently |
| Safety | [Deletion](../internal/app/delete.go), [atomic writes](../internal/fileutil/atomic.go) | Record managed destinations per copy and check them again before cleanup |

### Engine contract

These are proposed Go signatures. All operations accept cancellation. Only Apply and an explicitly requested recovery action may change an installation.

```go
type Engine interface {
    Discover(context.Context, Scope) (Snapshot, error)
    Plan(context.Context, Snapshot, Request) (Plan, error)
    Apply(context.Context, Approval, ProgressSink) (Result, error)
    Recover(context.Context, OperationID, RecoveryChoice, ProgressSink) (Result, error)
}
```

- **Discover** reads saved state and probes only relevant local executables, ports, model inventories, storage and hardware. Never start a stopped runtime or refresh remote versions during discovery. Distinguish missing, stopped, inaccessible and incompatible.
- **Plan** computes a deterministic list of changes. A request carries a goal, selected components, preferred copies, model choices, destinations and network permissions. A plan carries its ID, state revision, ordered steps, reused items, per-volume peak space, downloads, warnings and blocking reasons. Recompute from the request when the user goes back.
- **Apply** accepts a reference to an engine-held plan and its explicit approvals. Lock the installation and recheck revision, ownership, executable identity, free space, ports and connectivity policy. If a material fact changed, return a revised preview. Never accept a shell command from a view.
- **Recover** inspects an interrupted operation before retrying, resuming or cleaning up. Any new cost, elevation or destructive action requires fresh review. Both views display the failed step and a concrete next action.

Use a small handler interface with Probe, Prepare, Apply, Verify and Cleanup operations. Prepare produces data only. Keep process execution, HTTP and filesystem access behind replaceable adapters for tests. Bind catalog IDs to compiled handlers. Keep executable commands out of catalog data.

## Catalog and planning rules

Start with a [bundled catalog and separate inventory](adr/0005-separate-catalog-from-inventory.md). Each catalog entry describes a stable ID, supported versions and platforms, prerequisites, delivery method, verification data, update method, license, accounts, external dependencies and offline capability. Mark guided connections separately from managed installs.

1. Expand Chat, Code, Run models, Full workstation or Custom into editable choices. Desktop and terminal clients can coexist. An existing working runtime can satisfy a client without a model download or workstation assessment.
2. Resolve dependencies and reject cycles. Reuse compatible copies first. Scope dependencies to the selected feature. Keep the existing Open WebUI requirements visible, including Qdrant, SearXNG and an embedding model. Installing a dependency grants no permission to send queries.
3. Apply [platform policy](adr/0006-target-linux-and-macos.md). Preserve existing full workstation checks. For native setups consider CPU and lower-memory machines. Estimate model weights, context memory, system reserve and temporary import space. Group storage estimates by filesystem so two paths on one disk cannot spend the same free space twice.
4. Offer Fast, Balanced and Maximum quality only where feasible. Explain estimates and allow manual selection. Browse by purpose, including lightweight Qwen 3.5 2B and 0.8B chat options. Keep community models opt-in. For agents require local tool support, exclude embedding-only and cloud models, remember choices per agent and warn about contexts below 64K. Distinguish a model's advertised maximum from observed context.
5. Show one beginner recommendation with totals and a customizable preview. Resolve prerequisites before dependents and reverse this order for removals. Flag remaining dependents. Never silently uninstall shared components. Require specific confirmation for elevated operations and large model pulls, including bulk updates.

## Runtime and client boundaries

- **Ollama** — Prefer a compatible loopback server, including a custom local port. Otherwise offer verified per-user native installation. Provide the shell command, offer to keep the managed runtime running and start it on demand. Preserve the lifecycle of externally started processes. Full Linux setups can use Compose or reuse native Ollama. Check port conflicts before starting another runtime.
- **Full workstation expansion** — Route every consumer through the selected endpoint. A Linux container's loopback is separate from the host's. Test a restricted host connection before enabling WebUI with native Ollama. If the connection fails, block that add-on with guidance. Never widen the Ollama listener or duplicate its models as a workaround.
- **Coding agents** — Resolve absolute executable paths and probe capabilities. Distinguish OpenCode Desktop from its CLI even if the binary names collide. Offer a verified private copy. Launch `local-ai-lab codex` with a dedicated child-only `CODEX_HOME` and explicit local provider and model. Launch `local-ai-lab opencode` with isolated configuration, data, state and a private session. Preserve the caller's directory. Avoid editing the user's [global OpenCode configuration](../internal/opencode/merge.go).
- **Desktop clients** — Offer verified OpenCode Desktop installation when supported and official guidance otherwise. Guide Chatbox connections and macOS ChatGPT Codex mode separately. Share models, keep histories separate and disclose client-specific network requirements. An integration that cannot guarantee local inference cannot serve as the default offline path.
- **Add-ons** — Enable agent workspace search and web search independently, only by consent and when configured. Keep image generation and monitoring optional. Enforce [offline mode](adr/0008-keep-core-workflows-offline.md) at every Lab network and subprocess boundary, including status refresh, downloads and search. Permit local IPC and validated loopback endpoints. Block remote redirects and cloud model routing. If a tool may contact an external service and cannot honor offline mode, skip it with an explanation.

## State, failure and recovery

Keep versioned, user-private state in a dedicated directory for the rebuild, independent of application binaries. Use a single writer lock shared by terminal and desktop. A second view can read the last committed revision and refresh after a change. Reject stale approvals.

| Proposed record | Durable information |
|---|---|
| `state.json` | Schema version, revision, chosen goals, selected instance IDs, model preferences per agent, add-ons and permissions |
| Instance entries inside state | Unique copy ID, catalog ID, ownership, verified version, canonical location, runtime association and managed artifact references |
| `operations/<id>.json` | Reviewed intent, original revision, step IDs, state transitions, pre-existing resources, newly created artifacts and verification results |
| Private configuration | Service secrets and isolated agent settings. Refer to them by ID and keep values out of plans, receipts and logs |

Inventory combines saved entries with fresh observations. A path match, process, model tag or reinstall receipt alone never proves [ownership](adr/0002-preserve-external-installations.md). On identity mismatch, prevent mutation until reconciled. A managed launcher using an external executable owns only its own files.

**Write sequence.** Persist the planned step before side effects, mark it running, verify the resulting resource, then record completion. Replace state atomically with the new revision and operation ID before marking the journal committed. Use private file permissions and durable writes, including syncing the containing directory for crash-sensitive renames.

**Interrupted example.** The runtime and model succeeded but Codex installation failed. On restart, probe the actual runtime, model digest and partial installation. Skip verified steps and retry only the missing work. If the process exited after the state write, reconcile the recorded operation ID before attempting another write. Offer cleanup limited to identifiable new, unshared resources. Leave ambiguous files and pre-existing servers alone. Never treat a custom storage root as disposable.

## Breaking release and fresh setup

The first rebuilt release [starts fresh](adr/0009-start-with-fresh-state.md). State clearly in release notes and setup that users must select their goals and components again. Commands, configuration and storage layout can change. Omit v0.3 importers, compatibility aliases and database conversions.

Use a separate state directory and distinct managed service identities. If a destination is already occupied by an unmanaged installation, offer a different location or cancel before writing. Never claim an old data directory, Compose project or model store based on its name.

A working local Ollama server remains discoverable even if an earlier Lab started it. Offer its installed models through normal discovery. Treat that server as external and leave its lifecycle and data alone.

## Incremental delivery and verification

| Milestone | Exit criteria |
|---|---|
| Engine foundation | Demonstrate both plans, fresh state initialization, ownership checks and interrupted operation recovery |
| First terminal release | Complete both walkthroughs on real supported hosts. Review and cancellation work, optional inference checks can be skipped, and ordinary startup makes no Docker calls |
| Subsequent 0.x releases | Remaining clients, guided connections, add-ons, updates and removal use the engine. Exercise offline operation and expansion from native to full setup |
| Desktop milestone | Graphical first run plus launch, runtime health, models and updates. A change made in either interface appears in the other, with separate client conversations |
| v1.0 | Verify both interfaces on Linux and Apple Silicon, using fresh installs and machines with external tools. Refresh the Projects palette, light mode, README, model list, GIF and still image |

### Regression matrix

- **Planner** — Table-test all five goals, low-memory devices, two copies of one tool, custom volumes, missing tool capability and backtracking. Assert that unconfirmed previews have zero side effects and every applied step was reviewed.
- **Fresh setup** — Place unrelated files at a proposed destination and an external server on the default port. Verify setup can select a clean location and reuse the server without modifying the files or claiming ownership. Repeat after cancellation and cleanup.
- **Lifecycle** — Inject failure before and after every step and state replacement. Exercise cancellation, volume disappearance, concurrent views, partially downloaded files and external replacements. Assert preservation of unrelated data and no duplicate work.
- **Local operation** — Use a failing Docker stub and a local fake Ollama server. Assert zero Docker calls for native setup, status, start, stop and verification. Deny outbound access and exercise update checks, model selection, MCP, disabled search, remote redirects and unavailable models.
- **Release checks** — Run `go test -count=1 ./...` and `go test -race ./...`. Run `make check` in connected CI and `make check-deploy` for service changes. Test native packages on Linux amd64, experimental Linux ARM64 and Apple Silicon. Record actual inference and GUI results separately from simulated tests.

**First implementation change.** Write a pure planning test for the existing Ollama + Codex case. Assert reuse of both copies, one isolated settings destination, no downloads, no hardware gate and no Docker operations. Then implement that plan in the new terminal flow before adding the clean-machine path.

**Scope boundary.** Broader diagnostics and guided repair belong to v2. Profile portability, remote catalog distribution, editor integrations and additional runtimes are unscheduled. Windows is permanently excluded. WSL remains unsupported. See [shared management](adr/0004-share-management-across-interfaces.md), [goal-based setup](adr/0001-plan-setup-by-goal.md), [runtime selection](adr/0003-default-to-ollama.md) and [recovery](adr/0007-recover-component-operations.md).
