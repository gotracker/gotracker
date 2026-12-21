//go:build windows
// +build windows

package device

import (
	"context"
	"errors"
	"sync"
	"time"

	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/mixing/sampling"
	winmm "github.com/heucuva/go-winmm"
)

const (
	winmmName       = "winmm"
	winmmHeaders    = 3
	winmmBufferTime = 40 * time.Millisecond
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
	pcm    []byte
	rows   []winmmRow
	header *winmm.WaveOutData
}

type winmmRowQueue struct {
	mu      sync.Mutex
	pending []deviceCommon.Row
	wake    chan struct{}
}

func (queue *winmmRowQueue) enqueue(row deviceCommon.Row) {
	queue.mu.Lock()
	queue.pending = append(queue.pending, row)
	queue.mu.Unlock()

	select {
	case queue.wake <- struct{}{}:
	default:
	}
}

func (queue *winmmRowQueue) take(reuse []deviceCommon.Row) []deviceCommon.Row {
	clear(reuse)
	queue.mu.Lock()
	batch := queue.pending
	queue.pending = reuse[:0]
	queue.mu.Unlock()
	return batch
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

	var notifications winmmRowQueue
	if d.onRowOutput != nil {
		notifications.wake = make(chan struct{}, 1)
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			var batch []deviceCommon.Row
			for range notifications.wake {
				batch = notifications.take(batch)
				for _, row := range batch {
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
		for block.header != nil && !d.waveout.IsHeaderFinished(block.header) {
			for len(rows) > 0 && time.Since(start) >= rows[0].offset {
				notifications.enqueue(rows[0].row)
				rows = rows[1:]
			}

			time.Sleep(time.Millisecond)
		}

		for _, pending := range rows {
			notifications.enqueue(pending.row)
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
