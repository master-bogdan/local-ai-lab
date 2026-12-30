# v0.4.0 · Engine foundation

Prove the planner before connecting it to processes or views. The [roadmap](../roadmap.md) separates this milestone from the complete installer.

| Order | Work | Exit check |
|---|---|---|
| [001](001-installation-planner.md) | Pure existing Ollama and Codex plan | A preselected local model and two compatible external copies yield exactly one isolated settings destination. Invalid input fails closed. |
| 002 | Catalog and local inventory | Distinguish copies by identity and location. Discovery neither starts a server nor assumes ownership. |
| 003 | Clean machine planning | Preview native Ollama and a fitting lightweight chat model with space and download totals. No Docker or full workstation gate. |
| 004 | State and operation journal | Persist revisions and ownership. Reject stale approvals and recover after injected interruptions without altering external files. |
| 005 | Terminal preview | Show both plans, explain blocked choices, recalculate on backtracking and verify cancellation leaves the host untouched. |

Each change must pass its package tests and the existing Go suite. Run race tests on supported hosts. Hold implementation of later rows until their prerequisites have been reviewed. No legacy migration or desktop UI work here.
