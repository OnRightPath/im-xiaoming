package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestWebJournalContract(t *testing.T) {
	root := filepath.Join("..", "..")
	expected, err := generate(root)
	if err != nil {
		t.Fatal(err)
	}
	current, err := os.ReadFile(filepath.Join(root, target))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(current, expected) {
		t.Fatal("journal contract changed, run go run ./cmd/journal-types and update the client payload types")
	}
}
