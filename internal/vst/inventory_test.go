package vst

import (
	"os"
	"path/filepath"
	"testing"
)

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
