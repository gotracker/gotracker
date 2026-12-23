package playlist

import (
	"bytes"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPlaylistRoundTrip(t *testing.T) {
	entry := Song{Filepath: "test.mod"}
	entry.Start.Order.Set(0)
	entry.End.Order.Set(83)
	entry.End.Row.Set(56)
	entry.Loop.Count.Set(-1)
	entry.Fadeout.Length.Set(12)
	entry.Tempo.Set(6)
	entry.BPM.Set(125)
	list := New()
	list.Add(entry)
	list.Add(Song{Filepath: "defaults.it"})

	var encoded bytes.Buffer
	if err := list.WriteYAML(&encoded); err != nil {
		t.Fatal(err)
	}

	decoded, err := ReadYAML(bytes.NewReader(encoded.Bytes()), "")
	if err != nil {
		t.Fatalf("%v\n%s",
			err,
			encoded.String())
	}

	for index, want := range list.songs {
		if got := decoded.GetSong(index); got == nil || *got != want {
			t.Fatalf("song %d: got %+v, want %+v\n%s",
				index,
				got,
				want,
				encoded.String())
		}
	}
}

func TestPlaylistShuffle(t *testing.T) {
	for _, size := range []int{0, 1, 2, 3, 10, 100, 1000} {
		list := New()
		for range size {
			list.Add(Song{})
		}

		list.SetRandomized(true)
		window := list.lastPlayedMaxSize
		for _, played := range []int{0, window / 2, size, size} {
			for _, index := range list.currentPlayOrder[:played] {
				list.MarkPlayed(list.GetSong(index))
			}

			recent := make([]bool, size)
			for _, index := range list.lastPlayed {
				recent[index] = true
			}

			order := list.GetPlaylist()
			if len(order) != size {
				t.Fatalf("got %d entries, want %d",
					len(order),
					size)
			}

			seen := make([]bool, size)
			for position, index := range order {
				if seen[index] || position < window && recent[index] {
					t.Fatalf("size %d, played %d: repeated entry %d at position %d",
						size,
						played,
						index,
						position)
				}

				seen[index] = true
			}
		}
	}
}

func TestPlaylistPaths(t *testing.T) {
	base := t.TempDir()
	absolute := filepath.Join(t.TempDir(), "song.mod")
	paths := []string{"music/song.it", absolute, "../other.xm"}
	want := []string{filepath.Join(base, paths[0]), absolute, filepath.Join(base, paths[2])}
	if runtime.GOOS == "windows" {
		paths = append(paths, `\\server\music\song.s3m`)
		want = append(want, paths[3])
	}

	var input strings.Builder
	input.WriteString("list:\n")
	for _, path := range paths {
		input.WriteString("- file: ")
		input.WriteString(path)
		input.WriteByte('\n')
	}

	list, err := ReadYAML(strings.NewReader(input.String()), base)
	if err != nil {
		t.Fatal(err)
	}

	for index, path := range want {
		if entry := list.GetSong(index); entry == nil || entry.Filepath != path {
			t.Fatalf("entry %d: got %+v, want %q",
				index,
				entry,
				path)
		}
	}
}
