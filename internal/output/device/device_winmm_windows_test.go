package device

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"testing/synctest"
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
	finishAt  []time.Time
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
	if len(out.finishAt) != 0 {
		if time.Now().Before(out.finishAt[0]) {
			return false
		}

		out.finishAt = out.finishAt[1:]
	}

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

func waitWinMM(t *testing.T, done <-chan error, want error) {
	t.Helper()
	select {
	case err := <-done:
		if err != want {
			t.Fatalf("WinMM completion: got %v, want %v",
				err,
				want)
		}

	case <-time.After(time.Second):
		t.Fatal("timed out waiting for WinMM playback to finish")
	}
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
	waitWinMM(t, done, context.Canceled)
	if len(free) != 1 || len(out.writes) != 0 {
		t.Fatalf("cancel: returned buffers: %d, submitted blocks: %d",
			len(free),
			len(out.writes))
	}
}

func TestWinMMRowOffsets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		out := newTestWaveOut()
		start := time.Now()
		for _, millis := range []time.Duration{47, 90, 130} {
			out.finishAt = append(out.finishAt, start.Add(millis*time.Millisecond))
		}

		durations := []int{7, 13, 20, 11, 29, 31, 9}
		free := deviceCommon.NewBuffers(len(durations))
		in := make(chan *deviceCommon.Buffer, len(durations))
		for row, millis := range durations {
			buf := <-free
			buf.Stereo(render.RowRender{Row: row}, &mixing.StereoMixer{Frames: make([]mixing.StereoFrame, millis*48)})
			in <- buf
		}

		close(in)

		dev := winmmDevice{waveout: out, mix: mixing.Mixer{Channels: 2}, sampFmt: sampling.Format16BitLESigned, sampleRate: 48000}
		var offsets []time.Duration
		dev.onRowOutput = func(_ deviceCommon.Kind, row deviceCommon.Row) {
			if row.Row != len(offsets) {
				t.Errorf("callback %d: row %d",
					len(offsets),
					row.Row)
			}

			offsets = append(offsets, time.Since(start))
		}

		done := make(chan error, 1)
		go func() { done <- dev.Play(in) }()
		synctest.Wait()
		if len(out.writes) != 3 || len(out.available) != 0 {
			t.Errorf("expected three queued headers, got %d writes and %d available",
				len(out.writes),
				len(out.available))
		}

		waitWinMM(t, done, nil)
		if len(offsets) != len(durations) {
			t.Fatalf("got %d callbacks, want %d",
				len(offsets),
				len(durations))
		}

		for row, millis := range []time.Duration{0, 7, 20, 47, 58, 90, 121} {
			if want := millis * time.Millisecond; offsets[row] != want {
				t.Errorf("row %d at %v, want %v",
					row,
					offsets[row],
					want)
			}
		}
	})
}

func TestWinMMRowQueueRecovery(t *testing.T) {
	queue := winmmRowQueue{wake: make(chan struct{}, 1)}
	enqueue := func(index int) {
		queue.enqueue(deviceCommon.Row{RowRender: render.RowRender{Row: index}})
	}

	check := func(want int) {
		t.Helper()
		if row, ok := queue.take(); !ok || row.Row != want {
			t.Fatalf("got row %d (available=%t), want %d",
				row.Row,
				ok,
				want)
		}
	}

	for index := range winmmMaxPendingRows + 2 {
		enqueue(index)
	}

	check(winmmMaxPendingRows + 1)
	for index := range winmmMaxPendingRows {
		enqueue(index)
	}

	for index := range winmmMaxPendingRows {
		check(index)
	}

	if _, ok := queue.take(); ok {
		t.Fatal("unexpected row after draining the queue")
	}
}

func TestWinMMOverflowKeepsRowText(t *testing.T) {
	queue := winmmRowQueue{wake: make(chan struct{}, 1)}
	for range winmmMaxPendingRows - 2 {
		queue.enqueue(deviceCommon.Row{})
	}

	text := bytes.NewBufferString("current row")
	queue.enqueue(deviceCommon.Row{RowRender: render.RowRender{Order: 13, Row: 32, RowText: text}})
	for tick := 1; tick < 6; tick++ {
		queue.enqueue(deviceCommon.Row{RowRender: render.RowRender{Order: 13, Row: 32, Tick: tick}})
	}

	if row, ok := queue.take(); !ok || row.RowText != text || row.Tick != 0 || row.Row != 32 || row.Order != 13 {
		t.Fatalf("lost current display row during overflow: %+v",
			row)
	}
}

func TestWinMMRowOverflow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const ticks = 1024
		out := newTestWaveOut()
		dev := winmmDevice{waveout: out, mix: mixing.Mixer{Channels: 2}, sampFmt: sampling.Format16BitLESigned, sampleRate: 48000}
		resume := make(chan struct{})
		var rows []int
		dev.onRowOutput = func(_ deviceCommon.Kind, row deviceCommon.Row) {
			rows = append(rows, row.Row)
			<-resume
		}

		free := deviceCommon.NewBuffers(ticks + 1)
		in := make(chan *deviceCommon.Buffer, ticks+1)
		done := make(chan error, 1)
		go func() { done <- dev.Play(in) }()
		send := func(row, frames int) {
			buf := <-free
			buf.Stereo(render.RowRender{Row: row}, &mixing.StereoMixer{Frames: make([]mixing.StereoFrame, frames)})
			in <- buf
		}

		send(0, 1920)
		synctest.Wait()
		for tick := range ticks {
			send(tick+1, 48)
		}

		close(in)
		synctest.Wait()
		if len(out.played) != (1920+ticks*48)*4 || len(out.available) != winmmHeaders || len(free) != ticks+1 {
			t.Errorf("blocked display: played %d bytes, returned %d headers and %d buffers",
				len(out.played),
				len(out.available),
				len(free))
		}

		close(resume)
		waitWinMM(t, done, nil)
		if len(rows) != 2 || rows[0] != 0 || rows[1] != ticks {
			t.Fatalf("got %d callbacks, want the in-flight row and latest row %d",
				len(rows),
				ticks)
		}
	})
}

func TestWinMMFastTicks(t *testing.T) {
	const ticks = 151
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
readWrites:
	for count := range (ticks + 3) / 4 {
		frames := min(4, ticks-4*count) * 441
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
			break readWrites
		}
	}

	close(resume)
	waitWinMM(t, done, nil)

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
