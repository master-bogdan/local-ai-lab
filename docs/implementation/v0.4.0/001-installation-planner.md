# Task 001 · Plan reuse of local Ollama and Codex

A developer has a running local Ollama server, a selected installed model and a compatible personal Codex executable. Produce a deterministic preview for a separate Lab Codex session. Discovery provides the facts. See the [blueprint](../../architecture.md) for the wider product.

## Deliverable

Create only `internal/planner/planner.go` and `internal/planner/planner_test.go`. Use Go package `planner` and the standard library. Implement this contract exactly, including field names and types.

```go
type Input struct {
    Endpoint, CodexPath, LabRoot, Model string
    Running, Compatible, Local, Tools bool
    ContextTokens int
}
type Plan struct {
    Endpoint, CodexPath, Model, CodexHome string
    ReuseOllama, ReuseCodex, WarnContext bool
}
func PlanCodex(in Input) (Plan, error)
```

## Acceptance

- Endpoint is a numeric IPv4 or IPv6 loopback address with explicit decimal port 1–65535, e.g. `127.0.0.1:11434` or `[::1]:9000`. Accept the full IPv4 loopback range. Reject zones, IPv4-mapped IPv6, URL syntax, names, unspecified and remote addresses. No DNS.
- CodexPath and LabRoot must be absolute clean POSIX paths other than root. Reject trailing slashes, repeated separators, dot segments, parent traversal, NUL, CR and LF. Interior spaces are valid. Treat the supplied LabRoot as trusted private storage, separate from personal settings.
- Model is a preselected installed tag. Require a nonempty value without whitespace or control characters. Reject a case-insensitive `-cloud` or `:cloud` suffix even if metadata claims local. Running describes Ollama, Compatible describes Codex, and Local and Tools describe the model. Require all four flags.
- Reject negative ContextTokens. Zero means unknown. Set WarnContext for unknown or below 65536 tokens. Exactly 65536 and above need no warning.
- On success preserve Endpoint, CodexPath and Model exactly, set both reuse flags and return the sole settings destination `<LabRoot>/agents/codex` in CodexHome. Do not create it. On any invalid input return the zero Plan and a descriptive non-nil error. Do not include raw user input in errors.
- Pure planning only. No filesystem, environment, network, commands, downloads, hardware checks, Docker, config edits, mutable global state, CLI wiring or fallback installation. Do not change Git or other files.

## Completion

Add table-driven positive and negative tests covering these rules, zero plans on failure and repeatability. Use fictitious paths. Format both files with gofmt. Run `go test -count=1 ./internal/planner` and report the result and any limitations. Stop after this task.
