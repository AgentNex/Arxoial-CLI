CREATE TABLE leads (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    arena INTEGER NOT NULL CHECK (arena BETWEEN 1 AND 4),
    niche TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL CHECK (length(trim(name)) > 0),
    city TEXT NOT NULL DEFAULT '',
    phone TEXT NOT NULL DEFAULT '',
    instagram TEXT NOT NULL DEFAULT '',
    email TEXT NOT NULL DEFAULT '',
    website TEXT NOT NULL DEFAULT '',
    lat REAL,
    lng REAL,
    source TEXT NOT NULL DEFAULT '',
    precheck_json TEXT NOT NULL DEFAULT '{}',
    leak_score INTEGER NOT NULL DEFAULT 0 CHECK (leak_score BETWEEN 0 AND 100),
    pain_point TEXT NOT NULL DEFAULT '',
    recommended_template TEXT NOT NULL DEFAULT '',
    recommended_price_inr INTEGER NOT NULL DEFAULT 0
        CHECK (recommended_price_inr = 0 OR recommended_price_inr BETWEEN 5500 AND 9500),
    demo_url TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'HUNTED'
        CHECK (status IN ('HUNTED', 'PRECHECKED', 'AUDITED', 'DEMO_READY', 'PITCHED', 'UPI_LOCK', 'CLOSED', 'SKIPPED')),
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    UNIQUE (name, city, phone)
);

CREATE INDEX idx_leads_status ON leads (status);
CREATE INDEX idx_leads_arena_city ON leads (arena, city);
CREATE INDEX idx_leads_leak_score ON leads (leak_score DESC);

CREATE TABLE credit_ledger (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    provider TEXT NOT NULL CHECK (length(trim(provider)) > 0),
    endpoint TEXT NOT NULL CHECK (length(trim(endpoint)) > 0),
    credits_used INTEGER NOT NULL CHECK (credits_used >= 0),
    month_key TEXT NOT NULL CHECK (month_key GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]'),
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

CREATE INDEX idx_credit_ledger_provider_month ON credit_ledger (provider, month_key);
CREATE INDEX idx_credit_ledger_month_key ON credit_ledger (month_key);

CREATE TABLE model_cooldowns (
    model_id TEXT PRIMARY KEY CHECK (length(trim(model_id)) > 0),
    remaining_tokens INTEGER NOT NULL DEFAULT 0 CHECK (remaining_tokens >= 0),
    remaining_requests INTEGER NOT NULL DEFAULT 0 CHECK (remaining_requests >= 0),
    reset_at TEXT NOT NULL DEFAULT '',
    last_error TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

CREATE INDEX idx_model_cooldowns_reset_at ON model_cooldowns (reset_at);

CREATE TABLE pitches (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    lead_id INTEGER NOT NULL REFERENCES leads (id) ON DELETE CASCADE,
    channel TEXT NOT NULL CHECK (channel IN ('whatsapp', 'ig', 'email')),
    script_text TEXT NOT NULL,
    deep_link TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

CREATE INDEX idx_pitches_lead_id ON pitches (lead_id);
CREATE INDEX idx_pitches_created_at ON pitches (created_at);
