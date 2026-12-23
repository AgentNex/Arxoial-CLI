package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func noEnv(string) (string, bool) { return "", false }

func TestLoadDefaults(t *testing.T) {
	t.Parallel()
	home := t.TempDir()

	cfg, err := Load(LoadOptions{
		HomeDir:   home,
		EnvPath:   "-",
		LookupEnv: noEnv,
	})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	wantDB := filepath.Join(home, AppDirName, DefaultDBFileName)
	if cfg.DBPath != wantDB {
		t.Errorf("DBPath = %q, want %q", cfg.DBPath, wantDB)
	}
	wantConfig := filepath.Join(home, AppDirName, ConfigFileName)
	if cfg.ConfigPath != wantConfig {
		t.Errorf("ConfigPath = %q, want %q", cfg.ConfigPath, wantConfig)
	}
	if cfg.ConfigDir != filepath.Dir(wantConfig) {
		t.Errorf("ConfigDir = %q, want %q", cfg.ConfigDir, filepath.Dir(wantConfig))
	}
	if cfg.ContextDev.MonthlyCreditCap != DefaultContextDevCreditCap {
		t.Errorf("MonthlyCreditCap = %d, want %d", cfg.ContextDev.MonthlyCreditCap, DefaultContextDevCreditCap)
	}
	if cfg.EnvPath != "" {
		t.Errorf("EnvPath = %q, want empty when disabled", cfg.EnvPath)
	}
	if _, ok := cfg.LookupEnv(EnvGroqAPIKey); ok {
		t.Error("LookupEnv(GROQ_API_KEY) = true, want false")
	}
	if cfg.Configured(EnvGroqAPIKey) {
		t.Error("Configured(GROQ_API_KEY) = true, want false")
	}
}

func TestLoadPrecedence(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	configPath := filepath.Join(home, AppDirName, ConfigFileName)
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		t.Fatal(err)
	}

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
brevo:
  api_key: yaml-brevo
  sender_email: sender@example.com
  sender_name: YAML Sender
`
	if err := os.WriteFile(configPath, []byte(yamlConfig), 0o600); err != nil {
		t.Fatal(err)
	}

	envPath := filepath.Join(t.TempDir(), ".env")
	dotEnv := `GROQ_API_KEY=dotenv-groq
CONTEXT_DEV_API_KEY=dotenv-context
ARX_DEMO_WORKER_URL=https://demo.example.workers.dev/
ARX_UPI_ID=dotenv@upi
ARX_CONTEXT_DEV_MONTHLY_CREDIT_CAP=800
`
	if err := os.WriteFile(envPath, []byte(dotEnv), 0o600); err != nil {
		t.Fatal(err)
	}

	processEnv := map[string]string{
		EnvGroqAPIKey:                 "process-groq",
		EnvContextDevMonthlyCreditCap: "900",
	}

	cfg, err := Load(LoadOptions{
		HomeDir:    home,
		ConfigPath: configPath,
		EnvPath:    envPath,
		LookupEnv: func(key string) (string, bool) {
			value, ok := processEnv[key]
			return value, ok
		},
	})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	wantDB := filepath.Join(home, "custom", "arx.db")
	if cfg.DBPath != wantDB {
		t.Errorf("DBPath = %q, want %q", cfg.DBPath, wantDB)
	}
	if cfg.Groq.APIKey != "process-groq" {
		t.Errorf("Groq.APIKey = %q, want process override", cfg.Groq.APIKey)
	}
	if cfg.ContextDev.APIKey != "dotenv-context" {
		t.Errorf("ContextDev.APIKey = %q, want dotenv override", cfg.ContextDev.APIKey)
	}
	if cfg.ContextDev.MonthlyCreditCap != 900 {
		t.Errorf("MonthlyCreditCap = %d, want 900", cfg.ContextDev.MonthlyCreditCap)
	}
	if cfg.MapTiler.APIKey != "yaml-map" {
		t.Errorf("MapTiler.APIKey = %q, want yaml-map", cfg.MapTiler.APIKey)
	}
	if cfg.Demo.WorkerURL != "https://demo.example.workers.dev" {
		t.Errorf("Demo.WorkerURL = %q, want trimmed dotenv value", cfg.Demo.WorkerURL)
	}
	if cfg.Demo.APISecret != "yaml-secret" {
		t.Errorf("Demo.APISecret = %q, want yaml-secret", cfg.Demo.APISecret)
	}
	if cfg.UPIID != "dotenv@upi" {
		t.Errorf("UPIID = %q, want dotenv@upi", cfg.UPIID)
	}
	if cfg.Brevo.APIKey != "yaml-brevo" {
		t.Errorf("Brevo.APIKey = %q, want yaml-brevo", cfg.Brevo.APIKey)
	}
	if cfg.Brevo.SenderEmail != "sender@example.com" || cfg.Brevo.SenderName != "YAML Sender" {
		t.Errorf("Brevo sender = %q/%q, want sender@example.com/YAML Sender", cfg.Brevo.SenderEmail, cfg.Brevo.SenderName)
	}

	if value, ok := cfg.LookupEnv(EnvGroqAPIKey); !ok || value != "process-groq" {
		t.Errorf("LookupEnv(GROQ_API_KEY) = %q, %t; want process-groq, true", value, ok)
	}
	if value, ok := cfg.LookupEnv(EnvContextDevAPIKey); !ok || value != "dotenv-context" {
		t.Errorf("LookupEnv(CONTEXT_DEV_API_KEY) = %q, %t; want dotenv-context, true", value, ok)
	}
	if _, ok := cfg.LookupEnv(EnvMapTilerAPIKey); ok {
		t.Error("LookupEnv(MAPTILER_API_KEY) = true, want false (config.yaml only)")
	}
	for _, key := range []string{
		EnvGroqAPIKey, EnvContextDevAPIKey, EnvMapTilerAPIKey, EnvDemoWorkerURL,
		EnvDemoAPISecret, EnvUPIID, EnvBrevoAPIKey, EnvEmailFrom, EnvEmailFromName,
	} {
		if !cfg.Configured(key) {
			t.Errorf("Configured(%s) = false, want true", key)
		}
	}
}

func TestLoadErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		configYAML string
		dotEnv     string
		processEnv map[string]string
		wantErr    string
	}{
		{
			name:       "unknown yaml field",
			configYAML: "not_a_real_setting: true\n",
			wantErr:    "parsing config file",
		},
		{
			name:       "negative cap in yaml",
			configYAML: "context_dev:\n  monthly_credit_cap: -1\n",
			wantErr:    "context_dev.monthly_credit_cap must be non-negative",
		},
		{
			name:    "invalid cap in dotenv",
			dotEnv:  "ARX_CONTEXT_DEV_MONTHLY_CREDIT_CAP=many\n",
			wantErr: EnvContextDevMonthlyCreditCap,
		},
		{
			name:       "invalid cap in process env",
			processEnv: map[string]string{EnvContextDevMonthlyCreditCap: "10.5"},
			wantErr:    EnvContextDevMonthlyCreditCap,
		},
		{
			name:    "malformed dotenv",
			dotEnv:  "GROQ_API_KEY=\"unterminated\n",
			wantErr: "reading .env file",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			configPath := filepath.Join(home, AppDirName, ConfigFileName)
			if tt.configYAML != "" {
				if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(configPath, []byte(tt.configYAML), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			envPath := "-"
			if tt.dotEnv != "" {
				envPath = filepath.Join(t.TempDir(), ".env")
				if err := os.WriteFile(envPath, []byte(tt.dotEnv), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			_, err := Load(LoadOptions{
				HomeDir:    home,
				ConfigPath: configPath,
				EnvPath:    envPath,
				LookupEnv: func(key string) (string, bool) {
					value, ok := tt.processEnv[key]
					return value, ok
				},
			})
			if err == nil {
				t.Fatalf("Load() error = nil, want error containing %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Load() error = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestLoadMissingDotEnvIsIgnored(t *testing.T) {
	t.Parallel()
	home := t.TempDir()

	_, err := Load(LoadOptions{
		HomeDir:   home,
		EnvPath:   filepath.Join(t.TempDir(), "does-not-exist.env"),
		LookupEnv: noEnv,
	})
	if err != nil {
		t.Fatalf("Load() error = %v, want nil for missing .env", err)
	}
}

func TestEnsureSampleConfig(t *testing.T) {
	t.Parallel()
	configPath := filepath.Join(t.TempDir(), AppDirName, ConfigFileName)

	created, err := EnsureSampleConfig(configPath)
	if err != nil {
		t.Fatalf("EnsureSampleConfig() error = %v", err)
	}
	if !created {
		t.Fatal("first EnsureSampleConfig() created = false, want true")
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != SampleConfigYAML {
		t.Errorf("sample config content mismatch")
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(configPath)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("config file mode = %o, want 600", perm)
		}
	}

	const sentinel = "db_path: /tmp/custom.db\n"
	if err := os.WriteFile(configPath, []byte(sentinel), 0o600); err != nil {
		t.Fatal(err)
	}
	created, err = EnsureSampleConfig(configPath)
	if err != nil {
		t.Fatalf("second EnsureSampleConfig() error = %v", err)
	}
	if created {
		t.Fatal("second EnsureSampleConfig() created = true, want false")
	}
	data, err = os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != sentinel {
		t.Errorf("EnsureSampleConfig() overwrote existing config: %q", data)
	}
}

func TestEnsureSampleConfigRejectsDirectory(t *testing.T) {
	t.Parallel()
	configPath := filepath.Join(t.TempDir(), "config-as-dir")
	if err := os.Mkdir(configPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureSampleConfig(configPath); err == nil {
		t.Fatal("EnsureSampleConfig() error = nil, want error for directory path")
	}
}

func TestExpandHome(t *testing.T) {
	t.Parallel()
	home := filepath.Join(t.TempDir(), "home")
	tests := []struct {
		name string
		path string
		want string
	}{
		{name: "tilde only", path: "~", want: home},
		{name: "tilde prefix", path: "~/.arxoial/arx.db", want: filepath.Join(home, ".arxoial", "arx.db")},
		{name: "absolute", path: "/tmp/arx.db", want: "/tmp/arx.db"},
		{name: "relative", path: "./data/../arx.db", want: "arx.db"},
		{name: "other user tilde untouched", path: "~other/arx.db", want: "~other/arx.db"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := expandHome(tt.path, home); got != tt.want {
				t.Errorf("expandHome(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}
