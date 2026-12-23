package command

import (
	"runtime/debug"
	"slices"
	"testing"
)

func TestLinkedLibraries(t *testing.T) {
	deps := []*debug.Module{
		{Path: "example.org/new"},
		{Path: "github.com/gotracker/playback", Replace: &debug.Module{Path: "../playback"}},
		{Path: "example.org/cli", Replace: &debug.Module{Path: "github.com/spf13/cobra", Version: "v1.10.2"}},
	}

	want := []libraryInfo{
		{Name: "Cobra", Package: "github.com/spf13/cobra", Homepage: "https://github.com/spf13/cobra", License: "Apache-2.0"},
		{Name: "Playback", Package: "github.com/gotracker/playback", Homepage: "https://github.com/gotracker/playback", License: "Unlicense OR MIT"},
		{Name: "example.org/new", Package: "example.org/new", Homepage: "https://pkg.go.dev/example.org/new", License: "Unknown"},
	}

	if got := linkedLibraries(deps); !slices.Equal(got, want) {
		t.Fatalf("linked libraries:\n got: %+v\nwant: %+v",
			got,
			want)
	}
}
