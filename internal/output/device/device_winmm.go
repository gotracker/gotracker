//go:build windows
// +build windows

package device

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/mixing/sampling"
	winmm "github.com/heucuva/go-winmm"
)

const (
	winmmName           = "winmm"
	winmmHeaders        = 3
	winmmBufferTime     = 40 * time.Millisecond
	winmmMaxPendingRows = 256
)

type winmmOutput interface {
	Write([]byte) *winmm.WaveOutData
	IsHeaderFinished(*winmm.WaveOutData) bool
	Close()
}

type winmmDevice struct {
	device
	mix        mixing.Mixer
	sampleRate int
	sampFmt    sampling.Format
	waveout    winmmOutput
}

type winmmRow struct {
	row    deviceCommon.Row
	offset time.Duration
}

type winmmBlock struct {
	queued *atomic.Int64
	frames int64
	pcm    []byte
	rows   []winmmRow
	header *winmm.WaveOutData
}

type winmmRowQueue struct {
	mu         sync.Mutex
	pending    [winmmMaxPendingRows]deviceCommon.Row
	head       int
	count      int
	coalescing bool
	wake       chan struct{}
}

func (queue *winmmRowQueue) enqueue(row deviceCommon.Row) {
	queue.mu.Lock()
	if queue.coalescing || queue.count == len(queue.pending) {
		row = queue.displayRow(row)
		if !queue.coalescing {
			clear(queue.pending[:])
			queue.coalescing = true
		}

		queue.pending[queue.head] = row
		queue.count = 1
	} else {
		queue.pending[(queue.head+queue.count)%len(queue.pending)] = row
		queue.count++
	}

	queue.mu.Unlock()

	select {
	case queue.wake <- struct{}{}:
	default:
	}
}

func (queue *winmmRowQueue) displayRow(row deviceCommon.Row) deviceCommon.Row {
	if row.Tick == 0 || row.RowText != nil {
		return row
	}

	for offset := queue.count - 1; offset >= 0; offset-- {
		previous := queue.pending[(queue.head+offset)%len(queue.pending)]
		if previous.Song != row.Song || previous.Order != row.Order || previous.Row != row.Row {
			break
		}

		if previous.RowText != nil {
			return previous
		}

		if previous.Tick == 0 {
			break
		}
	}

	return row
}

func (queue *winmmRowQueue) take() (deviceCommon.Row, bool) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	if queue.count == 0 {
		return deviceCommon.Row{}, false
	}

	row := queue.pending[queue.head]
	queue.pending[queue.head] = deviceCommon.Row{}
	queue.head = (queue.head + 1) % len(queue.pending)
	queue.count--
	queue.coalescing = false
	return row, true
}

func (winmmDevice) GetKind() deviceCommon.Kind {
	return deviceCommon.KindSoundCard
}

// Name returns the device name
func (winmmDevice) Name() string {
	return winmmName
}

func newWinMMDevice(settings deviceCommon.Settings) (Device, error) {
	d := winmmDevice{
		device: device{
			onRowOutput: settings.OnRowOutput,
		},
		mix: mixing.Mixer{
			Channels: settings.Channels,
		},
		sampleRate: settings.SamplesPerSecond,
	}

	switch settings.BitsPerSample {
	case 8:
		d.sampFmt = sampling.Format8BitUnsigned
	case 16:
		d.sampFmt = sampling.Format16BitLESigned
	}

	waveout, err := winmm.New(settings.Channels, settings.SamplesPerSecond, settings.BitsPerSample)
	if err != nil {
		return nil, err
	}

	if waveout == nil {
		return nil, errors.New("could not create winmm device")
	}

	d.waveout = waveout
	return &d, nil
}

// Play starts the wave output device playing
func (d *winmmDevice) Play(in <-chan *deviceCommon.Buffer) error {
	return d.PlayWithCtx(context.Background(), in)
}

// PlayWithCtx starts the wave output device playing
func (d *winmmDevice) PlayWithCtx(ctx context.Context, in <-chan *deviceCommon.Buffer) error {
	if mixing.GetPanMixer(d.mix.Channels) == nil {
		return errors.New("invalid pan mixer - check channel count")
	}

	if d.sampleRate <= 0 {
		return errors.New("invalid WinMM sample rate")
	}

	free := make(chan *winmmBlock, winmmHeaders)
	ready := make(chan *winmmBlock, winmmHeaders)
	for range winmmHeaders {
		free <- &winmmBlock{}
	}

	go d.submitBlocks(ctx, in, free, ready)

	var notifications *winmmRowQueue
	if d.onRowOutput != nil {
		notifications = &winmmRowQueue{wake: make(chan struct{}, 1)}
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			for range notifications.wake {
				for {
					row, ok := notifications.take()
					if !ok {
						break
					}

					d.onRowOutput(deviceCommon.KindSoundCard, row)
				}
			}
		}()
		defer func() {
			close(notifications.wake)
			<-finished
		}()
	}

	for block := range ready {
		start := time.Now()
		rows := block.rows
		var consumed int64
		for block.header != nil && !d.waveout.IsHeaderFinished(block.header) {
			if block.queued != nil {
				played := min(block.frames, int64(time.Since(start))*int64(d.sampleRate)/int64(time.Second))
				block.queued.Add(consumed - played)
				consumed = played
			}

			for len(rows) > 0 && time.Since(start) >= rows[0].offset {
				notifications.enqueue(rows[0].row)
				rows = rows[1:]
			}

			time.Sleep(time.Millisecond)
		}

		for _, pending := range rows {
			notifications.enqueue(pending.row)
		}

		if block.queued != nil {
			block.queued.Add(consumed - block.frames)
			block.queued, block.frames = nil, 0
		}

		clear(block.rows)
		block.rows = block.rows[:0]
		block.pcm = block.pcm[:0]
		block.header = nil
		free <- block
	}

	return ctx.Err()
}

func (d *winmmDevice) submitBlocks(ctx context.Context, in <-chan *deviceCommon.Buffer, free <-chan *winmmBlock, ready chan<- *winmmBlock) {
	defer close(ready)
	minFrames := int((time.Duration(d.sampleRate)*winmmBufferTime + time.Second - 1) / time.Second)
	for {
		block := <-free
		frames := 0
	fill:
		for frames < minFrames {
			select {
			case <-ctx.Done():
				return
			case buf, ok := <-in:
				if !ok {
					if frames == 0 {
						return
					}
					break fill
				}

				if d.onRowOutput != nil {
					offset := time.Duration(frames) * time.Second / time.Duration(d.sampleRate)
					block.rows = append(block.rows, winmmRow{row: buf.Row, offset: offset})
				}

				if buf.SamplesLen == 0 {
					buf.Release()
					break fill
				}

				block.pcm = append(block.pcm, buf.PCM(d.mix.Channels, d.sampFmt)...)
				frames += buf.SamplesLen
				if counter := buf.Transfer(); counter != nil {
					block.queued = counter
					block.frames += int64(buf.SamplesLen)
				}

				buf.Release()
			}
		}

		if len(block.pcm) != 0 {
			block.header = d.waveout.Write(block.pcm)
		}

		ready <- block
	}
}

// Close closes the wave output device
func (d *winmmDevice) Close() error {
	if d.waveout != nil {
		d.waveout.Close()
	}
	return nil
}

func init() {
	Map[winmmName] = deviceDetails{
		create: newWinMMDevice,
		Kind:   deviceCommon.KindSoundCard,
	}
}
