package vst

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestProbeDiagnostics(t *testing.T) {
	var diagnostics probeDiagnostics
	for _, data := range [][]byte{[]byte("loader failed"), bytes.Repeat([]byte{'!'}, maxProbeDiagnostics), []byte("excess")} {
		if count, err := diagnostics.Write(data); err != nil || count != len(data) {
			t.Fatal("failed to drain stderr", count, err)
		}
	}

	if len(diagnostics) != maxProbeDiagnostics || !bytes.HasPrefix(diagnostics, []byte("loader failed")) {
		t.Fatal("missing or unbounded diagnostics", len(diagnostics))
	}
}

func TestStaticInventory(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "candidate.DLL")
	if err := os.WriteFile(path, []byte("not a plugin"), 0600); err != nil {
		t.Fatal(err)
	}

	list, err := Scan([]string{root, root})
	if err != nil || len(list) != 1 || list[0].Problem == "" {
		t.Fatal(list, err)
	}

	if err := os.WriteFile(path, []byte("different file"), 0600); err != nil {
		t.Fatal(err)
	}

	if _, err := ProbeWorker(path, list[0].SHA256); err == nil {
		t.Fatal("accepted replacement")
	}
}
