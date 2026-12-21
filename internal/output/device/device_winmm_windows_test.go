package device

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/mixing/sampling"
	"github.com/gotracker/playback/player/render"
	winmm "github.com/heucuva/go-winmm"
)

type testWaveOut struct {
	mu        sync.Mutex
	available chan *winmm.WaveOutData
	writes    chan int
	playing   map[*winmm.WaveOutData][]byte
	played    []byte
}

func (out *testWaveOut) Write(pcm []byte) *winmm.WaveOutData {
	header := <-out.available
	out.mu.Lock()
	out.playing[header] = pcm
	out.mu.Unlock()
	out.writes <- len(pcm)
	return header
}

func (out *testWaveOut) IsHeaderFinished(header *winmm.WaveOutData) bool {
	out.mu.Lock()
	out.played = append(out.played, out.playing[header]...)
	delete(out.playing, header)
	out.mu.Unlock()
	out.available <- header
	return true
}

func (out *testWaveOut) Close() {}

func newTestWaveOut() *testWaveOut {
	out := &testWaveOut{
		available: make(chan *winmm.WaveOutData, 3),
		writes:    make(chan int, 32),
		playing:   make(map[*winmm.WaveOutData][]byte),
	}

	for range cap(out.available) {
		out.available <- new(winmm.WaveOutData)
	}

	return out
}

func TestWinMMCancelPartialBlock(t *testing.T) {
	out := newTestWaveOut()
	dev := winmmDevice{waveout: out, mix: mixing.Mixer{Channels: 2}, sampFmt: sampling.Format16BitLESigned, sampleRate: 48000}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	free := deviceCommon.NewBuffers(1)
	in := make(chan *deviceCommon.Buffer)
	done := make(chan error, 1)
	go func() { done <- dev.PlayWithCtx(ctx, in) }()
	for tick := range 3 {
		buf := <-free
		buf.Stereo(render.RowRender{Row: tick}, &mixing.StereoMixer{Frames: make([]mixing.StereoFrame, 480)})
		in <- buf
	}

	cancel()
	if err := <-done; err != context.Canceled || len(free) != 1 || len(out.writes) != 0 {
		t.Fatalf("cancel: %v, returned buffers: %d, submitted blocks: %d",
			err,
			len(free),
			len(out.writes))
	}
}

func TestWinMMFastTicks(t *testing.T) {
	const ticks = 23
	out := newTestWaveOut()
	free := deviceCommon.NewBuffers(ticks)
	in := make(chan *deviceCommon.Buffer, ticks)
	var want []byte
	for tick := range ticks {
		buf := <-free
		bus := mixing.StereoMixer{Frames: make([]mixing.StereoFrame, 441)}
		bus.Frames[0][0] = 0.5
		bus.Frames[tick][1] = -0.25
		buf.Stereo(render.RowRender{Order: 13, Row: 100 + tick}, &bus)
		want = append(want, buf.PCM(2, sampling.Format16BitLESigned)...)
		in <- buf
	}

	close(in)
	dev := winmmDevice{waveout: out, mix: mixing.Mixer{Channels: 2}, sampFmt: sampling.Format16BitLESigned, sampleRate: 44100}
	resume := make(chan struct{})
	var rows []int
	dev.onRowOutput = func(_ deviceCommon.Kind, row deviceCommon.Row) {
		<-resume
		rows = append(rows, row.Row)
	}

	done := make(chan error, 1)
	go func() { done <- dev.Play(in) }()
	for count, frames := range []int{1764, 1764, 1764, 1764, 1764, 1323} {
		select {
		case size := <-out.writes:
			if size != frames*4 {
				t.Errorf("write %d: got %d bytes, want %d",
					count,
					size,
					frames*4)
			}

		case <-time.After(time.Second):
			t.Errorf("blocked display stalled WinMM after %d writes",
				count)
		}
	}

	close(resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(out.played, want) || len(free) != ticks || len(out.available) != 3 {
		t.Fatalf("played %d/%d bytes, returned %d buffers and %d headers",
			len(out.played),
			len(want),
			len(free),
			len(out.available))
	}

	if len(rows) != ticks {
		t.Fatalf("got %d callbacks, want %d",
			len(rows),
			ticks)
	}

	for tick, row := range rows {
		if row != 100+tick {
			t.Fatalf("callback %d: row %d",
				tick,
				row)
		}
	}
}
