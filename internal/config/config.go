// Package config loads arxoial configuration from ~/.arxoial/config.yaml,
// an optional local .env file, and process environment variables.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
	"gopkg.in/yaml.v3"
)

const (
	AppDirName                 = ".arxoial"
	ConfigFileName             = "config.yaml"
	DefaultDBFileName          = "arxoial.db"
	DefaultContextDevCreditCap = 950
)

// Environment variable names recognized by arxoial.
const (
	EnvGroqAPIKey                 = "GROQ_API_KEY"
	EnvContextDevAPIKey           = "CONTEXT_DEV_API_KEY"
	EnvMapTilerAPIKey             = "MAPTILER_API_KEY"
	EnvDemoWorkerURL              = "ARX_DEMO_WORKER_URL"
	EnvDemoAPISecret              = "ARX_DEMO_API_SECRET"
	EnvUPIID                      = "ARX_UPI_ID"
	EnvBrevoAPIKey                = "BREVO_API_KEY"
	EnvEmailFrom                  = "ARX_EMAIL_FROM"
	EnvEmailFromName              = "ARX_EMAIL_FROM_NAME"
	EnvContextDevMonthlyCreditCap = "ARX_CONTEXT_DEV_MONTHLY_CREDIT_CAP"
)

// EnvSpec describes a user-facing environment setting checked by `arx init`.
type EnvSpec struct {
	Name        string
	Required    bool
	Description string
}

var envSpecs = []EnvSpec{
	{Name: EnvGroqAPIKey, Required: true, Description: "Groq Cloud API key"},
	{Name: EnvContextDevAPIKey, Required: true, Description: "Context.dev API key"},
	{Name: EnvMapTilerAPIKey, Required: true, Description: "MapTiler API key"},
	{Name: EnvDemoWorkerURL, Required: true, Description: "Deployed Cloudflare demo Worker base URL"},
	{Name: EnvDemoAPISecret, Required: true, Description: "Shared Bearer token for the demo Worker"},
	{Name: EnvUPIID, Required: false, Description: "Domestic Indian UPI ID"},
	{Name: EnvBrevoAPIKey, Required: false, Description: "Brevo API key for the optional email channel"},
	{Name: EnvEmailFrom, Required: false, Description: "Verified Brevo sender email address"},
	{Name: EnvEmailFromName, Required: false, Description: "Brevo sender display name"},
}

var managedEnvKeys = []string{
	EnvGroqAPIKey,
	EnvContextDevAPIKey,
	EnvMapTilerAPIKey,
	EnvDemoWorkerURL,
	EnvDemoAPISecret,
	EnvUPIID,
	EnvBrevoAPIKey,
	EnvEmailFrom,
	EnvEmailFromName,
	EnvContextDevMonthlyCreditCap,
}

// ContextDevConfig holds Context.dev settings.
type ContextDevConfig struct {
	APIKey           string `yaml:"api_key"`
	MonthlyCreditCap int    `yaml:"monthly_credit_cap"`
}

// GroqConfig holds Groq Cloud settings.
type GroqConfig struct {
	APIKey string `yaml:"api_key"`
}

// MapTilerConfig holds MapTiler settings.
type MapTilerConfig struct {
	APIKey string `yaml:"api_key"`
}

// DemoConfig holds Cloudflare demo Worker settings.
type DemoConfig struct {
	WorkerURL string `yaml:"worker_url"`
	APISecret string `yaml:"api_secret"`
}

// BrevoConfig holds optional email-channel settings.
type BrevoConfig struct {
	APIKey      string `yaml:"api_key"`
	SenderEmail string `yaml:"sender_email"`
	SenderName  string `yaml:"sender_name"`
}

// Config is the effective arxoial configuration after applying defaults,
// config.yaml, local .env values, and process environment variables.
type Config struct {
	DBPath     string           `yaml:"db_path"`
	ContextDev ContextDevConfig `yaml:"context_dev"`
	Groq       GroqConfig       `yaml:"groq"`
	MapTiler   MapTilerConfig   `yaml:"maptiler"`
	Demo       DemoConfig       `yaml:"demo"`
	UPIID      string           `yaml:"upi_id"`
	Brevo      BrevoConfig      `yaml:"brevo"`

	HomeDir    string `yaml:"-"`
	ConfigDir  string `yaml:"-"`
	ConfigPath string `yaml:"-"`
	EnvPath    string `yaml:"-"`

	environment map[string]string
}

// LoadOptions overrides filesystem and environment inputs. Zero values use the
// production defaults. Set EnvPath to "-" to skip loading a local .env file.
type LoadOptions struct {
	HomeDir    string
	ConfigPath string
	EnvPath    string
	LookupEnv  func(string) (string, bool)
}

// SampleConfigYAML is written by `arx init` when config.yaml does not exist.
const SampleConfigYAML = `# arxoial configuration
# Process environment variables and values from the local .env file override this file.
# Keep real secrets out of version control.

db_path: ~/.arxoial/arxoial.db

context_dev:
  api_key: ""
  monthly_credit_cap: 950

groq:
  api_key: ""

maptiler:
  api_key: ""

demo:
  worker_url: ""
  api_secret: ""

upi_id: ""

brevo:
  api_key: ""
  sender_email: ""
  sender_name: ""
`

// EnvSpecs returns the environment settings reported by `arx init`, in a
// stable order.
func EnvSpecs() []EnvSpec {
	out := make([]EnvSpec, len(envSpecs))
	copy(out, envSpecs)
	return out
}

// DefaultConfig returns the built-in configuration for a home directory.
func DefaultConfig(homeDir string) Config {
	return Config{
		DBPath: filepath.Join(homeDir, AppDirName, DefaultDBFileName),
		ContextDev: ContextDevConfig{
			MonthlyCreditCap: DefaultContextDevCreditCap,
		},
		HomeDir: homeDir,
	}
}

// EnsureSampleConfig creates the config directory and writes a sample
// config.yaml when the file does not already exist. It never overwrites an
// existing config file.
func EnsureSampleConfig(path string) (bool, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, fmt.Errorf("creating config directory %s: %w", dir, err)
	}

	if info, err := os.Stat(path); err == nil {
		if info.IsDir() {
			return false, fmt.Errorf("config path %s is a directory", path)
		}
		return false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("checking config file %s: %w", path, err)
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		if info, statErr := os.Stat(path); statErr == nil && info.IsDir() {
			return false, fmt.Errorf("config path %s is a directory", path)
		}
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("creating config file %s: %w", path, err)
	}

	if _, err := io.WriteString(f, SampleConfigYAML); err != nil {
		_ = f.Close()
		return false, fmt.Errorf("writing config file %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return false, fmt.Errorf("closing config file %s: %w", path, err)
	}
	return true, nil
}

// Load resolves the effective configuration. Precedence, highest first:
// process environment, local .env, ~/.arxoial/config.yaml, built-in defaults.
func Load(opts LoadOptions) (Config, error) {
	homeDir := strings.TrimSpace(opts.HomeDir)
	if homeDir == "" {
		var err error
		homeDir, err = os.UserHomeDir()
		if err != nil {
			return Config{}, fmt.Errorf("resolving home directory: %w", err)
		}
	}
	homeDir = filepath.Clean(homeDir)

	configPath := strings.TrimSpace(opts.ConfigPath)
	if configPath == "" {
		configPath = filepath.Join(homeDir, AppDirName, ConfigFileName)
	}
	configPath = filepath.Clean(configPath)

	envPath := opts.EnvPath
	if envPath == "" {
		envPath = ".env"
	}

	lookupEnv := opts.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}

	cfg := DefaultConfig(homeDir)
	cfg.ConfigPath = configPath
	cfg.ConfigDir = filepath.Dir(configPath)
	if envPath != "-" {
		cfg.EnvPath = filepath.Clean(envPath)
	}

	if err := loadYAML(configPath, &cfg); err != nil {
		return Config{}, err
	}

	envFromFile, err := readDotEnv(envPath)
	if err != nil {
		return Config{}, err
	}

	environment := make(map[string]string, len(managedEnvKeys))
	for _, key := range managedEnvKeys {
		if value, ok := envFromFile[key]; ok {
			environment[key] = value
		}
	}
	for _, key := range managedEnvKeys {
		if value, ok := lookupEnv(key); ok {
			environment[key] = value
		}
	}
	cfg.environment = environment

	applyString(&cfg.Groq.APIKey, environment[EnvGroqAPIKey])
	applyString(&cfg.ContextDev.APIKey, environment[EnvContextDevAPIKey])
	applyString(&cfg.MapTiler.APIKey, environment[EnvMapTilerAPIKey])
	applyString(&cfg.Demo.WorkerURL, environment[EnvDemoWorkerURL])
	applyString(&cfg.Demo.APISecret, environment[EnvDemoAPISecret])
	applyString(&cfg.UPIID, environment[EnvUPIID])
	applyString(&cfg.Brevo.APIKey, environment[EnvBrevoAPIKey])
	applyString(&cfg.Brevo.SenderEmail, environment[EnvEmailFrom])
	applyString(&cfg.Brevo.SenderName, environment[EnvEmailFromName])

	if raw := strings.TrimSpace(environment[EnvContextDevMonthlyCreditCap]); raw != "" {
		capValue, err := strconv.Atoi(raw)
		if err != nil || capValue < 0 {
			return Config{}, fmt.Errorf("%s must be a non-negative integer, got %q", EnvContextDevMonthlyCreditCap, raw)
		}
		cfg.ContextDev.MonthlyCreditCap = capValue
	}

	if cfg.ContextDev.MonthlyCreditCap < 0 {
		return Config{}, fmt.Errorf("context_dev.monthly_credit_cap must be non-negative, got %d", cfg.ContextDev.MonthlyCreditCap)
	}

	cfg.Demo.WorkerURL = strings.TrimRight(strings.TrimSpace(cfg.Demo.WorkerURL), "/")
	cfg.DBPath = strings.TrimSpace(cfg.DBPath)
	if cfg.DBPath == "" {
		cfg.DBPath = filepath.Join(homeDir, AppDirName, DefaultDBFileName)
	}
	cfg.DBPath = expandHome(cfg.DBPath, homeDir)

	return cfg, nil
}

func loadYAML(path string, cfg *Config) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading config file %s: %w", path, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}

	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("parsing config file %s: %w", path, err)
	}
	return nil
}

func readDotEnv(path string) (map[string]string, error) {
	if path == "-" {
		return map[string]string{}, nil
	}
	values, err := godotenv.Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading .env file %s: %w", path, err)
	}
	return values, nil
}

func applyString(dst *string, value string) {
	if trimmed := strings.TrimSpace(value); trimmed != "" {
		*dst = trimmed
	}
}

func expandHome(path, homeDir string) string {
	if path == "~" {
		return homeDir
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(homeDir, filepath.FromSlash(strings.TrimPrefix(path, "~/")))
	}
	return filepath.Clean(path)
}

// LookupEnv reports a non-empty value from the local .env overlay or process
// environment. Process environment values win over .env values.
func (c *Config) LookupEnv(name string) (string, bool) {
	value, ok := c.environment[name]
	if !ok || strings.TrimSpace(value) == "" {
		return "", false
	}
	return value, true
}

// Configured reports whether a known setting has a non-empty effective value,
// whether it came from config.yaml, .env, or the process environment.
func (c *Config) Configured(name string) bool {
	switch name {
	case EnvGroqAPIKey:
		return strings.TrimSpace(c.Groq.APIKey) != ""
	case EnvContextDevAPIKey:
		return strings.TrimSpace(c.ContextDev.APIKey) != ""
	case EnvMapTilerAPIKey:
		return strings.TrimSpace(c.MapTiler.APIKey) != ""
	case EnvDemoWorkerURL:
		return strings.TrimSpace(c.Demo.WorkerURL) != ""
	case EnvDemoAPISecret:
		return strings.TrimSpace(c.Demo.APISecret) != ""
	case EnvUPIID:
		return strings.TrimSpace(c.UPIID) != ""
	case EnvBrevoAPIKey:
		return strings.TrimSpace(c.Brevo.APIKey) != ""
	case EnvEmailFrom:
		return strings.TrimSpace(c.Brevo.SenderEmail) != ""
	case EnvEmailFromName:
		return strings.TrimSpace(c.Brevo.SenderName) != ""
	default:
		return false
	}
}
