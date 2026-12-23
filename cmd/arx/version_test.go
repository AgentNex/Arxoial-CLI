package main

import (
	"strings"
	"testing"
)

func TestResolveVersion(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		embedded      string
		moduleVersion string
		revision      string
		want          string
	}{
		{name: "embedded wins", embedded: "v1.2.3", moduleVersion: "v0.0.1", revision: "abcdef123456", want: "v1.2.3"},
		{name: "module version", embedded: "dev", moduleVersion: "v0.1.2", revision: "abcdef123456", want: "v0.1.2"},
		{name: "revision fallback", embedded: "", moduleVersion: "(devel)", revision: "abcdef123456", want: "dev+abcdef1"},
		{name: "unknown", embedded: "dev", moduleVersion: "(devel)", revision: "", want: "dev"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveVersion(tt.embedded, tt.moduleVersion, tt.revision); got != tt.want {
				t.Errorf("resolveVersion() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestVersionFlag(t *testing.T) {
	old := version
	version = "v9.9.9-test"
	t.Cleanup(func() { version = old })

	tc := newTestCLI(t)
	stdout, stderr, err := tc.run(t, "--version")
	if err != nil {
		t.Fatalf("--version error = %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	if got, want := strings.TrimSpace(stdout), "arx version v9.9.9-test"; got != want {
		t.Errorf("--version output = %q, want %q", got, want)
	}
}
