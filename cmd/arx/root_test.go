package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arxoial/arxoial/internal/config"
	"github.com/arxoial/arxoial/internal/store"
)

const fakeWranglerPath = "/usr/local/bin/wrangler"

var fixedNow = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

type testCLI struct {
	app     *App
	homeDir string
	cwd     string
	env     map[string]string
}

func newTestCLI(t *testing.T) *testCLI {
	t.Helper()
	tc := &testCLI{
		homeDir: t.TempDir(),
		cwd:     t.TempDir(),
		env:     make(map[string]string),
	}
	tc.app = &App{
		HomeDir: func() (string, error) { return tc.homeDir, nil },
		Getwd:   func() (string, error) { return tc.cwd, nil },
		LookupEnv: func(key string) (string, bool) {
			value, ok := tc.env[key]
			return value, ok
		},
		LookupPath: func(file string) (string, error) {
			if file == "wrangler" {
				return fakeWranglerPath, nil
			}
			return "", exec.ErrNotFound
		},
		Now: func() time.Time { return fixedNow },
	}
	return tc
}

func (tc *testCLI) writeDotEnv(t *testing.T, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(tc.cwd, ".env"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (tc *testCLI) run(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	root := NewRootCmd(tc.app)
	var outBuf, errBuf bytes.Buffer
	root.SetOut(&outBuf)
	root.SetErr(&errBuf)
	root.SetArgs(args)
	err = root.ExecuteContext(context.Background())
	return outBuf.String(), errBuf.String(), err
}

const allRequiredDotEnv = `GROQ_API_KEY=gsk_test
CONTEXT_DEV_API_KEY=ctx_test
MAPTILER_API_KEY=map_test
ARX_DEMO_WORKER_URL=https://demo.example.workers.dev/
ARX_DEMO_API_SECRET=demo_secret
ARX_UPI_ID=arx@upi
`

func TestInitJSON(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	tc.writeDotEnv(t, allRequiredDotEnv)

	stdout, stderr, err := tc.run(t, "init", "--json")
	if err != nil {
		t.Fatalf("init --json error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}

	var result initResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("init --json produced invalid JSON: %v\n%s", err, stdout)
	}

	wantConfigDir := filepath.Join(tc.homeDir, config.AppDirName)
	wantConfigFile := filepath.Join(wantConfigDir, config.ConfigFileName)
	wantDB := filepath.Join(wantConfigDir, config.DefaultDBFileName)
	if result.ConfigDir != wantConfigDir {
		t.Errorf("ConfigDir = %q, want %q", result.ConfigDir, wantConfigDir)
	}
	if result.ConfigFile != wantConfigFile {
		t.Errorf("ConfigFile = %q, want %q", result.ConfigFile, wantConfigFile)
	}
	if !result.ConfigCreated {
		t.Error("ConfigCreated = false, want true")
	}
	if result.DatabasePath != wantDB {
		t.Errorf("DatabasePath = %q, want %q", result.DatabasePath, wantDB)
	}
	if !result.DatabaseInitialized {
		t.Error("DatabaseInitialized = false, want true")
	}
	if !result.Wrangler.Found || result.Wrangler.Path != fakeWranglerPath {
		t.Errorf("Wrangler = %+v, want found at %s", result.Wrangler, fakeWranglerPath)
	}
	if !result.Ready {
		t.Errorf("Ready = false, warnings = %v; want true", result.Warnings)
	}
	if len(result.Warnings) != 0 {
		t.Errorf("Warnings = %v, want empty", result.Warnings)
	}
	if !strings.Contains(stdout, `"warnings": []`) {
		t.Errorf("JSON warnings should encode as [], got:\n%s", stdout)
	}
	if len(result.Environment) != len(config.EnvSpecs()) {
		t.Fatalf("Environment len = %d, want %d", len(result.Environment), len(config.EnvSpecs()))
	}
	for i, spec := range config.EnvSpecs() {
		check := result.Environment[i]
		if check.Name != spec.Name || check.Required != spec.Required {
			t.Errorf("Environment[%d] = %+v, want name %s required %t", i, check, spec.Name, spec.Required)
		}
		wantSet := spec.Name != config.EnvBrevoAPIKey && spec.Name != config.EnvEmailFrom && spec.Name != config.EnvEmailFromName
		if check.Set != wantSet {
			t.Errorf("Environment[%d] %s Set = %t, want %t", i, spec.Name, check.Set, wantSet)
		}
		if check.Configured != wantSet {
			t.Errorf("Environment[%d] %s Configured = %t, want %t", i, spec.Name, check.Configured, wantSet)
		}
	}

	configData, err := os.ReadFile(wantConfigFile)
	if err != nil {
		t.Fatalf("reading created config: %v", err)
	}
	if string(configData) != config.SampleConfigYAML {
		t.Error("created config content does not match sample config")
	}
	if _, err := os.Stat(wantDB); err != nil {
		t.Errorf("database file not created: %v", err)
	}

	stdout, stderr, err = tc.run(t, "init", "--json")
	if err != nil {
		t.Fatalf("second init --json error = %v", err)
	}
	if stderr != "" {
		t.Errorf("second stderr = %q, want empty", stderr)
	}
	var second initResult
	if err := json.Unmarshal([]byte(stdout), &second); err != nil {
		t.Fatalf("second init --json produced invalid JSON: %v", err)
	}
	if second.ConfigCreated {
		t.Error("second ConfigCreated = true, want false")
	}
	if !second.Ready {
		t.Errorf("second Ready = false, warnings = %v", second.Warnings)
	}
	configDataAfter, err := os.ReadFile(wantConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(configDataAfter) != string(configData) {
		t.Error("second init changed an existing config file")
	}
}

func TestInitJSONWithMissingSettings(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)

	stdout, stderr, err := tc.run(t, "init", "--json")
	if err != nil {
		t.Fatalf("init --json error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}

	var result initResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("init --json produced invalid JSON: %v\n%s", err, stdout)
	}
	if result.Ready {
		t.Error("Ready = true, want false with missing required settings")
	}
	if !result.DatabaseInitialized {
		t.Error("DatabaseInitialized = false, want true even when settings are missing")
	}
	if len(result.Warnings) != 5 {
		t.Errorf("Warnings len = %d (%v), want 5 required-setting warnings", len(result.Warnings), result.Warnings)
	}
	for _, check := range result.Environment {
		if check.Configured {
			t.Errorf("%s Configured = true, want false", check.Name)
		}
		if check.Set {
			t.Errorf("%s Set = true, want false", check.Name)
		}
	}
}

func TestInitReportsMissingWrangler(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	tc.writeDotEnv(t, allRequiredDotEnv)
	tc.app.LookupPath = func(string) (string, error) { return "", exec.ErrNotFound }

	stdout, stderr, err := tc.run(t, "init", "--json")
	if err != nil {
		t.Fatalf("init --json error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}

	var result initResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("init --json produced invalid JSON: %v", err)
	}
	if result.Ready {
		t.Error("Ready = true, want false when wrangler is missing")
	}
	if result.Wrangler.Found || result.Wrangler.Path != "" {
		t.Errorf("Wrangler = %+v, want not found with empty path", result.Wrangler)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "wrangler") {
		t.Errorf("Warnings = %v, want one wrangler warning", result.Warnings)
	}
}

func TestInitHumanOutput(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)

	stdout, stderr, err := tc.run(t, "init")
	if err != nil {
		t.Fatalf("init error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	for _, want := range []string{
		"arxoial initialized",
		"config     : " + filepath.Join(tc.homeDir, config.AppDirName, config.ConfigFileName) + " (created)",
		"database   : " + filepath.Join(tc.homeDir, config.AppDirName, config.DefaultDBFileName) + " (ready)",
		"[missing] GROQ_API_KEY",
		"Wrangler: found (" + fakeWranglerPath + ")",
		"Ready: false",
		"missing required setting GROQ_API_KEY",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
}

func TestInitReadsConfiguredValuesFromYAML(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	configDir := filepath.Join(tc.homeDir, config.AppDirName)
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, config.ConfigFileName)
	yamlConfig := `db_path: ~/custom/arx.db
context_dev:
  api_key: yaml-context
  monthly_credit_cap: 700
groq:
  api_key: yaml-groq
maptiler:
  api_key: yaml-map
demo:
  worker_url: https://yaml.example.workers.dev
  api_secret: yaml-secret
upi_id: yaml@upi
`
	if err := os.WriteFile(configPath, []byte(yamlConfig), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, err := tc.run(t, "init", "--json")
	if err != nil {
		t.Fatalf("init --json error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	var result initResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("init --json produced invalid JSON: %v", err)
	}
	if result.ConfigCreated {
		t.Error("ConfigCreated = true, want false for existing config")
	}
	if result.DatabasePath != filepath.Join(tc.homeDir, "custom", "arx.db") {
		t.Errorf("DatabasePath = %q, want ~/custom/arx.db expanded", result.DatabasePath)
	}
	if !result.Ready {
		t.Errorf("Ready = false, warnings = %v; want true from YAML values", result.Warnings)
	}
	for _, check := range result.Environment {
		wantConfigured := check.Name != config.EnvBrevoAPIKey && check.Name != config.EnvEmailFrom && check.Name != config.EnvEmailFromName
		if check.Configured != wantConfigured {
			t.Errorf("%s Configured = %t, want %t from YAML", check.Name, check.Configured, wantConfigured)
		}
		if check.Set {
			t.Errorf("%s Set = true, want false (no env or .env)", check.Name)
		}
	}
}

func TestStatusJSON(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	tc.writeDotEnv(t, allRequiredDotEnv)

	if _, _, err := tc.run(t, "init", "--json"); err != nil {
		t.Fatalf("init error = %v", err)
	}

	dbPath := filepath.Join(tc.homeDir, config.AppDirName, config.DefaultDBFileName)
	st, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}

	leads := []store.Lead{
		{Arena: 1, Name: "Tattoo Studio", City: "Assagao", Phone: "1", Status: store.StatusHunted},
		{Arena: 2, Name: "Cloud Kitchen", City: "Pune", Phone: "2", Status: store.StatusAudited},
		{Arena: 3, Name: "SaaS Founders", City: "Bangalore", Phone: "3", Status: store.StatusPitched},
	}
	for _, lead := range leads {
		if _, err := st.UpsertLead(context.Background(), lead); err != nil {
			t.Fatalf("UpsertLead() error = %v", err)
		}
	}
	for _, entry := range []struct {
		provider string
		endpoint string
		credits  int
		month    string
	}{
		{provider: store.ProviderContextDev, endpoint: "search", credits: 12, month: "2026-12"},
		{provider: store.ProviderContextDev, endpoint: "scrape", credits: 3, month: "2026-12"},
		{provider: store.ProviderContextDev, endpoint: "search", credits: 100, month: "2026-11"},
		{provider: "other", endpoint: "search", credits: 50, month: "2026-12"},
	} {
		if err := st.AddCreditUsage(context.Background(), entry.provider, entry.endpoint, entry.credits, entry.month); err != nil {
			t.Fatalf("AddCreditUsage() error = %v", err)
		}
	}
	for _, cooldown := range []store.ModelCooldown{
		{
			ModelID:           "openai/gpt-oss-120b",
			RemainingTokens:   100,
			RemainingRequests: 5,
			ResetAt:           "2026-12-23T11:00:00Z",
			LastError:         "429",
		},
		{
			ModelID:           "qwen/qwen3.8-27b",
			RemainingTokens:   7000,
			RemainingRequests: 900,
			ResetAt:           "2026-12-23T09:00:00Z",
		},
	} {
		if err := st.UpsertModelCooldown(context.Background(), cooldown); err != nil {
			t.Fatalf("UpsertModelCooldown() error = %v", err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, err := tc.run(t, "status", "--json")
	if err != nil {
		t.Fatalf("status --json error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}

	var result statusResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("status --json produced invalid JSON: %v\n%s", err, stdout)
	}
	if result.DatabasePath != dbPath {
		t.Errorf("DatabasePath = %q, want %q", result.DatabasePath, dbPath)
	}
	if result.Pipeline.Total != 3 {
		t.Errorf("Pipeline.Total = %d, want 3", result.Pipeline.Total)
	}
	wantCounts := pipelineCounts{Hunted: 1, Audited: 1, Pitched: 1}
	if result.Pipeline.Counts != wantCounts {
		t.Errorf("Pipeline.Counts = %+v, want %+v", result.Pipeline.Counts, wantCounts)
	}
	wantContext := contextDevStatus{
		MonthKey:         "2026-12",
		CreditCap:        950,
		CreditsUsed:      15,
		CreditsRemaining: 935,
	}
	if result.ContextDev != wantContext {
		t.Errorf("ContextDev = %+v, want %+v", result.ContextDev, wantContext)
	}
	if len(result.GroqCooldowns) != 2 {
		t.Fatalf("len(GroqCooldowns) = %d, want 2", len(result.GroqCooldowns))
	}
	first, second := result.GroqCooldowns[0], result.GroqCooldowns[1]
	if first.ModelID != "openai/gpt-oss-120b" || !first.CoolingDown {
		t.Errorf("first cooldown = %+v, want openai cooling_down=true", first)
	}
	if first.RemainingTokens != 100 || first.RemainingRequests != 5 || first.ResetAt != "2026-12-23T11:00:00Z" || first.LastError != "429" {
		t.Errorf("first cooldown fields = %+v", first)
	}
	if _, err := time.Parse(time.RFC3339Nano, first.UpdatedAt); err != nil {
		t.Errorf("first UpdatedAt = %q, want RFC3339 timestamp: %v", first.UpdatedAt, err)
	}
	if second.ModelID != "qwen/qwen3.8-27b" || second.CoolingDown {
		t.Errorf("second cooldown = %+v, want qwen cooling_down=false", second)
	}

	// The global flag must work before the subcommand too, and output must be
	// byte-for-byte deterministic with the same injected clock.
	stdoutBefore, stderrBefore, err := tc.run(t, "--json", "status")
	if err != nil {
		t.Fatalf("--json status error = %v", err)
	}
	if stderrBefore != "" {
		t.Errorf("--json status stderr = %q, want empty", stderrBefore)
	}
	if stdoutBefore != stdout {
		t.Errorf("status JSON differs by flag position:\nfirst:\n%s\nsecond:\n%s", stdout, stdoutBefore)
	}
}

func TestStatusHumanOutput(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	tc.writeDotEnv(t, allRequiredDotEnv)
	if _, _, err := tc.run(t, "init", "--json"); err != nil {
		t.Fatalf("init error = %v", err)
	}

	dbPath := filepath.Join(tc.homeDir, config.AppDirName, config.DefaultDBFileName)
	st, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertLead(context.Background(), store.Lead{Arena: 1, Name: "Lead", City: "Goa", Phone: "1"}); err != nil {
		t.Fatal(err)
	}
	if err := st.AddCreditUsage(context.Background(), store.ProviderContextDev, "search", 12, "2026-12"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, err := tc.run(t, "status")
	if err != nil {
		t.Fatalf("status error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	for _, want := range []string{
		"arxoial status",
		"Database: " + dbPath,
		"Pipeline: 1 lead(s)",
		"HUNTED     1",
		"Context.dev (2026-12): 12/950 credits used, 938 remaining",
		"Groq cooldowns: none",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
}

func TestStatusRequiresInit(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)

	stdout, stderr, err := tc.run(t, "status", "--json")
	if err == nil {
		t.Fatal("status before init error = nil, want error")
	}
	if !strings.Contains(err.Error(), "run `arx init`") {
		t.Errorf("error = %q, want init hint", err)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty on error", stdout)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty because root silences Cobra errors", stderr)
	}
}

func TestStatusCreditsRemainingNeverNegative(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)
	tc.writeDotEnv(t, allRequiredDotEnv)
	if _, _, err := tc.run(t, "init", "--json"); err != nil {
		t.Fatalf("init error = %v", err)
	}
	dbPath := filepath.Join(tc.homeDir, config.AppDirName, config.DefaultDBFileName)
	st, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddCreditUsage(context.Background(), store.ProviderContextDev, "search", 1200, "2026-12"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	stdout, _, err := tc.run(t, "status", "--json")
	if err != nil {
		t.Fatalf("status --json error = %v", err)
	}
	var result statusResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.ContextDev.CreditsUsed != 1200 || result.ContextDev.CreditsRemaining != 0 {
		t.Errorf("ContextDev = %+v, want used 1200 and remaining clamped to 0", result.ContextDev)
	}
}

func TestRootHelpListsCommands(t *testing.T) {
	t.Parallel()
	tc := newTestCLI(t)

	stdout, stderr, err := tc.run(t, "--help")
	if err != nil {
		t.Fatalf("--help error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	for _, want := range []string{"init", "status", "--json"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("help output missing %q:\n%s", want, stdout)
		}
	}
}
