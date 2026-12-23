//go:build windows && directsound
// +build windows,directsound

package device

import (
	"context"
	"errors"
	"time"

	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/mixing/sampling"
	directsound "github.com/heucuva/go-directsound"
	win32 "github.com/heucuva/go-win32"
	winmm "github.com/heucuva/go-winmm"
)

const dsoundName = "directsound"

type dsoundDevice struct {
	device

	ds           *directsound.DirectSound
	lpdsbPrimary *directsound.Buffer
	wfx          *winmm.WAVEFORMATEX

	mix     mixing.Mixer
	sampFmt sampling.Format
}

// Name returns the device name
func (dsoundDevice) Name() string {
	return dsoundName
}

func (dsoundDevice) GetKind() deviceCommon.Kind {
	return deviceCommon.KindSoundCard
}

func newDSoundDevice(settings deviceCommon.Settings) (Device, error) {
	d := dsoundDevice{
		device: device{
			onRowOutput: settings.OnRowOutput,
		},
		mix: mixing.Mixer{
			Channels: settings.Channels,
		},
	}

	switch settings.BitsPerSample {
	case 8:
		d.sampFmt = sampling.Format8BitUnsigned
	case 16:
		d.sampFmt = sampling.Format16BitLESigned
	}

	preferredDeviceName := ""
	ds, err := directsound.NewDSound(preferredDeviceName)
	if err != nil {
		return nil, err
	}

	d.ds = ds
	if d.ds == nil {
		return nil, errors.New("could not create directsound device")
	}

	wfx := winmm.PCMFormat(settings.Channels, settings.SamplesPerSecond, settings.BitsPerSample)
	lpdsbPrimary, err := ds.CreateSoundBufferPrimaryFormat(wfx)
	if err != nil {
		ds.Close()
		return nil, err
	}

	d.lpdsbPrimary = lpdsbPrimary
	d.wfx = wfx

	return &d, nil
}

// Play starts the wave output device playing
func (d *dsoundDevice) Play(in <-chan *deviceCommon.Buffer) error {
	return d.PlayWithCtx(context.Background(), in)
}

type playbackData struct {
	row deviceCommon.Row
	pos int
}

type playbackBuffer struct {
	buffer   *directsound.Buffer
	queue    deviceCommon.FrameQueue
	events   []directsound.PositionNotify
	rows     []playbackData
	size     int
	writePos int
}

func (p *playbackBuffer) write(pcm []byte, silence byte) (int, error) {
	size := p.size - p.writePos
	if pcm != nil {
		size = min(size, len(pcm))
	}

	segments, err := p.buffer.Lock(p.writePos, size)
	if err != nil {
		return 0, err
	}

	for _, segment := range segments {
		if pcm == nil {
			for idx := range segment {
				segment[idx] = silence
			}
		} else {
			pcm = pcm[copy(segment, pcm):]
		}
	}

	if err := p.buffer.Unlock(segments); err != nil {
		return 0, err
	}

	p.writePos += size
	return size, nil
}

// PlayWithCtx starts the wave output device playing
func (d *dsoundDevice) PlayWithCtx(ctx context.Context, in <-chan *deviceCommon.Buffer) error {
	if mixing.SpeakerMask(d.mix.Channels) == 0 {
		return errors.New("invalid pan mixer - check channel count")
	}

	myCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var buffers [3]playbackBuffer
	available := make(chan *playbackBuffer, len(buffers))
	ready := make(chan *playbackBuffer, len(buffers))
	size := int(d.wfx.NSamplesPerSec/2) * int(d.wfx.NBlockAlign)
	defer func() {
		for idx := range buffers {
			buf := &buffers[idx]
			buf.queue.Reset()
			if buf.buffer != nil {
				buf.buffer.Release()
			}

			for _, event := range buf.events {
				win32.CloseHandle(event.EventNotify)
			}
		}
	}()
	for idx := range buffers {
		secondary, err := d.ds.CreateSoundBufferSecondary(d.wfx, size)
		if err != nil {
			return err
		}
		buffers[idx] = playbackBuffer{buffer: secondary, size: size}
		available <- &buffers[idx]
	}

	done := make(chan error, 1)
	go func() {
		defer close(ready)
		done <- d.fillBuffers(myCtx, in, available, ready)
	}()
	for buf := range ready {
		if err := d.playWaveBuffer(buf); err != nil {
			cancel()
			<-done
			return err
		}

		buf.queue.Reset()
		clear(buf.rows)
		buf.rows = buf.rows[:0]
		buf.writePos = 0
		available <- buf
	}
	return <-done
}

func (d *dsoundDevice) fillBuffers(ctx context.Context, in <-chan *deviceCommon.Buffer, available <-chan *playbackBuffer, ready chan<- *playbackBuffer) error {
	buf := <-available
	stride := int(d.wfx.NBlockAlign)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case row, ok := <-in:
			if !ok {
				if buf.writePos != 0 {
					var silence byte
					if d.sampFmt == sampling.Format8BitUnsigned {
						silence = 128
					}
					if _, err := buf.write(nil, silence); err != nil {
						return err
					}
					ready <- buf
				}
				return nil
			}
			pcm := row.PCM(d.mix.Channels, d.sampFmt)
			if len(pcm) > 0 {
				buf.rows = append(buf.rows, playbackData{row: row.Row, pos: buf.writePos})
			}
			counter := row.Transfer()
			release := func() {
				if counter != nil && len(pcm) > 0 {
					counter.Add(-int64(len(pcm) / stride))
				}

				row.Release()
			}

			for len(pcm) > 0 {
				written, err := buf.write(pcm, 0)
				if err != nil {
					release()
					return err
				}

				buf.queue.Append(counter, written/stride)
				pcm = pcm[written:]
				if buf.writePos == buf.size {
					ready <- buf
					select {
					case <-ctx.Done():
						release()
						return ctx.Err()
					case buf = <-available:
					}
				}
			}

			release()
		}
	}
}

func (d *dsoundDevice) waitForPosition(p *playbackBuffer, index int) error {
	stride := int64(d.wfx.NBlockAlign)
	for {
		err := win32.WaitForSingleObject(p.events[index].EventNotify, 5*time.Millisecond)
		if err == nil {
			if index < len(p.rows) {
				p.queue.Advance(int64(p.rows[index].pos) / stride)
			}

			return nil
		}

		if !errors.Is(err, win32.WaitTimeout) {
			return err
		}

		cursor, _, err := p.buffer.GetCurrentPosition()
		if err != nil {
			return err
		}

		p.queue.Advance(int64(cursor) / stride)
	}
}

func (d *dsoundDevice) playWaveBuffer(p *playbackBuffer) error {
	notify, err := p.buffer.GetNotify()
	if err != nil {
		return err
	}

	defer notify.Release()

	for len(p.events) <= len(p.rows) {
		event, err := win32.CreateEvent(nil, false, false, "")
		if err != nil {
			return err
		}

		p.events = append(p.events, directsound.PositionNotify{EventNotify: event})
	}

	for idx, row := range p.rows {
		p.events[idx].Offset = uint32(row.pos)
	}

	end := len(p.rows)
	p.events[end].Offset = directsound.DSBPN_OFFSETSTOP
	if err := notify.SetNotificationPositions(p.events[:end+1]); err != nil {
		return err
	}

	// play (non-looping)
	if err := p.buffer.Play(false); err != nil {
		return err
	}

	for idx, row := range p.rows {
		if err := d.waitForPosition(p, idx); err != nil {
			return err
		}

		if d.onRowOutput != nil {
			d.onRowOutput(deviceCommon.KindSoundCard, row.row)
		}
	}

	return d.waitForPosition(p, end)
}

// Close closes the wave output device
func (d *dsoundDevice) Close() error {
	if d.lpdsbPrimary != nil {
		d.lpdsbPrimary.Release()
	}

	if d.ds != nil {
		d.ds.Close()
	}

	return nil
}

func init() {
	Map[dsoundName] = deviceDetails{
		create: newDSoundDevice,
		Kind:   deviceCommon.KindSoundCard,
	}
}
