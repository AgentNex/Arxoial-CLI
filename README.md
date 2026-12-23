# arxoial (`arx`)

Zero-cost, Termux-native CLI for finding Indian prospects, auditing their web presence, generating instant demo previews, and closing with async UPI pitches.

Built for Android Termux (ARM64) with pure-Go SQLite (zero CGO), a Groq dual-model router, Context.dev audits, and a Cloudflare Worker demo factory.

## Install on Android Termux

```sh
curl -fsSL https://raw.githubusercontent.com/AgentNex/Arxoial-CLI/main/install.sh | sh
```

The installer detects `arm64`/`amd64`, downloads the latest release binary, and installs to `$PREFIX/bin` on Termux (or `/usr/local/bin` / `$HOME/.local/bin` elsewhere). The `arm64` asset is built for Android/Termux (`GOOS=android`) so Go's runtime does not hit Android's seccomp policy; on other ARM64 Linux systems, build from source.

Build from source instead:

```sh
git clone https://github.com/AgentNex/Arxoial-CLI.git
cd Arxoial-CLI
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o arx ./cmd/arx
```

## Quickstart

```sh
arx init
arx hunt --arena 1 --city "Assagao, Goa" --niche tattoo --limit 10
arx audit --max-credits 20 --min-score 70
arx demo create --lead-id 1
arx pitch --lead-id 1 --channel whatsapp
arx lead update --lead-id 1 --status UPI_LOCK
arx status --json
```

Every command supports the global `--json` flag: deterministic JSON on stdout, logs and errors on stderr.

## Commands

| Command | Purpose |
| --- | --- |
| `arx init` | Create config/database and check required settings |
| `arx status` | Pipeline counts, Context.dev credits, Groq cooldowns |
| `arx hunt --arena 1..4 --city --niche --limit` | Geo (MapTiler + Overpass) or web (Context.dev) lead hunting |
| `arx audit [--lead-id] [--max-credits] [--min-score]` | 0-credit pre-checks, then Context.dev scrape + Groq leak scoring |
| `arx demo create --lead-id <id> [--template estimator\|direct-order\|flagship]` | Publish a watermarked Cloudflare Worker preview |
| `arx pitch --lead-id <id> --channel whatsapp\|ig\|email [--dry-run] [--open]` | Write and deliver an async UPI pitch |
| `arx lead update --lead-id <id> --status UPI_LOCK\|CLOSED\|SKIPPED` | Advance a lead manually |
| `arx ai test` | Groq router connectivity probe |

`arx pitch --dry-run` generates the pitch without sending, logging, or changing the lead. On Termux, non-JSON runs copy the pitch to the clipboard via `termux-clipboard-set`; `--open` also launches the deep link with `termux-open-url`.

## Configuration

Settings resolve in this order: process environment → local `.env` → `~/.arxoial/config.yaml` → defaults.

Required:

```sh
GROQ_API_KEY=
CONTEXT_DEV_API_KEY=
MAPTILER_API_KEY=
ARX_DEMO_WORKER_URL=https://arx-demo-worker.<subdomain>.workers.dev
ARX_DEMO_API_SECRET=
```

Optional:

```sh
ARX_UPI_ID=
BREVO_API_KEY=
ARX_EMAIL_FROM=verified-sender@example.com
ARX_EMAIL_FROM_NAME=Your Studio
ARX_CONTEXT_DEV_MONTHLY_CREDIT_CAP=950
```

Never commit `.env` or real credentials.

## Pricing rules

Project prices always stay in the ₹5,500–₹9,500 band. The zero-upfront flow is:

1. Watermarked demo at ₹0.
2. ₹2,500–₹3,000 UPI lock for customisation.
3. Balance on final live handover.

Outreach is 100% asynchronous and text-only: no calls, no meetings.

## Demo Worker

The preview factory lives in [`edge/demo-worker`](edge/demo-worker/README.md). It is a TypeScript Cloudflare Worker backed by a `DEMOS_KV` namespace, with three light-mode templates and a 14-day TTL for unpaid previews.

```sh
cd edge/demo-worker
npx wrangler kv namespace create DEMOS_KV
npx wrangler secret put ARX_DEMO_API_SECRET
npx wrangler deploy
```

## Development

```sh
gofmt -w cmd internal
go vet ./...
go test ./...
CGO_ENABLED=0 go build -o ./arx ./cmd/arx
```

Worker checks:

```sh
cd edge/demo-worker
npm install
npm run typecheck
npm test
```

Releases are built by `.github/workflows/release.yml` on `v*` tags and published with `arx-linux-arm64`, `arx-linux-amd64`, and `checksums.txt`.

```sh
git tag v0.1.0
git push origin v0.1.0
```
