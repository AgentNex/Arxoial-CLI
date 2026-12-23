import {
  renderDemo,
  renderNotFound,
  TEMPLATE_IDS,
  type DemoLead,
  type StoredDemo,
  type TemplateId,
} from "./templates";

export interface Env {
  DEMOS_KV: KVNamespace;
  ARX_DEMO_API_SECRET?: string;
}

export const PREVIEW_TTL_SECONDS = 14 * 24 * 60 * 60;
const MAX_BODY_BYTES = 128 * 1024;
const SLUG_RE = /^[a-z0-9](?:[a-z0-9-]{0,46}[a-z0-9])?$/;

const HTML_SECURITY_HEADERS: Record<string, string> = {
  "Content-Type": "text/html; charset=utf-8",
  "Cache-Control": "no-store",
  "X-Content-Type-Options": "nosniff",
  "Referrer-Policy": "no-referrer",
  "Content-Security-Policy":
    "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'",
};

function json(data: unknown, status = 200, headers: Record<string, string> = {}): Response {
  return new Response(JSON.stringify(data), {
    status,
    headers: {
      "Content-Type": "application/json; charset=utf-8",
      "Cache-Control": "no-store",
      "X-Content-Type-Options": "nosniff",
      ...headers,
    },
  });
}

function html(body: string, status = 200): Response {
  return new Response(body, { status, headers: HTML_SECURITY_HEADERS });
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function timingSafeEqual(a: string, b: string): boolean {
  const encoder = new TextEncoder();
  const left = encoder.encode(a);
  const right = encoder.encode(b);
  if (left.length !== right.length) return false;
  let diff = 0;
  for (let i = 0; i < left.length; i += 1) {
    diff |= (left[i] ?? 0) ^ (right[i] ?? 0);
  }
  return diff === 0;
}

function isAuthorized(request: Request, secret: string): boolean {
  const header = request.headers.get("Authorization") ?? "";
  if (!header.startsWith("Bearer ")) return false;
  const token = header.slice("Bearer ".length);
  if (token.length === 0) return false;
  return timingSafeEqual(token, secret);
}

function readString(
  source: Record<string, unknown>,
  key: string,
  maxLength: number,
  required = false,
): string | null {
  const value = source[key];
  if (value === undefined || value === null) {
    return required ? null : "";
  }
  if (typeof value !== "string") return null;
  const trimmed = value.trim();
  if (required && trimmed.length === 0) return null;
  if (trimmed.length > maxLength) return null;
  return trimmed;
}

function readOptionalInt(source: Record<string, unknown>, key: string): number | null | undefined {
  const value = source[key];
  if (value === undefined || value === null) return undefined;
  if (typeof value !== "number" || !Number.isInteger(value)) return null;
  return value;
}

interface ValidatedPayload {
  slug?: string;
  template: TemplateId;
  watermarked: boolean;
  upiId: string;
  lead: DemoLead;
}

function validatePayload(input: unknown): { ok: true; value: ValidatedPayload } | { ok: false; detail: string } {
  if (!isRecord(input)) return { ok: false, detail: "body must be a JSON object" };

  const templateRaw = input.template;
  if (typeof templateRaw !== "string") return { ok: false, detail: "template is required" };
  const template = templateRaw.trim().toLowerCase();
  if (!(TEMPLATE_IDS as readonly string[]).includes(template)) {
    return { ok: false, detail: "template must be estimator, direct-order, or flagship" };
  }

  let watermarked = true;
  if (input.watermarked !== undefined && input.watermarked !== null) {
    if (typeof input.watermarked !== "boolean") return { ok: false, detail: "watermarked must be a boolean" };
    watermarked = input.watermarked;
  }

  let slug: string | undefined;
  if (input.slug !== undefined && input.slug !== null) {
    if (typeof input.slug !== "string") return { ok: false, detail: "slug must be a string" };
    const trimmed = input.slug.trim();
    if (trimmed.length > 0) {
      if (!SLUG_RE.test(trimmed)) return { ok: false, detail: "slug must use lowercase letters, digits, and hyphens" };
      slug = trimmed;
    }
  }

  const upiRaw = input.upi_id;
  if (upiRaw !== undefined && upiRaw !== null && typeof upiRaw !== "string") {
    return { ok: false, detail: "upi_id must be a string" };
  }
  const upiId = typeof upiRaw === "string" ? upiRaw.trim() : "";
  if (upiId.length > 120) return { ok: false, detail: "upi_id is too long" };

  if (!isRecord(input.lead)) return { ok: false, detail: "lead object is required" };
  const rawLead = input.lead;

  const name = readString(rawLead, "name", 120, true);
  if (name === null) return { ok: false, detail: "lead.name is required and must be a non-empty string" };
  const niche = readString(rawLead, "niche", 80);
  const city = readString(rawLead, "city", 80);
  const phone = readString(rawLead, "phone", 30);
  const instagram = readString(rawLead, "instagram", 100);
  const website = readString(rawLead, "website", 300);
  const painPoint = readString(rawLead, "pain_point", 600);
  const recommendedTemplate = readString(rawLead, "recommended_template", 40);
  const whatsappHook = readString(rawLead, "whatsapp_hook", 600);
  if (
    niche === null ||
    city === null ||
    phone === null ||
    instagram === null ||
    website === null ||
    painPoint === null ||
    recommendedTemplate === null ||
    whatsappHook === null
  ) {
    return { ok: false, detail: "lead fields must be strings within length limits" };
  }

  let arena: number | undefined;
  const arenaValue = readOptionalInt(rawLead, "arena");
  if (arenaValue === null || (arenaValue !== undefined && (arenaValue < 1 || arenaValue > 4))) {
    return { ok: false, detail: "lead.arena must be between 1 and 4" };
  }
  if (arenaValue !== undefined && arenaValue !== 0) arena = arenaValue;

  let price: number | undefined;
  const priceValue = readOptionalInt(rawLead, "recommended_price_inr");
  if (
    priceValue === null ||
    (priceValue !== undefined && priceValue !== 0 && (priceValue < 5500 || priceValue > 9500))
  ) {
    return { ok: false, detail: "lead.recommended_price_inr must be 0 or between 5500 and 9500" };
  }
  if (priceValue !== undefined && priceValue !== 0) price = priceValue;

  const idValue = readOptionalInt(rawLead, "id");
  if (idValue === null || (idValue !== undefined && idValue < 0)) {
    return { ok: false, detail: "lead.id must be non-negative" };
  }

  const lead: DemoLead = {
    name,
    ...(idValue !== undefined && idValue > 0 ? { id: idValue } : {}),
    ...(arena !== undefined ? { arena } : {}),
    ...(niche ? { niche } : {}),
    ...(city ? { city } : {}),
    ...(phone ? { phone } : {}),
    ...(instagram ? { instagram } : {}),
    ...(website ? { website } : {}),
    ...(painPoint ? { pain_point: painPoint } : {}),
    ...(recommendedTemplate ? { recommended_template: recommendedTemplate } : {}),
    ...(price !== undefined ? { recommended_price_inr: price } : {}),
    ...(whatsappHook ? { whatsapp_hook: whatsappHook } : {}),
  };

  return {
    ok: true,
    value: {
      ...(slug ? { slug } : {}),
      template: template as TemplateId,
      watermarked,
      upiId,
      lead,
    },
  };
}

function slugifyName(name: string): string {
  const base = name
    .toLowerCase()
    .normalize("NFKD")
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 32)
    .replace(/-+$/g, "");
  return base || "preview";
}

function randomSuffix(): string {
  const bytes = new Uint8Array(4);
  crypto.getRandomValues(bytes);
  return Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");
}

async function generateUniqueSlug(kv: KVNamespace, leadName: string): Promise<string> {
  const base = slugifyName(leadName);
  for (let attempt = 0; attempt < 5; attempt += 1) {
    const candidate = `${base}-${randomSuffix()}`;
    const existing = await kv.get(candidate);
    if (existing === null) return candidate;
  }
  return `${base}-${Date.now().toString(36)}`;
}

async function handleCreateDemo(request: Request, env: Env): Promise<Response> {
  if (request.method !== "POST") {
    return json({ error: "method_not_allowed" }, 405, { Allow: "POST" });
  }

  const secret = (env.ARX_DEMO_API_SECRET ?? "").trim();
  if (secret.length === 0) {
    return json({ error: "demo_worker_not_configured" }, 503);
  }
  if (!env.DEMOS_KV) {
    return json({ error: "demo_worker_not_configured" }, 503);
  }
  if (!isAuthorized(request, secret)) {
    return json({ error: "unauthorized" }, 401, { "WWW-Authenticate": "Bearer" });
  }

  const contentLength = Number(request.headers.get("Content-Length") ?? "0");
  if (Number.isFinite(contentLength) && contentLength > MAX_BODY_BYTES) {
    return json({ error: "payload_too_large" }, 413);
  }
  let rawBody: string;
  try {
    rawBody = await request.text();
  } catch {
    return json({ error: "invalid_payload", detail: "could not read request body" }, 400);
  }
  if (new TextEncoder().encode(rawBody).byteLength > MAX_BODY_BYTES) {
    return json({ error: "payload_too_large" }, 413);
  }

  let parsed: unknown;
  try {
    parsed = JSON.parse(rawBody);
  } catch {
    return json({ error: "invalid_payload", detail: "body must be valid JSON" }, 400);
  }

  const validation = validatePayload(parsed);
  if (!validation.ok) {
    return json({ error: "invalid_payload", detail: validation.detail }, 400);
  }
  const payload = validation.value;

  try {
    const slug = payload.slug ?? (await generateUniqueSlug(env.DEMOS_KV, payload.lead.name));
    const stored: StoredDemo = {
      slug,
      template: payload.template,
      watermarked: payload.watermarked,
      created_at: new Date().toISOString(),
      ...(payload.upiId ? { upi_id: payload.upiId } : {}),
      lead: payload.lead,
    };
    const putOptions = payload.watermarked
      ? { expirationTtl: PREVIEW_TTL_SECONDS, metadata: { template: payload.template } }
      : { metadata: { template: payload.template } };
    await env.DEMOS_KV.put(slug, JSON.stringify(stored), putOptions);

    const origin = new URL(request.url).origin;
    return json({ url: `${origin}/demo/${slug}`, slug });
  } catch {
    return json({ error: "kv_unavailable" }, 500);
  }
}

async function handleGetDemo(slug: string, env: Env): Promise<Response> {
  if (!env.DEMOS_KV) return html(renderNotFound(), 404);
  try {
    const raw = await env.DEMOS_KV.get(slug);
    if (raw === null) return html(renderNotFound(), 404);
    const demo = JSON.parse(raw) as StoredDemo;
    if (
      !isRecord(demo) ||
      !(TEMPLATE_IDS as readonly string[]).includes(demo.template) ||
      !isRecord(demo.lead) ||
      typeof demo.lead.name !== "string" ||
      demo.lead.name.trim().length === 0
    ) {
      return html(renderNotFound(), 404);
    }
    demo.slug = slug;
    demo.watermarked = demo.watermarked !== false;
    return html(renderDemo(demo), 200);
  } catch {
    return html(renderNotFound(), 500);
  }
}

export default {
  async fetch(request: Request, env: Env): Promise<Response> {
    const url = new URL(request.url);
    const path = url.pathname;

    if (path === "/health") {
      if (request.method !== "GET") return json({ error: "method_not_allowed" }, 405, { Allow: "GET" });
      return json({ service: "arx-demo-worker", status: "ok" });
    }

    if (path === "/api/demos") {
      return handleCreateDemo(request, env);
    }

    if (path === "/demo" || path.startsWith("/demo/")) {
      if (request.method !== "GET") {
        return json({ error: "method_not_allowed" }, 405, { Allow: "GET" });
      }
      const match = /^\/demo\/([a-z0-9][a-z0-9-]{0,47})\/?$/.exec(path);
      if (!match || !match[1]) return html(renderNotFound(), 404);
      return handleGetDemo(match[1], env);
    }

    return json({ error: "not_found" }, 404);
  },
} satisfies ExportedHandler<Env>;
