package file

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"

	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/output"
	"github.com/gotracker/playback/player/render"
)

func TestWAVUnsignedMono(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mono.wav")
	device, err := newFileWavDevice(deviceCommon.Settings{Filepath: path, Channels: 1, SamplesPerSecond: 8000, BitsPerSample: 8})
	if err != nil {
		t.Fatal(err)
	}

	buffer := <-deviceCommon.NewBuffers(1)
	buffer.Premix(&output.PremixData{SamplesLen: 3, MixerVolume: 1, Userdata: &render.RowRender{}})
	queue := make(chan *deviceCommon.Buffer, 1)
	queue <- buffer
	close(queue)
	if err := device.Play(queue, nil); err != nil {
		t.Fatal(err)
	}

	if err := device.Close(); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if len(data) != 48 || binary.LittleEndian.Uint32(data[4:]) != 40 || binary.LittleEndian.Uint32(data[40:]) != 3 || !bytes.Equal(data[44:], []byte{128, 128, 128, 0}) {
		t.Fatalf("expected three unsigned silent samples and one pad byte: %x",
			data)
	}
}

func testInvalidFileSettings(t *testing.T, factory FileFactory, extra ...deviceCommon.Settings) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "existing")
	if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}

	invalid := []deviceCommon.Settings{
		{Channels: 0, SamplesPerSecond: 44100, BitsPerSample: 16},
		{Channels: 3, SamplesPerSecond: 44100, BitsPerSample: 16},
		{Channels: 2, SamplesPerSecond: 0, BitsPerSample: 16},
		{Channels: 2, SamplesPerSecond: -1, BitsPerSample: 16},
	}

	for _, settings := range append(invalid, extra...) {
		settings.Filepath = path
		device, err := factory(settings)
		if err == nil {
			_ = device.Close()
			t.Fatalf("accepted invalid settings: %+v",
				settings)
		}
	}

	if data, err := os.ReadFile(path); err != nil || string(data) != "existing" {
		t.Fatalf("destination changed: %q, %v",
			data,
			err)
	}
}

func TestWAVRejectsInvalidSettingsBeforeOpening(t *testing.T) {
	invalid := []deviceCommon.Settings{
		{
			Channels:         4,
			SamplesPerSecond: math.MaxInt32,
			BitsPerSample:    16,
		},
	}

	for _, bits := range []int{0, 12, 24, 32} {
		invalid = append(invalid, deviceCommon.Settings{
			Channels:         2,
			SamplesPerSecond: 44100,
			BitsPerSample:    bits,
		})
	}

	testInvalidFileSettings(t, newFileWavDevice, invalid...)
}

func TestWAVSizeLimit(t *testing.T) {
	testWAVSizeLimit(t, false, 44)
	testWAVSizeLimit(t, true, 46)
}

func testWAVSizeLimit(t *testing.T, formatEx bool, headerSize int) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "limit.wav")
	device, err := newFileWavDevice(deviceCommon.Settings{
		Filepath:         path,
		WAVFormatEx:      formatEx,
		Channels:         1,
		SamplesPerSecond: 8000,
		BitsPerSample:    8,
	})
	if err != nil {
		t.Fatal(err)
	}

	wav := device.(*fileWav)
	wav.sz = math.MaxUint32 - uint32(headerSize-8) - 2
	free := deviceCommon.NewBuffers(2)
	queue := make(chan *deviceCommon.Buffer, 2)
	for range 2 {
		buffer := <-free
		buffer.Premix(&output.PremixData{
			SamplesLen:  1,
			MixerVolume: 1,
			Userdata:    &render.RowRender{},
		})
		queue <- buffer
	}

	close(queue)
	written := 0
	err = wav.Play(queue, func(deviceCommon.Row) { written++ })
	if closeErr := wav.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}

	if err != errWAVSizeLimit {
		t.Fatalf("formatEx=%t: expected RIFF size limit error, got %v",
			formatEx,
			err)
	}

	data, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("read returned unexpected error: %v",
			readErr)
	}
	if written != 1 || len(free) != 2 || len(data) != headerSize+1 || binary.LittleEndian.Uint32(data[4:]) != math.MaxUint32-1 {
		t.Fatalf("callbacks %d, buffers %d, data %x",
			written,
			len(free),
			data)
	}
}

func TestWAVQueuedFrames(t *testing.T) {
	testWAVQueuedFrames(t, false, 44)
	testWAVQueuedFrames(t, true, 46)
}

func testWAVQueuedFrames(t *testing.T, formatEx bool, headerSize int) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "queued.wav")
	device, err := newFileWavDevice(deviceCommon.Settings{Filepath: path, WAVFormatEx: formatEx, Channels: 2, SamplesPerSecond: 48000, BitsPerSample: 16})
	if err != nil {
		t.Fatal(err)
	}
	free := deviceCommon.NewBuffers(1)
	queue := make(chan *deviceCommon.Buffer, 1)
	bus := mixing.StereoMixer{Frames: []mixing.StereoFrame{{0.5, -0.5}, {1, 0}}}
	want := bus.AppendPCM16LE(nil)
	buf := <-free
	buf.Stereo(render.RowRender{Order: 3}, &bus)
	queue <- buf
	close(queue)
	var written []deviceCommon.Row
	if err := device.Play(queue, func(row deviceCommon.Row) { written = append(written, row) }); err != nil {
		t.Fatal(err)
	}
	if err := device.Close(); err != nil {
		t.Fatal(err)
	}
	if len(free) != 1 || len(written) != 1 || written[0].Order != 3 {
		t.Fatal("missing buffer release or progress metadata")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != headerSize+len(want) || int(binary.LittleEndian.Uint32(data[4:])) != len(data)-8 ||
		int(binary.LittleEndian.Uint32(data[16:])) != headerSize-28 || formatEx && binary.LittleEndian.Uint16(data[36:]) != 0 ||
		string(data[headerSize-8:headerSize-4]) != "data" || int(binary.LittleEndian.Uint32(data[headerSize-4:])) != len(want) || !bytes.Equal(data[headerSize:], want) {
		t.Fatalf("incorrect WAV lengths or payload: %x", data)
	}
}
