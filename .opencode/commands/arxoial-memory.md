---
description: Load or update arxoial persistent memory in opencode-mem
---

Manage persistent project memory for **arxoial** (project: `"arxoial"`) using the opencode-mem MCP server.

Requested mode: `$1` (if empty, treat as `load`). Extra context: `$ARGUMENTS`

## Rules to enforce (do not skip)

- **Strict phase gate:** one phase at a time; never start Phase N+1 until the user explicitly replies `continue`. Phases 1–5 end with exactly `PHASE [N] COMPLETE. Reply "continue" to proceed to Phase [N+1].` Phase 6 ends with final summary and STOP. Do not build `arx update`.
- **Live docs first:** query Context7 MCP and/or Context.dev MCP before writing integration code for Cobra, modernc sqlite, Groq Cloud API, MapTiler, Overpass, Context.dev, or Cloudflare Workers/wrangler+KV. Never hallucinate SDKs/flags/schemas.
- **Zero-cost & Termux-native:** Android Termux ARM64, zero CGO (`modernc.org/sqlite`, never `mattn/go-sqlite3`), never install/invoke headless browsers (Playwright/Puppeteer/Chromium) locally.
- **JSON contract:** every `arx` subcommand supports global `--json` — deterministic JSON on stdout, logs/errors strictly on stderr.
- **Business rules:** price always ₹5,500–₹9,500 (never below ₹5,000 or above ₹9,999); zero-upfront flow (₹0 watermarked demo → ₹2,500–₹3,000 UPI customization lock → balance on final handover); zero calls / 100% async text-only; Arenas 1–4.
- **Credentials & safety:** never use an existing Context.dev API key or demo credentials — ask the user for API keys when needed; use already-saved Cloudflare credentials only for Cloudflare work. Never push `.env`, env vars, real credentials, or secrets. Never delete/uninstall packages, dependencies, or global CLI tools without explicit user consent.
- **Repo:** private GitHub `AgentNex/Arxoial-CLI` (`main`). `PROMPT.md` stays local/gitignored.

## Mode: `load` (default)

1. Call `mem_context({ project: "arxoial", limit: 12 })` — pinned memories come first. Pinned essentials are: `arxoial/project-overview`, `arxoial/non-negotiable-rules`, `arxoial/phase-state`, `arxoial/memory-protocol`.
2. Call `mem_search({ project: "arxoial", query: "phase state" })`, then only targeted searches needed for the current task (e.g. `"phase roadmap"`, `"environment"`, `"repo git"`, `"phase N report"`). Do not dump every memory.
3. Verify the four essential topic keys are pinned; if any is missing/unpinned, call `mem_pin` on its id.
4. Reply with a compact resume brief (keep it short so context stays lean):
   - current phase status and last completed phase + verification evidence,
   - next phase and its scope,
   - credentials/environment status and blockers,
   - repo/git state.
5. Do not start project work unless the user asked for it.

## Mode: `update`

1. Gather the factual state to persist: phase completed, files created/changed, verification commands + exact results, decisions, blockers, env vars needed, git commit/repo state, next phase.
2. Use `mem_save` with stable topic keys so existing memories update in place:
   - `topic_key: "arxoial/phase-state"`, type `decision` — current phase, next phase, verification results, blockers, git state. Then call `mem_pin` on the returned id.
   - `topic_key: "arxoial/phase-N-report"`, type `discovery` — detailed report for the completed phase.
   - Update `arxoial/project-overview`, `arxoial/environment`, `arxoial/repo-and-git`, `arxoial/phase-roadmap`, or `arxoial/non-negotiable-rules` only if they changed.
3. Keep memories concise, factual, and structured. NEVER store secrets, API keys, tokens, `.env` contents, or credentials.
4. Confirm the saved IDs/topic keys and whether pinning succeeded. Reply with a short summary only — do not print full memory contents.
