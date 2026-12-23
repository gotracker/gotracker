//go:build windows && amd64 && vst2

package vst

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	itfile "github.com/gotracker/goaudiofile/music/tracked/it"
	"github.com/mewkiz/flac"
)

func TestProbeCommand(t *testing.T) {
	path := buildFixture(t)
	other := buildFixture(t, "/DINSTRUMENT")
	broken := buildFixture(t, "/DREFUSE")
	exe := filepath.Join(t.TempDir(), "gotracker.exe")
	build := exec.Command("go", "build", "-tags", "flac,vst2", "-o", exe, "../..")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatal(err, string(output))
	}

	run := func(args ...string) ([]byte, error) {
		return exec.CommandContext(t.Context(), exe, append([]string{"plugins", "probe"}, args...)...).CombinedOutput()
	}

	if data, err := run(path); err == nil || !bytes.Contains(data, []byte("--allow-execution")) {
		t.Fatal(err, string(data))
	}

	data, err := run("--allow-execution", path)
	var meta Metadata
	if err != nil || json.Unmarshal(data, &meta) != nil || meta.ID != 0x47544658 {
		t.Fatal(err, string(data))
	}

	if data, err := run("--allow-execution", path, other); err == nil || !bytes.Contains(data, []byte("duplicate ID")) {
		t.Fatal(err, string(data))
	}

	if data, err := run("--allow-execution", broken); err == nil || !bytes.Contains(data, []byte("invalid VST2 effect")) {
		t.Fatal(err, string(data))
	}

	if data, err := run("--allow-execution", "--timeout=1ns", path); err == nil {
		t.Fatal(string(data))
	}

	t.Run("sampleless IT export", func(t *testing.T) { testITExport(t, exe, other) })
	if err := os.WriteFile(path, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := VerifyDLL(meta.Path, meta.SHA256); err == nil {
		t.Fatal("stale approval survived")
	}
}

func testITExport(t *testing.T, exe, dll string) {
	dir := t.TempDir()
	file, err := inspect(dll)
	if err != nil {
		t.Fatal(err)
	}

	profile := filepath.Join(dir, "routes.yaml")
	configuration := fmt.Sprintf("studio:\n  strict: true\n  slots: {1: synth}\n  routes:\n    synth:\n      approved: true\n      plugin: {path: %q, sha256: %q, id: 0x47544658, offline: true}\n", file.Path, file.SHA256)
	if err := os.WriteFile(profile, []byte(configuration), 0600); err != nil {
		t.Fatal(err)
	}

	head := itfile.ModuleHeader{OrderCount: 2, InstrumentCount: 1, PatternCount: 1, Flags: 13, TrackerVersion: 0x214, TrackerCompatVersion: 0x214, GlobalVolume: 128, MixingVolume: 64, InitialSpeed: 6, InitialTempo: 125, PanningSeparation: 128}
	copy(head.IMPM[:], "IMPM")
	head.ChannelPan[0], head.ChannelVol[0] = 32, 64
	inst := itfile.IMPIInstrument{MidiChannel: 129, GlobalVolume: 128, DefaultPan: 32, TrackerVersion: 0x214}
	copy(inst.IMPI[:], "IMPI")
	for key := range inst.NoteSampleKeyboard {
		inst.NoteSampleKeyboard[key].Note = itfile.Note(key)
	}

	pattern := []byte{0x81, 3, 60, 1, 0, 0x81, 1, 255, 0}
	var module bytes.Buffer
	start := binary.Size(head) + 10
	for _, field := range []any{head, []byte{0, 255}, uint32(start), uint32(start + binary.Size(inst)), inst, uint16(len(pattern)), uint16(2), uint32(0), pattern} {
		if err := binary.Write(&module, binary.LittleEndian, field); err != nil {
			t.Fatal(err)
		}
	}

	song := filepath.Join(dir, "synth.it")
	if err := os.WriteFile(song, module.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}

	for _, extension := range []string{"wav", "flac"} {
		output := filepath.Join(dir, "out."+extension)
		cmd := exec.CommandContext(t.Context(), exe, "play", "--routes", profile, "--route-profile", "studio", "--output", "file", "--output-file", output, "--sample-rate", "48000", song)
		log, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(err, string(log))
		}

		if extension == "wav" {
			data, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}

			start := bytes.Index(data, []byte("data")) + 8
			if start < 8 || len(data) < start+11520*4 || len(data) > start+11600*4 || binary.LittleEndian.Uint16(data[start:]) == 0 || binary.LittleEndian.Uint16(data[start+10000*4:]) != 0 {
				t.Fatalf("invalid instrument output: %d bytes, %s",
					len(data),
					log)
			}
		} else {
			input, err := os.Open(output)
			if err != nil {
				t.Fatal(err)
			}

			defer input.Close()
			stream, err := flac.New(input)
			if err != nil {
				t.Fatal(err)
			}

			frame, err := stream.ParseNext()
			if err != nil || frame.Subframes[0].Samples[0] == 0 {
				t.Fatal("silent FLAC", err, string(log))
			}
		}
	}
}
