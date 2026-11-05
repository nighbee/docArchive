# Live journal

The working memory of the project: what is open, what was done, what was found, and why. It is updated **as work happens**, in the same commit as the code it describes. If this folder disagrees with the code, the code wins and the journal is a bug — fix it.

## Files

| File | Purpose | How it changes |
| --- | --- | --- |
| `JOURNAL.md` | Chronological log of what happened (newest first): work done, findings, decisions, verifications | **Append** an entry for every meaningful change. Never rewrite or delete old entries; correct them with a new entry |
| `2026-11-04_plan.md` | **Canonical open-items tracker** (gaps vs. the spec, bugs, unverified items) with `[ ]`/`[~]`/`[x]` boxes and its own update log | Tick boxes, add notes, add new items; never delete finished items |
| `2026-11-04_improvement_plan.md` | Speed/accuracy improvement backlog with hypotheses and how to measure each | Tick items; record measured numbers when they exist |
| `2026-11-04_implementation_plan.md`, `2026-11-05_detailed_tasks.md` | Work-package plans that were executed (history of how the work was split and owned) | Read-only history; new work packages get a new dated file |

Statuses: `[ ]` open · `[~]` in progress · `[x]` done. Priorities: P0 blocks the POC, P1 blocks the pilot, P2 later.

## Rules for entries

1. **One entry per meaningful change**, in `JOURNAL.md`, newest first: `## YYYY-MM-DD — short title`, then what changed, evidence (command + result), what is **not** verified, links to plan items and the commit.
2. **Evidence or it did not happen.** Write "passes" only for commands actually run; say which ones. Unverified things go under *Not verified*.
3. **Findings are first-class.** A bug or surprise discovered while working gets an entry and a plan item even if it is not fixed now.
4. **Tick the plan box in the same change** that completes the work, with the date and a one-line note; add newly discovered work as new items instead of silently expanding an old one.
5. **Measured numbers replace hypotheses.** When a baseline or benchmark exists, put the number next to the item it validates (or refutes).
6. **Decisions** (why X, not Y) go in the journal entry; reversing one needs a new entry that cites the old.
7. Keep entries short and factual. No marketing language; no claims about accuracy that the evaluation set has not measured.

Full workflow for contributors and agents: see `CLAUDE.md` in the repository root.
