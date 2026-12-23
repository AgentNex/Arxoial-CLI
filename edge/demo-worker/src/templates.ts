export const TEMPLATE_IDS = ["estimator", "direct-order", "flagship"] as const;
export type TemplateId = (typeof TEMPLATE_IDS)[number];

export interface DemoLead {
  id?: number;
  arena?: number;
  niche?: string;
  name: string;
  city?: string;
  phone?: string;
  instagram?: string;
  website?: string;
  pain_point?: string;
  recommended_template?: string;
  recommended_price_inr?: number;
  whatsapp_hook?: string;
}

export interface StoredDemo {
  slug: string;
  template: TemplateId;
  watermarked: boolean;
  created_at: string;
  upi_id?: string;
  lead: DemoLead;
}

function escapeHtml(value: unknown): string {
  return String(value ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

function safeJson(value: unknown): string {
  const raw = JSON.stringify(value) ?? "{}";
  return raw
    .replace(/</g, "\\u003c")
    .replace(/>/g, "\\u003e")
    .replace(/&/g, "\\u0026")
    .replace(/\u2028/g, "\\u2028")
    .replace(/\u2029/g, "\\u2029");
}

function clean(value: string | undefined): string {
  return (value ?? "").trim();
}

export function normalizeWhatsAppNumber(phone: string | undefined): string {
  let digits = (phone ?? "").replace(/\D/g, "");
  if (digits.startsWith("0")) digits = digits.slice(1);
  if (digits.length === 10) return `91${digits}`;
  return digits;
}

function waHref(waNumber: string, message: string): string {
  const base = waNumber ? `https://wa.me/${waNumber}` : "https://wa.me/";
  return `${base}?text=${encodeURIComponent(message)}`;
}

function round500(value: number): number {
  return Math.max(500, Math.round(value / 500) * 500);
}

function basePrice(demo: StoredDemo): number {
  const raw = demo.lead.recommended_price_inr ?? 0;
  return raw >= 5500 && raw <= 9500 ? raw : 6500;
}

function formatINR(value: number): string {
  return `₹${Math.round(value).toLocaleString("en-IN")}`;
}

function brandMarkSvg(): string {
  return `<svg class="brand-mark-svg" viewBox="0 0 24 24" fill="none" xmlns="http://www.w3.org/2000/svg" aria-hidden="true"><rect x="3" y="3" width="18" height="18" rx="6" fill="#1D4ED8" fill-opacity="0.10"/><path d="M7.5 15.5L12 7.5L16.5 15.5" stroke="#1D4ED8" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/><circle cx="12" cy="14.6" r="1.35" fill="#0D9488"/></svg>`;
}

function header(demo: StoredDemo, waNumber: string, ctaLabel: string, extraNav = ""): string {
  const lead = demo.lead;
  const subtitle = [clean(lead.niche), clean(lead.city)].filter(Boolean).join(" · ") || "Local business";
  const defaultMessage = `Hi ${clean(lead.name)}, I'm reaching out from your live preview page.`;
  return `<header class="site-header glass">
  <a class="brand" href="#top" aria-label="${escapeHtml(clean(lead.name))} home">
    <span class="brand-mark">${brandMarkSvg()}</span>
    <span class="brand-copy"><strong>${escapeHtml(clean(lead.name))}</strong><span>${escapeHtml(subtitle)}</span></span>
  </a>
  <nav class="header-nav" aria-label="Primary">${extraNav}</nav>
  <a class="btn btn-ghost btn-small header-cta" data-wa-header href="${escapeHtml(waHref(waNumber, defaultMessage))}" target="_blank" rel="noopener">${escapeHtml(ctaLabel)}</a>
</header>`;
}

function footer(demo: StoredDemo): string {
  const lead = demo.lead;
  const bits = [clean(lead.name), clean(lead.city)].filter(Boolean).join(" · ");
  const social = [];
  if (clean(lead.instagram)) social.push(`<span>Instagram ${escapeHtml(clean(lead.instagram))}</span>`);
  if (clean(lead.website)) social.push(`<span>${escapeHtml(clean(lead.website))}</span>`);
  return `<footer class="site-footer">
    <span>${escapeHtml(bits)}</span>
    <span class="footer-social">${social.join("")}</span>
  </footer>`;
}

function shell(demo: StoredDemo, title: string, body: string, script: string): string {
  const lead = demo.lead;
  const waNumber = normalizeWhatsAppNumber(lead.phone);
  const price = basePrice(demo);
  const config = {
    brand: clean(lead.name),
    city: clean(lead.city),
    niche: clean(lead.niche),
    wa: waNumber,
    price,
    upiId: clean(demo.upi_id),
    instagram: clean(lead.instagram),
    website: clean(lead.website),
    hook: clean(lead.whatsapp_hook),
  };
  const watermark = demo.watermarked
    ? `<div class="watermark" role="note" aria-label="Live preview watermark"><span class="watermark-dot" aria-hidden="true"></span>LIVE PREVIEW · FINALIZE TO REMOVE</div>`
    : "";
  return `<!doctype html>
<html lang="en" data-template="${escapeHtml(demo.template)}">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="theme-color" content="#FAF8F5">
  <meta name="robots" content="noindex, nofollow">
  <title>${escapeHtml(title)}</title>
  <style>${COMMON_CSS}</style>
</head>
<body data-template="${escapeHtml(demo.template)}">
${body}
${watermark}
<script>
const DEMO = ${safeJson(config)};
${script}
</script>
</body>
</html>`;
}

export function renderDemo(demo: StoredDemo): string {
  switch (demo.template) {
    case "direct-order":
      return renderDirectOrder(demo);
    case "flagship":
      return renderFlagship(demo);
    case "estimator":
    default:
      return renderEstimator(demo);
  }
}

export function renderNotFound(): string {
  return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="robots" content="noindex, nofollow">
  <title>Preview not found · arxoial</title>
  <style>
    :root { color-scheme: light only; --white:#FFFFFF; --stone:#FAF8F5; --ink:#1C1917; --blue:#1D4ED8; --green:#0D9488; }
    * { box-sizing: border-box; }
    body { margin:0; min-height:100vh; display:grid; place-items:center; padding:24px; background:linear-gradient(145deg, #FFFFFF 0%, #FAF8F5 60%, #F2EEE7 100%); color:#1C1917; font-family: ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif; }
    main { max-width:520px; padding:40px; border-radius:28px; background:rgba(255,255,255,.82); border:1px solid rgba(28,25,23,.08); box-shadow:0 24px 70px rgba(28,25,23,.08); text-align:center; backdrop-filter: blur(18px); }
    .pill { display:inline-flex; padding:7px 12px; border-radius:999px; background:rgba(29,78,216,.09); color:#1D4ED8; font-size:11px; font-weight:700; letter-spacing:.12em; text-transform:uppercase; }
    h1 { margin:18px 0 10px; font-size:clamp(2rem, 6vw, 2.8rem); letter-spacing:-0.04em; }
    p { margin:0; color:rgba(28,25,23,.66); line-height:1.6; }
  </style>
</head>
<body>
  <main>
    <span class="pill">Preview offline</span>
    <h1>Preview not found</h1>
    <p>This preview link is invalid, or its 14-day live preview window has expired.</p>
  </main>
</body>
</html>`;
}

function renderEstimator(demo: StoredDemo): string {
  const lead = demo.lead;
  const waNumber = normalizeWhatsAppNumber(lead.phone);
  const base = basePrice(demo);
  const tiers = [
    { id: "essential", label: "Essential", meta: "Focused core service", price: round500(base * 0.6) },
    { id: "signature", label: "Signature", meta: "Most-booked experience", price: base },
    { id: "premium", label: "Premium", meta: "Expanded, unhurried session", price: round500(base * 1.35) },
  ];
  const defaultTier = tiers[1] ?? tiers[0];
  const defaultMessage = `Hi ${clean(lead.name)}, I'd like to book a ${defaultTier?.label ?? "Signature"} package (${formatINR(defaultTier?.price ?? base)}). Could you share availability?`;
  const tierButtons = tiers
    .map(
      (tier) => `<button type="button" class="option${tier.id === "signature" ? " is-selected" : ""}" data-tier="${tier.id}" data-price="${tier.price}" aria-pressed="${tier.id === "signature" ? "true" : "false"}">
          <span class="option-label">${escapeHtml(tier.label)}</span>
          <span class="option-meta">${escapeHtml(tier.meta)}</span>
          <span class="option-price">${formatINR(tier.price)}</span>
        </button>`,
    )
    .join("");

  const body = `<div class="page" id="top">
  ${header(demo, waNumber, "WhatsApp us")}
  <main>
    <section class="hero">
      <div class="hero-copy">
        <span class="pill">Instant estimate${clean(lead.city) ? ` · ${escapeHtml(clean(lead.city))}` : ""}</span>
        <h1>A clear estimate in <span class="accent">30 seconds.</span></h1>
        <p class="lede">Tell us what you have in mind. Pick your quote, placement and scope — we will prepare a tidy booking brief for WhatsApp.</p>
        <div class="hero-actions">
          <a class="btn btn-primary" href="#estimate">Build my estimate</a>
          <a class="btn btn-ghost" data-wa-hero href="${escapeHtml(waHref(waNumber, defaultMessage))}" target="_blank" rel="noopener">Ask a quick question</a>
        </div>
        <p class="micro">No payment now · Reply on WhatsApp · ${escapeHtml(clean(lead.niche) || "Local service")}</p>
      </div>
      <div class="hero-art glass" aria-hidden="true">
        <div class="art-orb orb-blue"></div>
        <div class="art-orb orb-green"></div>
        <div class="art-card">
          <span class="micro">Estimated from</span>
          <strong>${formatINR(tiers[0]?.price ?? base)}</strong>
          <div class="art-lines"><i></i><i></i><i></i></div>
        </div>
      </div>
    </section>

    <section class="estimator card" id="estimate" aria-labelledby="estimate-title">
      <div class="section-head">
        <span class="pill">3-step estimator</span>
        <h2 id="estimate-title">Build your booking brief</h2>
        <p>Tap through the three steps. Your estimate updates live.</p>
      </div>
      <div class="estimator-grid">
        <div class="steps">
          <div class="step" data-step="quote">
            <div class="step-title"><span class="step-index">1</span><div><h3>Quote</h3><p>Choose the package that fits.</p></div></div>
            <div class="options-grid" role="group" aria-label="Package">${tierButtons}</div>
          </div>
          <div class="step" data-step="placement">
            <div class="step-title"><span class="step-index">2</span><div><h3>Placement</h3><p>Where should the work live?</p></div></div>
            <div class="options-grid">
              <button type="button" class="option is-selected" data-placement="primary" data-label="Primary placement" aria-pressed="true"><span class="option-label">Primary</span><span class="option-meta">Main feature</span></button>
              <button type="button" class="option" data-placement="secondary" data-label="Secondary placement" aria-pressed="false"><span class="option-label">Secondary</span><span class="option-meta">Supporting detail</span></button>
              <button type="button" class="option" data-placement="custom" data-label="Custom / add-on" aria-pressed="false"><span class="option-label">Custom</span><span class="option-meta">Let's discuss</span></button>
            </div>
          </div>
          <div class="step" data-step="scope">
            <div class="step-title"><span class="step-index">3</span><div><h3>Scope</h3><p>Add-ons and a few details.</p></div></div>
            <div class="options-grid options-wrap">
              <button type="button" class="option option-chip" data-extra="Extended detail" data-pct="15" aria-pressed="false"><span class="option-label">Extended detail</span><span class="option-meta">+15%</span></button>
              <button type="button" class="option option-chip" data-extra="Express turnaround" data-pct="10" aria-pressed="false"><span class="option-label">Express turnaround</span><span class="option-meta">+10%</span></button>
              <button type="button" class="option option-chip" data-extra="Aftercare kit" data-pct="5" aria-pressed="false"><span class="option-label">Aftercare kit</span><span class="option-meta">+5%</span></button>
            </div>
            <div class="field-grid">
              <label class="field"><span>Your name</span><input id="est-name" type="text" autocomplete="name" placeholder="e.g. Ananya" maxlength="80"></label>
              <label class="field"><span>Preferred date</span><input id="est-date" type="date"></label>
            </div>
          </div>
        </div>

        <aside class="summary glass" aria-label="Live estimate">
          <span class="pill">Live estimate</span>
          <h3>Your booking brief</h3>
          <div class="estimate-total">
            <span>Estimated total</span>
            <strong id="estimate-total">${formatINR(base)}</strong>
          </div>
          <p id="estimate-summary" class="muted" aria-live="polite">Signature · Primary placement · Standard scope</p>
          <a id="wa-brief" class="btn btn-primary btn-block" href="${escapeHtml(waHref(waNumber, defaultMessage))}" target="_blank" rel="noopener">Send booking brief on WhatsApp</a>
          <p class="micro">Opens WhatsApp with your brief already filled in.</p>
        </aside>
      </div>
    </section>

    <section class="trust-row" aria-label="Why book direct">
      <div class="trust-card glass"><strong>Transparent</strong><span>See your estimate before you message.</span></div>
      <div class="trust-card glass"><strong>No spam</strong><span>One tap opens a private WhatsApp chat.</span></div>
      <div class="trust-card glass"><strong>Direct</strong><span>Talk to ${escapeHtml(clean(lead.name))} without a middleman.</span></div>
    </section>
  </main>
  ${footer(demo)}
</div>`;

  const script = `(() => {
  const money = (value) => "\\u20B9" + Math.round(value).toLocaleString("en-IN");
  const tierButtons = Array.from(document.querySelectorAll("[data-tier]"));
  const placementButtons = Array.from(document.querySelectorAll("[data-placement]"));
  const extraButtons = Array.from(document.querySelectorAll("[data-extra]"));
  const nameInput = document.getElementById("est-name");
  const dateInput = document.getElementById("est-date");
  const totalEl = document.getElementById("estimate-total");
  const summaryEl = document.getElementById("estimate-summary");
  const briefLinks = Array.from(document.querySelectorAll("#wa-brief, [data-wa-hero], [data-wa-header]"));
  const state = { tier: "signature", placement: "primary", placementLabel: "Primary placement", extras: new Set(), name: "", date: "" };

  function selectedTier() {
    return tierButtons.find((button) => button.dataset.tier === state.tier) || tierButtons[0];
  }

  function totalPrice() {
    const tier = selectedTier();
    const base = tier ? Number(tier.dataset.price || "0") : 0;
    let pct = 0;
    extraButtons.forEach((button) => {
      if (state.extras.has(button.dataset.extra)) pct += Number(button.dataset.pct || "0");
    });
    return Math.round((base * (1 + pct / 100)) / 500) * 500;
  }

  function message(total) {
    const tier = selectedTier();
    const label = tier ? tier.querySelector(".option-label")?.textContent || state.tier : state.tier;
    const extras = Array.from(state.extras);
    const lines = [
      "Hi " + DEMO.brand + ", I'd like a booking brief from your instant estimate:",
      "• Package: " + label + (tier ? " (" + money(Number(tier.dataset.price || "0")) + ")" : ""),
      "• Placement: " + state.placementLabel,
      "• Scope: " + (extras.length ? extras.join(", ") : "Standard"),
      "• Estimated total: " + money(total),
    ];
    if (state.name) lines.push("• Name: " + state.name);
    if (state.date) lines.push("• Preferred date: " + state.date);
    lines.push("", "Sent from your instant estimate page.");
    return lines.join("\\n");
  }

  function waLink(text) {
    return (DEMO.wa ? "https://wa.me/" + DEMO.wa : "https://wa.me/") + "?text=" + encodeURIComponent(text);
  }

  function refresh() {
    const total = totalPrice();
    if (totalEl) totalEl.textContent = money(total);
    if (summaryEl) {
      const extraNames = Array.from(state.extras);
      summaryEl.textContent = (selectedTier()?.querySelector(".option-label")?.textContent || "Signature") + " · " + state.placementLabel + " · " + (extraNames.length ? extraNames.join(", ") : "Standard scope");
    }
    const text = message(total);
    briefLinks.forEach((link) => link.setAttribute("href", waLink(text)));
  }

  tierButtons.forEach((button) => {
    button.addEventListener("click", () => {
      state.tier = button.dataset.tier || "signature";
      tierButtons.forEach((other) => {
        const active = other === button;
        other.classList.toggle("is-selected", active);
        other.setAttribute("aria-pressed", active ? "true" : "false");
      });
      refresh();
    });
  });

  placementButtons.forEach((button) => {
    button.addEventListener("click", () => {
      state.placement = button.dataset.placement || "primary";
      state.placementLabel = button.dataset.label || "Primary placement";
      placementButtons.forEach((other) => {
        const active = other === button;
        other.classList.toggle("is-selected", active);
        other.setAttribute("aria-pressed", active ? "true" : "false");
      });
      refresh();
    });
  });

  extraButtons.forEach((button) => {
    button.addEventListener("click", () => {
      const key = button.dataset.extra || "";
      if (!key) return;
      if (state.extras.has(key)) state.extras.delete(key);
      else state.extras.add(key);
      const active = state.extras.has(key);
      button.classList.toggle("is-selected", active);
      button.setAttribute("aria-pressed", active ? "true" : "false");
      refresh();
    });
  });

  if (nameInput) nameInput.addEventListener("input", () => { state.name = nameInput.value.trim(); refresh(); });
  if (dateInput) dateInput.addEventListener("input", () => { state.date = dateInput.value; refresh(); });
  refresh();
})();`;

  return shell(demo, `${clean(lead.name)} · Instant estimate`, body, script);
}

function renderDirectOrder(demo: StoredDemo): string {
  const lead = demo.lead;
  const waNumber = normalizeWhatsAppNumber(lead.phone);
  const base = basePrice(demo);
  const items = [
    { id: "signature", name: "Signature piece", desc: "Our most-loved creation, made to your brief.", price: base },
    { id: "studio", name: "Studio session", desc: "A focused appointment with the essentials included.", price: round500(base * 0.72) },
    { id: "premium", name: "Premium package", desc: "An extended experience with extra detail and care.", price: round500(base * 1.25) },
    { id: "gift", name: "Gift voucher", desc: "A thoughtful credit for someone special.", price: round500(base * 0.45) },
  ];
  const defaultMessage = `Hi ${clean(lead.name)}, I'd like to order from your catalog. Could you share availability?`;
  const catalog = items
    .map(
      (item, index) => `<article class="item-card card">
        <div class="item-art art-${index + 1}" aria-hidden="true"></div>
        <div class="item-copy">
          <span class="pill">${index === 0 ? "Bestseller" : index === 3 ? "Gift" : "Direct"}</span>
          <h3>${escapeHtml(item.name)}</h3>
          <p class="muted">${escapeHtml(item.desc)}</p>
          <div class="item-foot">
            <strong>${formatINR(item.price)}</strong>
            <button type="button" class="btn btn-primary btn-small" data-add data-id="${item.id}" data-name="${escapeHtml(item.name)}" data-price="${item.price}">Add to cart</button>
          </div>
        </div>
      </article>`,
    )
    .join("");

  const qrSvg = `<svg viewBox="0 0 100 100" xmlns="http://www.w3.org/2000/svg" role="img" aria-label="UPI QR placeholder">
      <rect width="100" height="100" rx="12" fill="#FFFFFF"/>
      <g fill="#1C1917">
        <rect x="12" y="12" width="24" height="24" rx="4"/><rect x="18" y="18" width="12" height="12" rx="2" fill="#FFFFFF"/><rect x="21" y="21" width="6" height="6" rx="1"/>
        <rect x="64" y="12" width="24" height="24" rx="4"/><rect x="70" y="18" width="12" height="12" rx="2" fill="#FFFFFF"/><rect x="73" y="21" width="6" height="6" rx="1"/>
        <rect x="12" y="64" width="24" height="24" rx="4"/><rect x="18" y="70" width="12" height="12" rx="2" fill="#FFFFFF"/><rect x="21" y="73" width="6" height="6" rx="1"/>
        <rect x="44" y="14" width="8" height="8" rx="2"/><rect x="44" y="30" width="8" height="8" rx="2"/><rect x="32" y="44" width="8" height="8" rx="2"/>
        <rect x="46" y="46" width="10" height="10" rx="2" fill="#1D4ED8"/><rect x="60" y="44" width="8" height="8" rx="2"/><rect x="74" y="46" width="10" height="10" rx="2"/>
        <rect x="44" y="62" width="8" height="8" rx="2"/><rect x="58" y="60" width="8" height="8" rx="2"/><rect x="72" y="66" width="8" height="8" rx="2"/>
        <rect x="46" y="76" width="10" height="10" rx="2" fill="#0D9488"/><rect x="64" y="78" width="8" height="8" rx="2"/><rect x="78" y="78" width="6" height="6" rx="2"/>
      </g>
    </svg>`;

  const body = `<div class="page" id="top">
  ${header(demo, waNumber, "Order on WhatsApp")}
  <main>
    <section class="hero compact-hero">
      <div class="hero-copy">
        <span class="pill">0% Commission · direct orders</span>
        <h1>Order direct. <span class="accent">Skip the middleman.</span></h1>
        <p class="lede">A tight, curated catalog from ${escapeHtml(clean(lead.name))}. Build your cart, then send the whole order in one tap on WhatsApp.</p>
        <div class="hero-actions">
          <a class="btn btn-primary" href="#catalog">Browse catalog</a>
          <a class="btn btn-ghost" data-wa-hero href="${escapeHtml(waHref(waNumber, defaultMessage))}" target="_blank" rel="noopener">Ask on WhatsApp</a>
        </div>
        <p class="micro">Tap. Add. Send. Pay by UPI on confirmation.</p>
      </div>
      <div class="hero-art glass" aria-hidden="true">
        <div class="art-orb orb-green"></div>
        <div class="art-orb orb-blue"></div>
        <div class="art-card"><span class="micro">Direct order</span><strong>0% commission</strong><div class="art-lines"><i></i><i></i><i></i></div></div>
      </div>
    </section>

    <div class="order-layout">
      <section class="catalog" id="catalog" aria-labelledby="catalog-title">
        <div class="section-head">
          <span class="pill">Mini catalog</span>
          <h2 id="catalog-title">Pick your favorites</h2>
          <p>Every item is prepared by ${escapeHtml(clean(lead.name))}. No marketplace fees, no phone tag.</p>
        </div>
        <div class="catalog-grid">${catalog}</div>
      </section>

      <aside class="cart-panel glass" id="cart" aria-label="Your cart">
        <div class="cart-head">
          <div>
            <span class="pill">Your cart</span>
            <h3>Order summary</h3>
          </div>
          <span class="cart-count" id="cart-count">0</span>
        </div>
        <p id="cart-empty" class="muted cart-empty">Your cart is empty. Add something to start an order.</p>
        <ul id="cart-list" class="cart-list" aria-live="polite"></ul>
        <div class="cart-total"><span>Total</span><strong id="cart-total">₹0</strong></div>
        <div class="field-grid">
          <label class="field"><span>Order type</span>
            <select id="order-type">
              <option value="Pickup">Pickup</option>
              <option value="Local delivery">Local delivery</option>
              <option value="Dine-in">Dine-in</option>
            </select>
          </label>
          <label class="field"><span>Notes (optional)</span><input id="order-notes" type="text" maxlength="160" placeholder="Any preferences?"></label>
        </div>
        <a id="wa-order" class="btn btn-green btn-block" href="${escapeHtml(waHref(waNumber, defaultMessage))}" target="_blank" rel="noopener">Order on WhatsApp</a>
        <p class="micro">Sends your cart and total as a ready-to-send WhatsApp order.</p>
        <div class="upi-card">
          <div class="upi-head"><span class="pill">UPI</span><span class="micro">Pay on confirmation</span></div>
          <div class="qr-placeholder">${qrSvg}</div>
          <p class="upi-id" id="upi-id-label">${escapeHtml(clean(demo.upi_id) || "UPI ID added at handover")}</p>
          <p class="micro">UPI QR placeholder — final payment QR is added to your live page.</p>
        </div>
      </aside>
    </div>
  </main>
  ${footer(demo)}
</div>`;

  const script = `(() => {
  const money = (value) => "\\u20B9" + Math.round(value).toLocaleString("en-IN");
  const cart = new Map();
  const cartList = document.getElementById("cart-list");
  const cartEmpty = document.getElementById("cart-empty");
  const cartTotal = document.getElementById("cart-total");
  const cartCount = document.getElementById("cart-count");
  const orderType = document.getElementById("order-type");
  const orderNotes = document.getElementById("order-notes");
  const orderLinks = Array.from(document.querySelectorAll("#wa-order, [data-wa-header], [data-wa-hero]"));
  const addButtons = Array.from(document.querySelectorAll("[data-add]"));

  function waLink(text) {
    return (DEMO.wa ? "https://wa.me/" + DEMO.wa : "https://wa.me/") + "?text=" + encodeURIComponent(text);
  }

  function cartLines() {
    const lines = [];
    let total = 0;
    cart.forEach((item, id) => {
      const line = item.price * item.qty;
      total += line;
      lines.push("• " + item.qty + " × " + item.name + " — " + money(line));
    });
    return { lines, total };
  }

  function orderMessage() {
    const { lines, total } = cartLines();
    const parts = ["Hi " + DEMO.brand + ", I'd like to place an order:"];
    if (lines.length) parts.push(...lines);
    else parts.push("• I'd like to browse your catalog.");
    parts.push("", "Total: " + money(total));
    const mode = orderType ? orderType.value : "Pickup";
    const notes = orderNotes ? orderNotes.value.trim() : "";
    parts.push("Order type: " + mode);
    if (notes) parts.push("Notes: " + notes);
    if (DEMO.upiId) parts.push("UPI: " + DEMO.upiId);
    parts.push("", "Sent from your direct-order page.");
    return parts.join("\\n");
  }

  function refresh() {
    const { total } = cartLines();
    if (cartList) {
      cartList.replaceChildren();
      cart.forEach((item, id) => {
        const row = document.createElement("li");
        row.className = "cart-row";
        const info = document.createElement("div");
        info.className = "cart-info";
        const name = document.createElement("strong");
        name.textContent = item.name;
        const price = document.createElement("span");
        price.className = "micro";
        price.textContent = money(item.price) + " each";
        info.append(name, price);

        const controls = document.createElement("div");
        controls.className = "qty";
        const minus = document.createElement("button");
        minus.type = "button";
        minus.textContent = "−";
        minus.setAttribute("aria-label", "Remove one " + item.name);
        minus.addEventListener("click", () => {
          const current = cart.get(id);
          if (!current) return;
          if (current.qty <= 1) cart.delete(id);
          else current.qty -= 1;
          refresh();
        });
        const qty = document.createElement("span");
        qty.textContent = String(item.qty);
        const plus = document.createElement("button");
        plus.type = "button";
        plus.textContent = "+";
        plus.setAttribute("aria-label", "Add one " + item.name);
        plus.addEventListener("click", () => {
          const current = cart.get(id);
          if (!current) return;
          current.qty += 1;
          refresh();
        });
        controls.append(minus, qty, plus);

        const lineTotal = document.createElement("strong");
        lineTotal.textContent = money(item.price * item.qty);
        row.append(info, controls, lineTotal);
        cartList.append(row);
      });
    }
    if (cartEmpty) cartEmpty.hidden = cart.size > 0;
    if (cartTotal) cartTotal.textContent = money(total);
    if (cartCount) {
      let count = 0;
      cart.forEach((item) => { count += item.qty; });
      cartCount.textContent = String(count);
    }
    const href = waLink(orderMessage());
    orderLinks.forEach((link) => link.setAttribute("href", href));
  }

  addButtons.forEach((button) => {
    button.addEventListener("click", () => {
      const id = button.dataset.id || "";
      if (!id) return;
      const existing = cart.get(id);
      if (existing) existing.qty += 1;
      else cart.set(id, { name: button.dataset.name || "Item", price: Number(button.dataset.price || "0"), qty: 1 });
      refresh();
    });
  });
  if (orderType) orderType.addEventListener("change", refresh);
  if (orderNotes) orderNotes.addEventListener("input", refresh);
  refresh();
})();`;

  return shell(demo, `${clean(lead.name)} · Direct order`, body, script);
}

function renderFlagship(demo: StoredDemo): string {
  const lead = demo.lead;
  const waNumber = normalizeWhatsAppNumber(lead.phone);
  const base = basePrice(demo);
  const location = clean(lead.city) || "your city";
  const niche = clean(lead.niche) || "studio";
  const defaultMessage = `Hi ${clean(lead.name)}, I came across your portfolio preview and would like to enquire about a ${niche} project. Could you share your availability and next steps?`;
  const nav = `<a href="#work">Work</a><a href="#trust">Trust</a><a href="#inquire">Inquire</a>`;

  const works = [
    { cat: "signature", tag: "Signature", title: "The signature series", copy: "A considered, detail-led piece shaped around the client's story." },
    { cat: "signature", tag: "Signature", title: "Quiet confidence", copy: "Restrained colour, precise lines and a finish built to last." },
    { cat: "process", tag: "Process", title: "From sketch to final", copy: "A transparent process with a clear plan before anything begins." },
    { cat: "process", tag: "Process", title: "Detail study", copy: "Close-up craft notes from recent client work." },
    { cat: "space", tag: "Space", title: "Inside the studio", copy: "A calm, clean workspace prepared for every appointment." },
    { cat: "space", tag: "Space", title: "The preparation ritual", copy: "Hygiene and setup checks that happen before every session." },
  ];
  const cards = works
    .map(
      (work, index) => `<article class="work-card card" data-category="${work.cat}">
        <div class="work-art art-${index + 1}" aria-hidden="true"><span>${String(index + 1).padStart(2, "0")}</span></div>
        <div class="work-copy">
          <span class="pill">${escapeHtml(work.tag)}</span>
          <h3>${escapeHtml(work.title)}</h3>
          <p class="muted">${escapeHtml(work.copy)}</p>
        </div>
      </article>`,
    )
    .join("");

  const body = `<div class="page" id="top">
  ${header(demo, waNumber, "Enquire", nav)}
  <main>
    <section class="editorial-hero">
      <div class="editorial-copy">
        <span class="pill">Portfolio · ${escapeHtml(location)}</span>
        <h1>${escapeHtml(clean(lead.name))}</h1>
        <p class="lede">Considered work, transparent pricing, and direct bookings in ${escapeHtml(location)}. A small, focused ${escapeHtml(niche)} practice — with the details upfront.</p>
        <div class="hero-actions">
          <a class="btn btn-primary" href="#inquire">Start a direct inquiry</a>
          <a class="btn btn-ghost" href="#work">View the work</a>
        </div>
        <div class="editorial-meta">
          <div><span class="micro">Projects from</span><strong>${formatINR(base)}</strong></div>
          <div><span class="micro">Based in</span><strong>${escapeHtml(location)}</strong></div>
          <div><span class="micro">Booking</span><strong>By appointment</strong></div>
        </div>
      </div>
      <div class="editorial-art glass" aria-hidden="true">
        <div class="art-orb orb-blue"></div>
        <div class="art-orb orb-green"></div>
        <div class="art-card"><span class="micro">Selected work</span><strong>${escapeHtml(niche)}</strong><div class="art-lines"><i></i><i></i><i></i></div></div>
      </div>
    </section>

    <section class="work-section" id="work" aria-labelledby="work-title">
      <div class="section-head split-head">
        <div>
          <span class="pill">Portfolio</span>
          <h2 id="work-title">Selected portfolio</h2>
          <p>A quick look at recent work, process and the studio.</p>
        </div>
        <div class="filters" role="group" aria-label="Filter portfolio">
          <button type="button" class="filter-chip is-selected" data-filter="all" aria-pressed="true">All</button>
          <button type="button" class="filter-chip" data-filter="signature" aria-pressed="false">Signature</button>
          <button type="button" class="filter-chip" data-filter="process" aria-pressed="false">Process</button>
          <button type="button" class="filter-chip" data-filter="space" aria-pressed="false">Space</button>
        </div>
      </div>
      <div class="work-grid" id="work-grid">${cards}</div>
    </section>

    <section class="vault-section" id="trust" aria-labelledby="trust-title">
      <div class="section-head">
        <span class="pill">Trust & hygiene</span>
        <h2 id="trust-title">Trust &amp; Hygiene Vault</h2>
        <p>Everything you might want to check before you book, open by default.</p>
      </div>
      <div class="vault glass">
        <details open>
          <summary>Transparent pricing</summary>
          <p>Projects start at ${formatINR(base)}. Your final quote is confirmed in writing before booking, with no surprise add-ons on the day.</p>
        </details>
        <details>
          <summary>Hygiene &amp; safety</summary>
          <p>Every appointment follows a documented clean-workspace checklist. Tools are sanitised, surfaces are refreshed, and single-use items are used where it matters.</p>
        </details>
        <details>
          <summary>Process &amp; aftercare</summary>
          <p>We start with a short brief, agree the scope and design, then walk you through simple aftercare so your result settles beautifully.</p>
        </details>
        <details>
          <summary>Booking &amp; cancellation</summary>
          <p>Book directly on WhatsApp. A small confirmation secures your slot; rescheduling is easy with at least 48 hours' notice.</p>
        </details>
        <details>
          <summary>Privacy &amp; previews</summary>
          <p>Your details are only used to respond to your inquiry. This preview page is private and not indexed by search engines.</p>
        </details>
      </div>
    </section>

    <section class="inquiry-section" id="inquire" aria-labelledby="inquire-title">
      <div class="inquiry-copy">
        <span class="pill">One-tap inquiry</span>
        <h2 id="inquire-title">Start a direct inquiry</h2>
        <p>Share a few details and we will open WhatsApp with your brief ready to send.</p>
      </div>
      <div class="inquiry-panel glass">
        <div class="field-grid">
          <label class="field"><span>Your name</span><input id="flag-name" type="text" autocomplete="name" placeholder="e.g. Ananya" maxlength="80"></label>
          <label class="field"><span>Preferred date</span><input id="flag-date" type="date"></label>
        </div>
        <label class="field"><span>I'm interested in</span>
          <select id="flag-interest">
            <option value="Signature commission">Signature commission</option>
            <option value="Full premium package">Full premium package</option>
            <option value="Collaboration">Collaboration</option>
            <option value="Something else">Something else</option>
          </select>
        </label>
        <a id="wa-inquiry" class="btn btn-green btn-block" href="${escapeHtml(waHref(waNumber, defaultMessage))}" target="_blank" rel="noopener">Send inquiry on WhatsApp</a>
        <p class="micro">No calls needed — everything can be handled over text.</p>
      </div>
    </section>
  </main>
  ${footer(demo)}
</div>`;

  const script = `(() => {
  const filterButtons = Array.from(document.querySelectorAll(".filter-chip"));
  const cards = Array.from(document.querySelectorAll(".work-card"));
  const nameInput = document.getElementById("flag-name");
  const dateInput = document.getElementById("flag-date");
  const interestInput = document.getElementById("flag-interest");
  const inquiryLinks = Array.from(document.querySelectorAll("#wa-inquiry, [data-wa-header]"));

  function waLink(text) {
    return (DEMO.wa ? "https://wa.me/" + DEMO.wa : "https://wa.me/") + "?text=" + encodeURIComponent(text);
  }

  filterButtons.forEach((button) => {
    button.addEventListener("click", () => {
      const filter = button.dataset.filter || "all";
      filterButtons.forEach((other) => {
        const active = other === button;
        other.classList.toggle("is-selected", active);
        other.setAttribute("aria-pressed", active ? "true" : "false");
      });
      cards.forEach((card) => {
        const show = filter === "all" || card.dataset.category === filter;
        card.classList.toggle("is-hidden", !show);
      });
    });
  });

  function refresh() {
    const lines = [
      "Hi " + DEMO.brand + ", I'd like to enquire about a project:",
      "• Interest: " + (interestInput ? interestInput.value : "General inquiry"),
    ];
    const name = nameInput ? nameInput.value.trim() : "";
    const date = dateInput ? dateInput.value : "";
    if (name) lines.push("• Name: " + name);
    if (date) lines.push("• Preferred date: " + date);
    lines.push("", "Sent from your portfolio preview.");
    const href = waLink(lines.join("\\n"));
    inquiryLinks.forEach((link) => link.setAttribute("href", href));
  }

  if (nameInput) nameInput.addEventListener("input", refresh);
  if (dateInput) dateInput.addEventListener("input", refresh);
  if (interestInput) interestInput.addEventListener("change", refresh);
  refresh();
})();`;

  return shell(demo, `${clean(lead.name)} · Portfolio`, body, script);
}

const COMMON_CSS = `
:root {
  color-scheme: light only;
  --white: #FFFFFF;
  --stone: #FAF8F5;
  --ink: #1C1917;
  --blue: #1D4ED8;
  --green: #0D9488;
  --muted: rgba(28, 25, 23, 0.66);
  --line: rgba(28, 25, 23, 0.09);
  --glass: rgba(255, 255, 255, 0.74);
  --shadow: 0 18px 50px rgba(28, 25, 23, 0.07);
  --radius: 24px;
  --font: ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue", Arial, sans-serif;
}
* { box-sizing: border-box; }
html { scroll-behavior: smooth; }
body {
  margin: 0;
  min-height: 100vh;
  padding-bottom: 64px;
  color: var(--ink);
  font-family: var(--font);
  background:
    radial-gradient(circle at 8% 0%, rgba(29, 78, 216, 0.07), transparent 36%),
    radial-gradient(circle at 96% 18%, rgba(13, 148, 136, 0.08), transparent 32%),
    linear-gradient(145deg, #FFFFFF 0%, #FAF8F5 58%, #F4F0E9 100%);
  -webkit-font-smoothing: antialiased;
  line-height: 1.55;
}
h1, h2, h3, p { margin-top: 0; }
h1 { margin-bottom: 18px; font-size: clamp(2.5rem, 7.2vw, 5rem); line-height: 0.98; letter-spacing: -0.055em; font-weight: 760; }
h2 { margin-bottom: 12px; font-size: clamp(1.7rem, 4vw, 2.6rem); line-height: 1.08; letter-spacing: -0.04em; font-weight: 720; }
h3 { margin-bottom: 8px; font-size: 1.08rem; letter-spacing: -0.02em; }
p { color: var(--muted); }
a { color: inherit; }
button, input, select { font: inherit; color: inherit; }
.page { width: min(1180px, 100% - 32px); margin: 0 auto; }
.glass {
  background: var(--glass);
  border: 1px solid var(--line);
  box-shadow: var(--shadow);
  -webkit-backdrop-filter: blur(18px) saturate(1.2);
  backdrop-filter: blur(18px) saturate(1.2);
}
.card {
  background: var(--white);
  border: 1px solid var(--line);
  border-radius: var(--radius);
  box-shadow: var(--shadow);
}
.pill {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  width: fit-content;
  padding: 7px 12px;
  border-radius: 999px;
  background: rgba(29, 78, 216, 0.08);
  color: var(--blue);
  font-size: 0.68rem;
  font-weight: 760;
  letter-spacing: 0.11em;
  text-transform: uppercase;
}
.muted { color: var(--muted); }
.micro { margin: 0; color: var(--muted); font-size: 0.78rem; line-height: 1.5; }
.accent { color: var(--blue); }
.btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  min-height: 46px;
  padding: 0 20px;
  border: 1px solid transparent;
  border-radius: 999px;
  font-size: 0.9rem;
  font-weight: 680;
  text-decoration: none;
  cursor: pointer;
  transition: transform 180ms ease, box-shadow 180ms ease, background 180ms ease;
}
.btn:hover { transform: translateY(-1px); }
.btn:focus-visible, .option:focus-visible, .filter-chip:focus-visible, input:focus-visible, select:focus-visible {
  outline: 3px solid rgba(29, 78, 216, 0.32);
  outline-offset: 2px;
}
.btn-primary { background: var(--blue); color: #FFFFFF; box-shadow: 0 10px 24px rgba(29, 78, 216, 0.22); }
.btn-green { background: var(--green); color: #FFFFFF; box-shadow: 0 10px 24px rgba(13, 148, 136, 0.22); }
.btn-ghost { background: rgba(255, 255, 255, 0.72); border-color: var(--line); color: var(--ink); }
.btn-small { min-height: 36px; padding: 0 14px; font-size: 0.8rem; }
.btn-block { width: 100%; }
.site-header {
  position: sticky;
  top: 12px;
  z-index: 40;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  margin: 16px 0 28px;
  padding: 10px 12px 10px 14px;
  border-radius: 999px;
}
.brand { display: inline-flex; align-items: center; gap: 10px; min-width: 0; text-decoration: none; }
.brand-mark { display: grid; place-items: center; width: 34px; height: 34px; flex: 0 0 auto; border-radius: 12px; background: #FFFFFF; border: 1px solid var(--line); }
.brand-mark-svg { width: 24px; height: 24px; display: block; }
.brand-copy { display: flex; flex-direction: column; min-width: 0; line-height: 1.2; }
.brand-copy strong { font-size: 0.9rem; letter-spacing: -0.01em; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 48vw; }
.brand-copy span { font-size: 0.7rem; color: var(--muted); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; max-width: 48vw; }
.header-nav { display: flex; gap: 18px; font-size: 0.82rem; font-weight: 600; }
.header-nav a { color: var(--muted); text-decoration: none; }
.header-nav a:hover { color: var(--ink); }
.hero, .editorial-hero {
  display: grid;
  grid-template-columns: minmax(0, 1.15fr) minmax(280px, 0.85fr);
  gap: 40px;
  align-items: center;
  padding: 46px 0 54px;
}
.compact-hero { padding-bottom: 34px; }
.hero-copy, .editorial-copy { max-width: 720px; }
.lede { max-width: 620px; margin-bottom: 26px; font-size: clamp(1rem, 1.6vw, 1.18rem); line-height: 1.65; }
.hero-actions { display: flex; flex-wrap: wrap; gap: 10px; margin-bottom: 16px; }
.hero-art, .editorial-art {
  position: relative;
  min-height: 340px;
  border-radius: 34px;
  overflow: hidden;
  display: grid;
  place-items: center;
  background: linear-gradient(145deg, rgba(255,255,255,.92), rgba(250,248,245,.78));
}
.art-orb { position: absolute; border-radius: 50%; filter: blur(2px); opacity: 0.85; }
.orb-blue { width: 190px; height: 190px; top: -40px; right: -26px; background: radial-gradient(circle at 35% 35%, rgba(29,78,216,.34), rgba(29,78,216,.04) 70%); }
.orb-green { width: 220px; height: 220px; bottom: -70px; left: -42px; background: radial-gradient(circle at 60% 40%, rgba(13,148,136,.36), rgba(13,148,136,.04) 72%); }
.art-card {
  position: relative;
  z-index: 2;
  width: min(78%, 300px);
  padding: 24px;
  border-radius: 26px;
  background: rgba(255,255,255,.86);
  border: 1px solid var(--line);
  box-shadow: var(--shadow);
  -webkit-backdrop-filter: blur(16px);
  backdrop-filter: blur(16px);
}
.art-card strong { display: block; margin: 8px 0 16px; font-size: 1.75rem; letter-spacing: -0.04em; }
.art-lines { display: grid; gap: 8px; }
.art-lines i { display: block; height: 9px; border-radius: 999px; background: rgba(28,25,23,.08); }
.art-lines i:nth-child(2) { width: 78%; background: rgba(29,78,216,.14); }
.art-lines i:nth-child(3) { width: 52%; background: rgba(13,148,136,.16); }
.section-head { max-width: 700px; margin-bottom: 24px; }
.split-head { display: flex; justify-content: space-between; align-items: flex-end; gap: 24px; max-width: none; }
.section-head h2 { margin-top: 12px; }
.section-head p { margin-bottom: 0; }
.estimator { padding: clamp(22px, 4vw, 42px); margin-bottom: 28px; }
.estimator-grid { display: grid; grid-template-columns: minmax(0, 1.35fr) minmax(280px, 0.65fr); gap: 28px; align-items: start; }
.steps { display: grid; gap: 24px; }
.step { padding-bottom: 24px; border-bottom: 1px solid var(--line); }
.step:last-child { padding-bottom: 0; border-bottom: 0; }
.step-title { display: flex; gap: 12px; align-items: flex-start; margin-bottom: 14px; }
.step-title h3 { margin: 0; }
.step-title p { margin: 2px 0 0; font-size: 0.86rem; }
.step-index { display: grid; place-items: center; width: 28px; height: 28px; flex: 0 0 auto; border-radius: 50%; background: rgba(29,78,216,.10); color: var(--blue); font-size: 0.78rem; font-weight: 760; }
.options-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 10px; }
.options-wrap { grid-template-columns: repeat(3, minmax(0, 1fr)); }
.option {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 4px;
  padding: 14px;
  border-radius: 18px;
  border: 1px solid var(--line);
  background: rgba(250,248,245,.8);
  text-align: left;
  cursor: pointer;
  transition: border-color 160ms ease, background 160ms ease, box-shadow 160ms ease;
}
.option:hover { border-color: rgba(29,78,216,.28); background: #FFFFFF; }
.option.is-selected { border-color: var(--blue); background: #FFFFFF; box-shadow: 0 0 0 3px rgba(29,78,216,.09); }
.option-chip.is-selected { border-color: var(--green); box-shadow: 0 0 0 3px rgba(13,148,136,.10); }
.option-label { font-size: 0.88rem; font-weight: 700; }
.option-meta { color: var(--muted); font-size: 0.72rem; line-height: 1.35; }
.option-price { margin-top: 6px; color: var(--blue); font-size: 0.85rem; font-weight: 760; }
.field-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; margin-top: 14px; }
.field { display: grid; gap: 6px; font-size: 0.78rem; font-weight: 650; color: var(--ink); }
.field input, .field select {
  width: 100%;
  min-height: 44px;
  padding: 0 13px;
  border: 1px solid var(--line);
  border-radius: 14px;
  background: rgba(255,255,255,.88);
}
.field input::placeholder { color: rgba(28,25,23,.38); }
.summary { position: sticky; top: 88px; display: grid; gap: 12px; padding: 24px; border-radius: var(--radius); }
.summary h3 { margin: 0; font-size: 1.25rem; }
.estimate-total { display: flex; justify-content: space-between; align-items: baseline; gap: 12px; padding: 16px 0; border-top: 1px solid var(--line); border-bottom: 1px solid var(--line); }
.estimate-total span { color: var(--muted); font-size: 0.8rem; }
.estimate-total strong { font-size: 1.8rem; letter-spacing: -0.04em; }
.summary .muted { margin: 0; font-size: 0.82rem; }
.trust-row { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 12px; margin-bottom: 42px; }
.trust-card { display: grid; gap: 4px; padding: 18px; border-radius: 20px; }
.trust-card strong { font-size: 0.88rem; }
.trust-card span { color: var(--muted); font-size: 0.78rem; }
.order-layout { display: grid; grid-template-columns: minmax(0, 1.45fr) minmax(300px, 0.55fr); gap: 22px; align-items: start; margin-bottom: 42px; }
.catalog-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 14px; }
.item-card { overflow: hidden; }
.item-art, .work-art {
  position: relative;
  min-height: 132px;
  background: linear-gradient(135deg, #FFFFFF, #FAF8F5);
  border-bottom: 1px solid var(--line);
}
.art-1 { background: radial-gradient(circle at 24% 22%, rgba(29,78,216,.22), transparent 46%), linear-gradient(135deg, #FFFFFF, #EEF2FF); }
.art-2 { background: radial-gradient(circle at 78% 26%, rgba(13,148,136,.22), transparent 48%), linear-gradient(135deg, #FFFFFF, #ECFDF8); }
.art-3 { background: radial-gradient(circle at 30% 78%, rgba(13,148,136,.18), transparent 46%), radial-gradient(circle at 76% 20%, rgba(29,78,216,.20), transparent 44%), #FFFFFF; }
.art-4 { background: radial-gradient(circle at 70% 70%, rgba(29,78,216,.16), transparent 46%), linear-gradient(135deg, #FAF8F5, #FFFFFF); }
.art-5 { background: linear-gradient(160deg, #FFFFFF 0%, #EEF2FF 52%, #FAF8F5 100%); }
.art-6 { background: linear-gradient(160deg, #FFFFFF 0%, #ECFDF8 52%, #FAF8F5 100%); }
.item-copy, .work-copy { padding: 16px; }
.item-copy h3, .work-copy h3 { margin: 10px 0 4px; }
.item-copy p, .work-copy p { margin-bottom: 14px; font-size: 0.82rem; }
.item-foot { display: flex; align-items: center; justify-content: space-between; gap: 10px; }
.item-foot strong { font-size: 1.05rem; letter-spacing: -0.02em; }
.cart-panel { position: sticky; top: 88px; padding: 22px; border-radius: var(--radius); display: grid; gap: 12px; }
.cart-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; }
.cart-head h3 { margin: 10px 0 0; }
.cart-count { display: grid; place-items: center; min-width: 32px; height: 32px; padding: 0 9px; border-radius: 999px; background: rgba(13,148,136,.12); color: var(--green); font-size: 0.8rem; font-weight: 760; }
.cart-empty { margin: 0; font-size: 0.82rem; }
.cart-list { list-style: none; margin: 0; padding: 0; display: grid; gap: 10px; }
.cart-row { display: grid; grid-template-columns: minmax(0, 1fr) auto auto; gap: 10px; align-items: center; padding: 10px 0; border-bottom: 1px solid var(--line); }
.cart-info { display: grid; gap: 2px; min-width: 0; }
.cart-info strong { font-size: 0.82rem; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.qty { display: inline-flex; align-items: center; gap: 6px; }
.qty button { width: 28px; height: 28px; border: 1px solid var(--line); border-radius: 50%; background: #FFFFFF; cursor: pointer; line-height: 1; font-weight: 700; }
.qty span { min-width: 18px; text-align: center; font-size: 0.82rem; font-weight: 700; }
.cart-total { display: flex; justify-content: space-between; align-items: baseline; padding-top: 6px; font-size: 0.86rem; }
.cart-total strong { font-size: 1.35rem; letter-spacing: -0.03em; }
.upi-card { display: grid; gap: 10px; padding: 16px; border-radius: 18px; background: rgba(250,248,245,.85); border: 1px solid var(--line); }
.upi-head { display: flex; align-items: center; justify-content: space-between; gap: 10px; }
.qr-placeholder { width: 132px; height: 132px; margin: 0 auto; padding: 8px; border-radius: 16px; background: #FFFFFF; border: 1px solid var(--line); }
.qr-placeholder svg { display: block; width: 100%; height: 100%; }
.upi-id { margin: 0; text-align: center; font-size: 0.84rem; font-weight: 700; word-break: break-word; }
.upi-card .micro { text-align: center; }
.editorial-hero { padding-top: 40px; }
.editorial-meta { display: flex; flex-wrap: wrap; gap: 24px; margin-top: 28px; }
.editorial-meta div { display: grid; gap: 3px; }
.editorial-meta strong { font-size: 0.95rem; }
.work-section, .vault-section, .inquiry-section { margin-bottom: 54px; }
.filters { display: flex; flex-wrap: wrap; gap: 8px; }
.filter-chip { min-height: 36px; padding: 0 14px; border-radius: 999px; border: 1px solid var(--line); background: rgba(255,255,255,.78); font-size: 0.78rem; font-weight: 650; cursor: pointer; }
.filter-chip.is-selected { background: var(--ink); color: #FFFFFF; border-color: var(--ink); }
.work-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 14px; }
.work-card { overflow: hidden; transition: transform 180ms ease, opacity 180ms ease; }
.work-card:hover { transform: translateY(-2px); }
.work-card.is-hidden { display: none; }
.work-art { display: flex; align-items: flex-end; justify-content: flex-end; min-height: 168px; padding: 14px; }
.work-art span { font-size: 0.72rem; font-weight: 760; letter-spacing: 0.1em; color: rgba(28,25,23,.42); }
.vault { padding: 8px 22px; border-radius: var(--radius); }
.vault details { border-bottom: 1px solid var(--line); padding: 16px 0; }
.vault details:last-child { border-bottom: 0; }
.vault summary { cursor: pointer; font-size: 0.95rem; font-weight: 700; list-style: none; display: flex; justify-content: space-between; align-items: center; gap: 12px; }
.vault summary::-webkit-details-marker { display: none; }
.vault summary::after { content: "+"; color: var(--blue); font-size: 1.2rem; font-weight: 500; }
.vault details[open] summary::after { content: "−"; }
.vault details p { margin: 12px 0 0; max-width: 760px; font-size: 0.88rem; }
.inquiry-section { display: grid; grid-template-columns: minmax(0, 1fr) minmax(300px, 0.85fr); gap: 28px; align-items: start; padding: clamp(22px, 4vw, 38px); border-radius: var(--radius); background: linear-gradient(135deg, rgba(255,255,255,.78), rgba(250,248,245,.62)); border: 1px solid var(--line); }
.inquiry-panel { display: grid; gap: 12px; padding: 22px; border-radius: 22px; }
.inquiry-panel .field-grid { margin-top: 0; }
.site-footer { display: flex; flex-wrap: wrap; justify-content: space-between; gap: 10px; padding: 24px 0 30px; border-top: 1px solid var(--line); color: var(--muted); font-size: 0.76rem; }
.footer-social { display: flex; flex-wrap: wrap; gap: 14px; }
.watermark {
  position: fixed;
  right: 14px;
  bottom: 14px;
  z-index: 100;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 10px 14px;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.88);
  border: 1px solid rgba(28, 25, 23, 0.12);
  box-shadow: 0 12px 30px rgba(28, 25, 23, 0.10);
  -webkit-backdrop-filter: blur(16px);
  backdrop-filter: blur(16px);
  color: var(--ink);
  font-size: 0.62rem;
  font-weight: 760;
  letter-spacing: 0.12em;
  text-transform: uppercase;
  pointer-events: none;
}
.watermark-dot { width: 7px; height: 7px; border-radius: 50%; background: var(--green); box-shadow: 0 0 0 3px rgba(13,148,136,.14); }
@media (max-width: 920px) {
  .hero, .editorial-hero, .estimator-grid, .order-layout, .inquiry-section { grid-template-columns: 1fr; }
  .hero-art, .editorial-art { min-height: 250px; }
  .summary, .cart-panel { position: static; }
  .work-grid, .trust-row { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .header-nav { display: none; }
}
@media (max-width: 640px) {
  .page { width: min(1180px, 100% - 20px); }
  .site-header { top: 8px; margin: 10px 0 18px; }
  .brand-copy strong, .brand-copy span { max-width: 36vw; }
  .header-cta { padding: 0 12px; }
  .hero, .editorial-hero { gap: 24px; padding: 26px 0 36px; }
  .hero-art, .editorial-art { min-height: 220px; }
  .options-grid, .options-wrap, .catalog-grid, .work-grid, .trust-row, .field-grid { grid-template-columns: 1fr; }
  .split-head { align-items: flex-start; flex-direction: column; }
  .cart-row { grid-template-columns: minmax(0, 1fr) auto; }
  .cart-row > strong { grid-column: 1 / -1; justify-self: end; }
  .watermark { right: 10px; bottom: 10px; padding: 8px 11px; font-size: 0.55rem; letter-spacing: 0.09em; }
  .editorial-meta { gap: 16px; }
}
@media (prefers-reduced-motion: reduce) {
  html { scroll-behavior: auto; }
  *, *::before, *::after { transition-duration: 0.01ms !important; animation-duration: 0.01ms !important; }
}
`;
