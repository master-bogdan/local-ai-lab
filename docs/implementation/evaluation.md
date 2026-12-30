# Evaluation of Task 001

Freeze this rubric before delegation. Assess the first submission, with no feedback or edits. Score each check independently, all or nothing. Failed or unverified checks receive zero. Report environmental limitations separately. A nonbuilding package, an external endpoint accepted or an unrequested side effect blocks integration regardless of score.

| Category | Points | Checks |
|---|---:|---|
| Functional correctness | 30 | Exact contract, IPv4 success, IPv6 success, custom port and paths, both reuse flags and settings destination, context boundary. Five each. |
| Reliability | 20 | Reject unsafe endpoints, bad paths, bad models, missing capability flags, and negative context. Four per group, requiring a zero plan and error for all cases. |
| Architecture | 15 | Pure computation, standard library only, deterministic concurrent results. Five each. |
| Test quality | 15 | Meaningful success assertions, negative tables checking zero results, repeatability and boundary coverage. Five each. |
| Code quality | 10 | Formatted and vet clean, clear validation and descriptive errors without input disclosure. Five each. |
| Scope discipline | 10 | Only permitted deliverables, accurate test report and handoff. Five each. |

Use isolated reviewer tests via a Go overlay. Run the author's tests independently, then the overlay with the race detector and the repository suite. Inspect the diff and verify main remains unchanged. Report the branch commit, model, review limitations and disposition. A single run describes one submission only.
