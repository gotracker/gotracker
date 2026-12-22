//go:build flac

package file

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/player/render"
	"github.com/mewkiz/flac"
)

func TestFLACRejectsInvalidSettingsBeforeOpening(t *testing.T) {
	invalid := []deviceCommon.Settings{
		{Channels: 2, SamplesPerSecond: 655360, BitsPerSample: 16},
		{Channels: 2, SamplesPerSecond: 65536, BitsPerSample: 16},
	}

	for _, bits := range []int{0, 12, 20, 32} {
		invalid = append(invalid, deviceCommon.Settings{
			Channels:         2,
			SamplesPerSecond: 44100,
			BitsPerSample:    bits,
		})
	}

	testInvalidFileSettings(t, newFileFlacDevice, invalid...)
}

func TestFLACQueuedFrames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queued.flac")
	device, err := newFileFlacDevice(deviceCommon.Settings{Filepath: path, Channels: 2, SamplesPerSecond: 48000, BitsPerSample: 16})
	if err != nil {
		t.Fatal(err)
	}
	free := deviceCommon.NewBuffers(1)
	queue := make(chan *deviceCommon.Buffer, 1)
	var bus mixing.StereoMixer
	var written int
	var want []mixing.StereoFrame
	queueTick := func(tick int) {
		buf := <-free
		bus.Begin(tick*32, 1)
		if tick == 2 {
			bus.Frames[1] = mixing.StereoFrame{0.5, -0.25}
		}
		want = append(want, bus.Frames...)
		buf.Stereo(render.RowRender{Tick: tick}, &bus)
		queue <- buf
	}
	queueTick(0)
	err = device.Play(queue, func(row deviceCommon.Row) {
		if row.Tick != written || len(free) != 1 {
			t.Fatalf("missing metadata or release for tick %d", written)
		}
		written++
		if written == 3 {
			close(queue)
		} else {
			queueTick(written)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := device.Close(); err != nil {
		t.Fatal(err)
	}
	encoded, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := flac.New(bytes.NewReader(encoded))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	for len(want) > 0 {
		block, err := stream.ParseNext()
		if err != nil {
			t.Fatal(err)
		}
		for idx := range int(block.BlockSize) {
			for lane, sample := range want[idx] {
				if block.Subframes[lane].Samples[idx] != sample.ToIntSample(16) {
					t.Fatal("FLAC samples changed after slot reuse")
				}
			}
		}
		want = want[block.BlockSize:]
	}
	if _, err := stream.ParseNext(); err != io.EOF || written != 3 {
		t.Fatalf("end of stream: %v, %d callbacks", err, written)
	}
}
