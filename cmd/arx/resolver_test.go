package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestNameserversFromFile(t *testing.T) {
	t.Setenv("PREFIX", t.TempDir())
	path := filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(path, []byte(`# Termux DNS
nameserver 8.8.8.8
nameserver 1.1.1.1
search lan
`), 0o644); err != nil {
		t.Fatal(err)
	}

	got := nameserversFromFile(path)
	want := []string{"8.8.8.8", "1.1.1.1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("nameserversFromFile() = %v, want %v", got, want)
	}

	invalid := filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(invalid, []byte("nameserver not-an-ip\nnameserver 9.9.9.9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := nameserversFromFile(invalid); !reflect.DeepEqual(got, []string{"9.9.9.9"}) {
		t.Errorf("nameserversFromFile(invalid) = %v, want [9.9.9.9]", got)
	}

	if got := nameserversFromFile(filepath.Join(t.TempDir(), "missing")); got != nil {
		t.Errorf("nameserversFromFile(missing) = %v, want nil", got)
	}
}
