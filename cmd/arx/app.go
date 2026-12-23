package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/arxoial/arxoial/internal/config"
)

// App holds the CLI's injectable runtime dependencies. Production code uses
// NewApp; tests replace the function fields with deterministic fakes.
type App struct {
	JSON       bool
	HomeDir    func() (string, error)
	Getwd      func() (string, error)
	LookupEnv  func(string) (string, bool)
	LookupPath func(string) (string, error)
	Now        func() time.Time

	// GroqBaseURL overrides the Groq API base URL (tests use an httptest server).
	GroqBaseURL string
	// MapTilerBaseURL, OverpassURL, and ContextDevBaseURL override hunter
	// endpoints in tests; empty values use production defaults.
	MapTilerBaseURL   string
	OverpassURL       string
	ContextDevBaseURL string
	// DemoWorkerURL overrides the Cloudflare demo Worker base URL in tests.
	DemoWorkerURL string
	// BrevoBaseURL overrides the Brevo API base URL in tests.
	BrevoBaseURL string
}

// NewApp returns an App wired to the real process environment.
func NewApp() *App {
	return &App{
		HomeDir:    os.UserHomeDir,
		Getwd:      os.Getwd,
		LookupEnv:  os.LookupEnv,
		LookupPath: lookPath,
		Now:        time.Now,
	}
}

// lookPath finds an executable on PATH using os.Stat instead of exec.LookPath.
// exec.LookPath calls faccessat2, which Android's seccomp policy can kill with
// SIGSYS on Termux when the binary was cross-compiled with an upstream Go
// toolchain.
func lookPath(file string) (string, error) {
	if file == "" {
		return "", exec.ErrNotFound
	}
	if strings.ContainsRune(file, os.PathSeparator) {
		return checkExecutable(file)
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		candidate := filepath.Join(dir, file)
		if path, err := checkExecutable(candidate); err == nil {
			return path, nil
		}
	}
	return "", exec.ErrNotFound
}

func checkExecutable(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Mode().Perm()&0o111 == 0 {
		return "", exec.ErrNotFound
	}
	return path, nil
}

func (a *App) ensureDefaults() {
	if a.HomeDir == nil {
		a.HomeDir = os.UserHomeDir
	}
	if a.Getwd == nil {
		a.Getwd = os.Getwd
	}
	if a.LookupEnv == nil {
		a.LookupEnv = os.LookupEnv
	}
	if a.LookupPath == nil {
		a.LookupPath = lookPath
	}
	if a.Now == nil {
		a.Now = time.Now
	}
}

type resolvedPaths struct {
	homeDir    string
	configDir  string
	configPath string
	envPath    string
}

func resolvePaths(app *App) (resolvedPaths, error) {
	homeDir, err := app.HomeDir()
	if err != nil {
		return resolvedPaths{}, fmt.Errorf("resolving home directory: %w", err)
	}
	cwd, err := app.Getwd()
	if err != nil {
		return resolvedPaths{}, fmt.Errorf("resolving working directory: %w", err)
	}
	configDir := filepath.Join(homeDir, config.AppDirName)
	return resolvedPaths{
		homeDir:    homeDir,
		configDir:  configDir,
		configPath: filepath.Join(configDir, config.ConfigFileName),
		envPath:    filepath.Join(cwd, ".env"),
	}, nil
}

func loadConfig(app *App, paths resolvedPaths) (config.Config, error) {
	cfg, err := config.Load(config.LoadOptions{
		HomeDir:    paths.homeDir,
		ConfigPath: paths.configPath,
		EnvPath:    paths.envPath,
		LookupEnv:  app.LookupEnv,
	})
	if err != nil {
		return config.Config{}, fmt.Errorf("loading configuration: %w", err)
	}
	return cfg, nil
}
