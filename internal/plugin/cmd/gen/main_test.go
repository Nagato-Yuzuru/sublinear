package main

import (
	"bytes"
	"path/filepath"
	"testing"
)

func TestRun(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer
	if err := run([]string{"-root", filepath.Join("..", "..", "..", "..")}, &stderr); err != nil {
		t.Fatalf("run() = %v, want nil", err)
	}
	if err := run([]string{"-unknown-flag"}, &stderr); err == nil {
		t.Fatal("run(-unknown-flag) = nil, want error")
	}
	if err := run([]string{"-root", t.TempDir()}, &stderr); err == nil {
		t.Fatal("run(empty dir) = nil, want error")
	}
}
