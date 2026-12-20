package file

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/player/render"
)

func TestWAVQueuedFrames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queued.wav")
	device, err := newFileWavDevice(deviceCommon.Settings{Filepath: path, Channels: 2, SamplesPerSecond: 48000, BitsPerSample: 16})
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
	if len(data) != 44+len(want) || int(binary.LittleEndian.Uint32(data[4:])) != len(data)-8 || int(binary.LittleEndian.Uint32(data[40:])) != len(want) || !bytes.Equal(data[44:], want) {
		t.Fatalf("incorrect WAV lengths or payload: %x", data)
	}
}
