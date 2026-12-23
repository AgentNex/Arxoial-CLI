# arx Demo Worker

Zero-cost Cloudflare Worker + KV preview factory for `arx demo create`.
It stores self-contained, mobile-first demo pages in `DEMOS_KV` and serves them
at `/demo/:slug`.

## Routes

- `GET /health` — `200 {"service":"arx-demo-worker","status":"ok"}`
- `POST /api/demos` — requires `Authorization: Bearer <ARX_DEMO_API_SECRET>`.
  Validates the lead payload, stores the demo under `slug` (14-day TTL when
  `watermarked` is `true`, no expiry when `false`), and returns
  `{ "url": "https://<worker>/demo/<slug>", "slug": "<slug>" }` with HTTP 200.
- `GET /demo/:slug` — renders the stored HTML page, or a `404` page when the
  preview is missing/expired.

Templates: `estimator`, `direct-order`, `flagship`.

## Local checks

```sh
cd edge/demo-worker
npm install
npm run typecheck   # npx tsc --noEmit
npm test            # Vitest worker tests with an in-memory KV mock
```

> Note: `wrangler dev` requires `workerd`, which may not run on Android/Termux
> ARM64. The Vitest suite invokes the exported Worker `fetch` handler directly.

## Deploy

```sh
cd edge/demo-worker

# 1. Create the KV namespace and copy the returned id into wrangler.toml
npx wrangler kv namespace create DEMOS_KV

# 2. Set the shared bearer secret (use the same value in ARX_DEMO_API_SECRET)
npx wrangler secret put ARX_DEMO_API_SECRET

# 3. Deploy
npx wrangler deploy
```

Then configure the CLI (local `.env` or environment):

```sh
ARX_DEMO_WORKER_URL=https://arx-demo-worker.<your-subdomain>.workers.dev
ARX_DEMO_API_SECRET=<same secret as the Worker>
ARX_UPI_ID=<your-upi-id>   # optional, rendered as the UPI placeholder label
```

## Manual smoke test

```sh
curl -fsS -X POST "$ARX_DEMO_WORKER_URL/api/demos" \
  -H "Authorization: Bearer $ARX_DEMO_API_SECRET" \
  -H "Content-Type: application/json" \
  -d '{"template":"estimator","watermarked":true,"lead":{"name":"Ink Active Studio","city":"Goa","phone":"9876543210","niche":"tattoo","recommended_price_inr":6500}}'

curl -fsS "$ARX_DEMO_WORKER_URL/demo/<slug>" | head
```
