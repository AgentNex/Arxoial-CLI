package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestLookPathUsesFilesystemWithoutEaccess(t *testing.T) {
	first := t.TempDir()
	second := t.TempDir()

	nonExecutable := filepath.Join(first, "tool")
	if err := os.WriteFile(nonExecutable, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(second, "tool")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", first+string(os.PathListSeparator)+second)

	got, err := lookPath("tool")
	if err != nil {
		t.Fatalf("lookPath() error = %v", err)
	}
	if got != executable {
		t.Errorf("lookPath() = %q, want %q (skip non-executable)", got, executable)
	}

	if _, err := lookPath("missing-tool"); err != exec.ErrNotFound {
		t.Errorf("lookPath(missing) error = %v, want exec.ErrNotFound", err)
	}

	if _, err := lookPath(nonExecutable); err != exec.ErrNotFound {
		t.Errorf("lookPath(non-executable path) error = %v, want exec.ErrNotFound", err)
	}
}
