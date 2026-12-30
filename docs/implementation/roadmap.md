# Implementation roadmap

The [blueprint](../architecture.md) defines v1.0. Each milestone below ends in an observable result. Intermediate version numbers are planning labels. The rebuild starts with [fresh state](../adr/0009-start-with-fresh-state.md).

| Target | Demonstration |
|---|---|
| [v0.4.0](v0.4.0/README.md) | The engine previews two setups, distinguishes external copies and recovers a simulated interrupted operation. |
| v0.5 | The terminal performs native setup on a small machine without Docker and recommends a model that fits. |
| v0.6 | Connect or install selected desktop and terminal clients. Launch isolated agents with local models. |
| v0.7 | Manage individual components, updates and optional services. Preserve shared models on removal. |
| v0.8 | Complete graphical first run without opening a terminal. |
| v0.9 | Inspect and change the same installation through the desktop dashboard and terminal. |
| v1.0 | Verify both walkthroughs on Linux and Apple Silicon, offline behavior, external data protection, packaging and documentation. |

Use one engine for both interfaces. Keep remote catalog updates, profile portability, a general repair tool, LAN access and telemetry outside this scope. Windows is excluded permanently.
