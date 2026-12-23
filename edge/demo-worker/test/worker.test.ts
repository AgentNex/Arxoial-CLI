import { beforeEach, describe, expect, it } from "vitest";
import worker from "../src/index";
import type { Env } from "../src/index";

const SECRET = "test_demo_secret";
const ORIGIN = "https://demo.example.workers.dev";
const PREVIEW_TTL_SECONDS = 14 * 24 * 60 * 60;

class MemoryKV {
  entries = new Map<string, { value: string; options?: KVNamespacePutOptions }>();

  async get(key: string, type?: string): Promise<unknown> {
    const entry = this.entries.get(key);
    if (!entry) return null;
    if (type === "json") return JSON.parse(entry.value);
    return entry.value;
  }

  async put(key: string, value: string, options?: KVNamespacePutOptions): Promise<void> {
    this.entries.set(key, { value, options });
  }

  async delete(key: string): Promise<void> {
    this.entries.delete(key);
  }
}

type WorkerHandler = {
  fetch: (request: Request, env: Env, ctx: ExecutionContext) => Promise<Response>;
};

const handler = worker as unknown as WorkerHandler;

function executionContext(): ExecutionContext {
  return {
    waitUntil() {},
    passThroughOnException() {},
  } as unknown as ExecutionContext;
}

function makeEnv(kv = new MemoryKV()): { env: Env; kv: MemoryKV } {
  return {
    env: {
      DEMOS_KV: kv as unknown as KVNamespace,
      ARX_DEMO_API_SECRET: SECRET,
    },
    kv,
  };
}

function lead(overrides: Record<string, unknown> = {}) {
  return {
    id: 7,
    arena: 1,
    niche: "tattoo",
    name: "Ink Active Studio",
    city: "Goa",
    phone: "9876543210",
    instagram: "@inkactive",
    website: "https://inkactive.example",
    pain_point: "Sending high-ticket tattoo traffic to raw IG DMs with no price filter",
    recommended_template: "estimator",
    recommended_price_inr: 6500,
    whatsapp_hook: "Here is a 30-second fix for your bookings.",
    ...overrides,
  };
}

function demoBody(overrides: Record<string, unknown> = {}) {
  return {
    slug: "ink-active-preview",
    template: "estimator",
    watermarked: true,
    upi_id: "arx@upi",
    lead: lead(),
    ...overrides,
  };
}

async function postDemo(
  env: Env,
  body: unknown,
  options: { secret?: string | null; url?: string } = {},
): Promise<Response> {
  const headers = new Headers({ "Content-Type": "application/json" });
  if (options.secret === null) {
    // No Authorization header at all.
  } else if (options.secret === undefined) {
    headers.set("Authorization", `Bearer ${SECRET}`);
  } else {
    headers.set("Authorization", options.secret === "" ? "Bearer " : `Bearer ${options.secret}`);
  }
  return handler.fetch(
    new Request(`${options.url ?? ORIGIN}/api/demos`, {
      method: "POST",
      headers,
      body: typeof body === "string" ? body : JSON.stringify(body),
    }),
    env,
    executionContext(),
  );
}

async function getDemo(env: Env, slug: string): Promise<Response> {
  return handler.fetch(new Request(`${ORIGIN}/demo/${slug}`, { method: "GET" }), env, executionContext());
}

describe("arx demo worker", () => {
  let env: Env;
  let kv: MemoryKV;

  beforeEach(() => {
    ({ env, kv } = makeEnv());
  });

  it("returns health status", async () => {
    const response = await handler.fetch(new Request(`${ORIGIN}/health`, { method: "GET" }), env, executionContext());
    expect(response.status).toBe(200);
    expect(await response.json()).toEqual({ service: "arx-demo-worker", status: "ok" });
  });

  it("rejects POST /api/demos without a valid bearer token", async () => {
    for (const secret of [null, "", "wrong_secret"]) {
      const response = await postDemo(env, demoBody(), { secret });
      expect(response.status).toBe(401);
      const body = (await response.json()) as { error: string };
      expect(body.error).toBe("unauthorized");
    }
    expect(kv.entries.size).toBe(0);
  });

  it("rejects POST /api/demos when the worker secret is not configured", async () => {
    const { env: unconfigured } = makeEnv();
    delete unconfigured.ARX_DEMO_API_SECRET;
    const response = await postDemo(unconfigured, demoBody());
    expect(response.status).toBe(503);
    expect(await response.json()).toEqual({ error: "demo_worker_not_configured" });
  });

  it("validates the demo payload", async () => {
    const cases: Array<{ name: string; body: unknown }> = [
      { name: "invalid json", body: "{" },
      { name: "missing template", body: demoBody({ template: undefined }) },
      { name: "unknown template", body: demoBody({ template: "neon" }) },
      { name: "missing lead", body: demoBody({ lead: undefined }) },
      { name: "missing lead name", body: demoBody({ lead: lead({ name: "  " }) }) },
      { name: "bad price", body: demoBody({ lead: lead({ recommended_price_inr: 1000 }) }) },
      { name: "bad arena", body: demoBody({ lead: lead({ arena: 9 }) }) },
      { name: "bad slug", body: demoBody({ slug: "../evil" }) },
    ];
    for (const tc of cases) {
      const response = await postDemo(env, tc.body);
      expect(response.status, tc.name).toBe(400);
      const body = (await response.json()) as { error: string };
      expect(body.error, tc.name).toBe("invalid_payload");
    }
    expect(kv.entries.size).toBe(0);
  });

  it("stores a watermarked estimator preview with a 14-day TTL and renders it", async () => {
    const response = await postDemo(env, demoBody());
    expect(response.status).toBe(200);
    expect(response.headers.get("Content-Type")).toContain("application/json");
    expect(await response.json()).toEqual({
      url: `${ORIGIN}/demo/ink-active-preview`,
      slug: "ink-active-preview",
    });

    const entry = kv.entries.get("ink-active-preview");
    expect(entry).toBeDefined();
    expect(entry?.options?.expirationTtl).toBe(PREVIEW_TTL_SECONDS);
    const stored = JSON.parse(entry?.value ?? "{}") as Record<string, unknown>;
    expect(stored.template).toBe("estimator");
    expect(stored.watermarked).toBe(true);
    expect((stored.lead as Record<string, unknown>).name).toBe("Ink Active Studio");

    const page = await getDemo(env, "ink-active-preview");
    expect(page.status).toBe(200);
    expect(page.headers.get("Content-Type")).toContain("text/html");
    const html = await page.text();
    expect(html).toContain("<!doctype html>");
    expect(html).toContain('data-template="estimator"');
    expect(html).toContain("Ink Active Studio");
    expect(html).toContain("wa.me");
    expect(html).toContain("LIVE PREVIEW · FINALIZE TO REMOVE");
    expect(html).toContain("#FFFFFF");
    expect(html).toContain("#FAF8F5");
    expect(html).toContain("#1C1917");
    expect(html).toContain("#1D4ED8");
    expect(html).toContain("#0D9488");
    expect(html).toContain('name="viewport"');
    expect(html).toContain("Quote");
    expect(html).toContain("Placement");
    expect(html).toContain("Scope");
    expect(html).toContain("http://www.w3.org/2000/svg");
  });

  it("defaults watermarked to true and generates a slug when omitted", async () => {
    const body = demoBody();
    delete (body as Record<string, unknown>).watermarked;
    delete (body as Record<string, unknown>).slug;
    const response = await postDemo(env, body);
    expect(response.status).toBe(200);
    const parsed = (await response.json()) as { url: string; slug: string };
    expect(parsed.slug).toMatch(/^[a-z0-9]+(?:-[a-z0-9]+)*$/);
    expect(parsed.url).toBe(`${ORIGIN}/demo/${parsed.slug}`);
    const entry = kv.entries.get(parsed.slug);
    expect(entry?.options?.expirationTtl).toBe(PREVIEW_TTL_SECONDS);
    expect(JSON.parse(entry?.value ?? "{}").watermarked).toBe(true);
  });

  it("renders an unwatermarked direct-order catalog without preview TTL or watermark", async () => {
    const response = await postDemo(
      env,
      demoBody({ slug: "ink-direct-order", template: "direct-order", watermarked: false }),
    );
    expect(response.status).toBe(200);
    const entry = kv.entries.get("ink-direct-order");
    expect(entry).toBeDefined();
    expect(entry?.options?.expirationTtl).toBeUndefined();

    const page = await getDemo(env, "ink-direct-order");
    expect(page.status).toBe(200);
    const html = await page.text();
    expect(html).toContain('data-template="direct-order"');
    expect(html).toContain("Commission");
    expect(html).toContain("catalog");
    expect(html).toContain("cart");
    expect(html).toContain("UPI");
    expect(html).toContain("wa.me");
    expect(html).not.toContain("LIVE PREVIEW · FINALIZE TO REMOVE");
  });

  it("renders the flagship portfolio and trust/hygiene vault template", async () => {
    const response = await postDemo(
      env,
      demoBody({ slug: "ink-flagship", template: "flagship", watermarked: true }),
    );
    expect(response.status).toBe(200);
    const page = await getDemo(env, "ink-flagship");
    expect(page.status).toBe(200);
    const html = await page.text();
    expect(html).toContain('data-template="flagship"');
    expect(html).toContain("Portfolio");
    expect(html).toContain("Trust");
    expect(html).toContain("Hygiene");
    expect(html).toContain("<details");
    expect(html).toContain("wa.me");
    expect(html).toContain("LIVE PREVIEW · FINALIZE TO REMOVE");
  });

  it("escapes lead data before rendering HTML and inline JSON", async () => {
    const payload = demoBody({
      slug: "xss-preview",
      lead: lead({
        name: `Evil <script>alert("x")</script> Studio`,
        city: `Goa </script><img src=x onerror=alert(1)>`,
        pain_point: `<b>bold</b> & "quoted"`,
      }),
    });
    const response = await postDemo(env, payload);
    expect(response.status).toBe(200);
    const page = await getDemo(env, "xss-preview");
    expect(page.status).toBe(200);
    const html = await page.text();
    expect(html).not.toContain(`<script>alert("x")</script>`);
    expect(html).not.toContain(`</script><img src=x onerror=alert(1)>`);
    expect(html).toContain("&lt;script&gt;alert");
    expect(html).toContain("&lt;/script&gt;&lt;img");
  });

  it("returns 404 for missing previews and unknown routes", async () => {
    const missing = await getDemo(env, "does-not-exist");
    expect(missing.status).toBe(404);
    expect(missing.headers.get("Content-Type")).toContain("text/html");
    expect(await missing.text()).toContain("Preview not found");

    const unknown = await handler.fetch(new Request(`${ORIGIN}/nope`, { method: "GET" }), env, executionContext());
    expect(unknown.status).toBe(404);

    const wrongMethod = await handler.fetch(
      new Request(`${ORIGIN}/api/demos`, { method: "GET" }),
      env,
      executionContext(),
    );
    expect(wrongMethod.status).toBe(405);
    expect(wrongMethod.headers.get("Allow")).toBe("POST");
  });
});
