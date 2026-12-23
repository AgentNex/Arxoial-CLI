---
description: Execute one arxoial phase with memory load, verification, and mandatory memory update
---

Execute **ONLY Phase $1** of the arxoial build. Arguments: `$ARGUMENTS`

## Step 1 — Load memory and phase scope (required)

1. Call `mem_context({ project: "arxoial", limit: 12 })` — pinned memories come first.
2. Call `mem_search({ project: "arxoial", query: "phase $1" })` and `mem_search({ project: "arxoial", query: "phase roadmap" })` if needed. Do not dump all memories.
3. Read `PROMPT.md` section for Phase $1 and the existing code it touches only. Do not load unrelated phases.
4. Use the pinned `arxoial/phase-state` memory to confirm the previous phase is complete and the user has explicitly said `continue` for Phase $1. If not, STOP and ask the user. Never start Phase N+1 before explicit `continue` after Phase N.

## Step 2 — Live docs first

Before writing integration code, query Context7 MCP (`resolve-library-id` + `query-docs`) and/or Context.dev MCP for current endpoints, headers, params, and signatures for every library/service Phase $1 uses (Groq, MapTiler, Overpass, Context.dev, Cloudflare Workers/wrangler+KV, etc.). Do not hallucinate SDKs, flags, or schemas.

## Step 3 — Non-negotiable rules

- **Termux-native, zero-cost, zero CGO:** use `modernc.org/sqlite`, never `mattn/go-sqlite3`. Never install or invoke headless browsers (Playwright/Puppeteer/Chromium) locally.
- **JSON contract:** every `arx` subcommand supports global `--json` — deterministic JSON on stdout, logs/errors strictly on stderr.
- **Business rules:** price always ₹5,500–₹9,500 (never below ₹5,000 or above ₹9,999); zero-upfront flow (₹0 watermarked demo → ₹2,500–₹3,000 UPI customization lock → balance on final handover); zero calls / 100% async text-only; Arenas 1–4 as defined in `PROMPT.md`.
- **Credentials & safety:** never use an existing Context.dev API key or demo credentials — ask the user for API keys when needed. Use already-saved Cloudflare credentials only for Cloudflare-related work. Never commit or push `.env`, env vars, real credentials, or secrets. Never delete/uninstall packages, dependencies, or global CLI tools without explicit user consent.
- **Repo:** private GitHub `AgentNex/Arxoial-CLI` (`main`). `PROMPT.md` stays local/gitignored (never staged).

## Step 4 — Implement and verify

1. Implement only the Phase $1 scope, following existing code patterns and the project layout in `PROMPT.md`.
2. Run the phase-specific verification commands from `PROMPT.md`. For Go changes also run `gofmt -w cmd internal`, `go vet ./...`, `go test -count=1 ./...`, and `CGO_ENABLED=0 go build -o ./arx ./cmd/arx`.
3. Fix all failures before reporting. Never claim success without fresh command output.

## Step 5 — Update memory (required after every phase)

1. `mem_save` with `topic_key: "arxoial/phase-$1-report"`, type `discovery` — files created/changed, decisions, exact verification results, open issues.
2. `mem_save` with `topic_key: "arxoial/phase-state"`, type `decision` — new current phase, next phase, verification summary, blockers, git state. Call `mem_pin` on the returned id.
3. Update `arxoial/project-overview`, `arxoial/environment`, `arxoial/repo-and-git`, or `arxoial/phase-roadmap` only if they changed. NEVER store secrets/API keys/tokens.
4. Confirm saved memory IDs/topic keys in the report.

## Step 6 — Commit and push (if files changed)

1. Stage only intended files explicitly; check `git diff --cached --stat`; ensure `.env`, secrets, and `PROMPT.md` are not staged.
2. Commit with a clear message and `git push origin main`. Decide whether to update the tracked `./arx` binary when the build changed.

## Step 7 — Phase Completion Report and HARD STOP

Print a concise report: files created/modified, test/verification results, any env vars needed, memory IDs updated, commit hash.

- For Phases 1–5, end with exactly:
  `PHASE $1 COMPLETE. Reply "continue" to proceed to Phase [N+1].`
  (replace `[N+1]` with the next phase number).
- For Phase 6, print the final summary (including `git tag v0.1.0 && git push origin v0.1.0`) and STOP.

Do NOT start the next phase.
