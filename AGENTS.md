# arxoial (`arx`) — Project Instructions

## Persistent memory (REQUIRED)

This project's durable memory lives in the **opencode-mem MCP server** under project name
`arxoial`. Always pass `project: "arxoial"` explicitly — the MCP server process cwd may not be
this repository.

- **At the start of every session / new agent:** load memory before doing project work:
  1. Call `mem_context({ project: "arxoial", limit: 12 })` — pinned memories come first.
  2. Use `mem_search({ project: "arxoial", query: "..." })` only for targeted details.
  3. Do **not** dump full memories or `PROMPT.md` into context; load only what the current phase
     needs.
  - Equivalent command: `/arxoial-memory load` (or simply `/arxoial-memory`).
- **After every phase (and after any major decision):** update memory. Never finish a phase
  without persisting it:
  1. `mem_save` with `topic_key: "arxoial/phase-state"` (type `decision`) — current phase, next
     phase, verification results, blockers, git state. Then `mem_pin` its id.
  2. `mem_save` with `topic_key: "arxoial/phase-N-report"` (type `discovery`) — files, decisions,
     exact verification output, issues.
  3. Update `arxoial/project-overview`, `arxoial/environment`, `arxoial/repo-and-git`, or
     `arxoial/phase-roadmap` only if they changed.
  - Equivalent command: `/arxoial-memory update`.
- **Pinned essential topic keys:** `arxoial/project-overview`,
  `arxoial/non-negotiable-rules`, `arxoial/phase-state`, `arxoial/memory-protocol`. Keep these
  pinned.
- **Never store secrets, API keys, tokens, `.env` contents, or credentials in memory.**
- Use `/arxoial-phase <N>` to execute a phase with the memory load/update workflow enforced.

## Non-negotiable rules (from PROMPT.md)

1. **Strict phase gate:** execute ONLY one phase at a time. Never begin Phase N+1 until the user
   explicitly replies `continue`. End each phase (1–5) with exactly:
   `PHASE [N] COMPLETE. Reply "continue" to proceed to Phase [N+1].`
   Phase 6 ends with the final summary and STOP. Do not build `arx update`.
2. **Live docs first:** before integration code for Cobra, modernc sqlite, Groq Cloud API,
   MapTiler, OSM Overpass, Context.dev, or Cloudflare Workers/wrangler+KV, query Context7 MCP
   and/or Context.dev MCP for current endpoints, headers, params, and signatures. Do not
   hallucinate SDKs/flags/schemas.
3. **Zero-cost & Termux-native:** must run on Android Termux (ARM64 Linux), **zero CGO**
   (`modernc.org/sqlite`, never `mattn/go-sqlite3`). Never install or invoke headless browsers
   (Playwright/Puppeteer/Chromium) locally.
4. **JSON contract:** every `arx` subcommand supports the global `--json` flag — deterministic
   JSON on `stdout`, logs/errors strictly on `stderr`.
5. **Business rules:** price always ₹5,500–₹9,500 (never below ₹5,000, never above ₹9,999);
   zero-upfront flow (watermarked demo ₹0 → ₹2,500–₹3,000 UPI customization lock → balance on
   final handover); zero calls / 100% async text-only; Arenas 1–4 as defined in `PROMPT.md`.
6. **Credentials policy:** do NOT use any already-existing Context.dev API key or demo
   credentials; the user will provide API keys when asked. Use already-saved Cloudflare
   credentials only for Cloudflare Workers-related work. Never commit or push `.env`, env vars,
   real credentials, or secrets.
7. **No removals without consent:** never delete, uninstall, or remove installed packages,
   dependencies, or globally installed CLI tools without asking the user first and receiving
   explicit consent.
8. **Repo:** private GitHub `AgentNex/Arxoial-CLI`, branch `main`. `PROMPT.md` is local and
   gitignored — do not push it. The private repo intentionally tracks the compiled `./arx`,
   `.arxoial/config.yaml` (empty placeholders only), and `.arxoial/arxoial.db` per user request.

## Architecture and current state

- Mission: `arxoial` (`arx`) — zero-cost, Termux-native CLI for lead hunting, site audits,
  instant demos, and async UPI pitches for the Indian market.
- Go module `github.com/arxoial/arxoial` (Go 1.27.4). Layout: `cmd/arx`, `internal/config`,
  `internal/store`; future: `internal/{ai,hunter,auditor,demo,pitch}`, `edge/demo-worker`,
  `.github/workflows/release.yml`, `install.sh`, `README.md`.
- Config precedence: process env > local `.env` > `~/.arxoial/config.yaml` > defaults.
- Required env: `GROQ_API_KEY`, `CONTEXT_DEV_API_KEY`, `MAPTILER_API_KEY`,
  `ARX_DEMO_WORKER_URL`, `ARX_DEMO_API_SECRET`. Optional: `ARX_UPI_ID`, `BREVO_API_KEY`,
  `ARX_CONTEXT_DEV_MONTHLY_CREDIT_CAP` (default `950`).
- **Current state:** Phase 1 complete and verified; Phase 2 (Groq dual-model router) is next and
  has NOT started. Confirm the latest state from pinned memory `arxoial/phase-state` before
  acting.

## Build, test, verify

```sh
gofmt -w cmd internal
go vet ./...
go test -count=1 ./...
CGO_ENABLED=0 go build -o ./arx ./cmd/arx
./arx init --json
./arx status --json
```

Run the phase-specific verification commands listed in `PROMPT.md` before reporting a phase
complete.

## Git workflow

- Stage only intended files explicitly (avoid blind `git add -A`); inspect
  `git diff --cached --stat`; confirm `.env`, secrets, and `PROMPT.md` are not staged; commit and
  `git push origin main`.
- Update opencode-mem before ending a phase and report the memory IDs/topic keys updated.
