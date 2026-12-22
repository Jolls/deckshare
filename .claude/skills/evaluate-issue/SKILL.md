---
name: evaluate-issue
description: Use when kicking off a GitHub issue evaluation (typically in a Sonnet 5.6 medium session) to scope the work and recommend which model + reasoning level the *manager* session that implements it should run at, and whether sub-agents help. Triggers on "evaluate issue #NNN", "triage issue", "what model/level for #NNN". Recommends only — it does not implement.
---

# Evaluate issue → recommend the manager session

> Source: [Jolls/claude-skills](https://github.com/Jolls/claude-skills) (`skills/evaluate-issue`)
> — specialize downstream copies per-project; sync generic fixes both ways.

Your job: scope a GitHub issue and tell the user what model + reasoning level to run the **manager** (implementation) session at, and whether sub-agents would help. Run directly in the current session — never delegate the read/evaluation to a sub-agent. **Recommend only:** no code, plan, edits, branch, or commits.

## Steps

1. Read the issue: `gh issue view <NNN> --comments`. Note any labels (severity/area/type) and linked issues/PRs.
2. Skim what it touches — grep/glob the referenced area(s); check whether it hits schema/migrations, auth/session/security-sensitive code, config/build plumbing, or spans multiple packages/modules. CLAUDE.md → "Model Selection" lists the areas that call for Opus here.
3. Map to the criteria below.
4. Emit the recommendation block, then stop.

## Output (exact shape)

> **#NNN: <issue title>**
> **Manager session:** `<model>-<level>` · **Sub-agents:** yes/no
> **Why:** <one line tying the choice to what the issue touches>
> **Watch-outs:** <optional — e.g. schema change ripples across multiple files; needs integration tests; needs a security review pass>

## Model — Opus 5.6 if any apply, else Sonnet 5.6 (the default)

- Schema/database changes (new or altered tables/columns — ripples across config, migrations, seed data, docs)
- Security-sensitive work — auth, CSRF, session, crypto
- Cross-cutting architecture, or a refactor touching multiple packages/modules together
- Subtle correctness where a wrong fix ships silently (high-severity bug in non-obvious logic)

Sonnet handles the rest: routine handlers, UI/template tweaks, single-file bug fixes, well-scoped features that follow an existing pattern, docs/changelog.

## Level — reasoning effort

The minimum is **Sonnet 5.6 at medium**, for the manager session and any sub-agent. Never recommend `low`, even for mechanical work.

- **medium** — mechanical or already-diagnosed work, a normal multi-file feature (e.g. handler + template), or a bug needing modest investigation. **Default when unsure.**
- **high** — ambiguous scope, many interacting files, subtle correctness/security, or a design decision with ripple effects. Pair with Opus for schema/auth/architecture work.

## Sub-agents

Recommend **yes** when the work splits into independent parallel parts (broad search across multiple packages/areas, several self-contained sub-tasks) or the investigation would balloon the manager's context. Recommend **no** for linear, single-threaded changes — the coordination overhead isn't worth it.

## Guardrails

- Base the call on evidence from the issue and code, not the issue title alone.
- When genuinely on the fence between two levels, name both and say which you'd pick.
