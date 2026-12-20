//go:build windows
// +build windows

package device

import (
	"context"
	"errors"
	"time"

	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/mixing/sampling"
	winmm "github.com/heucuva/go-winmm"
)

const winmmName = "winmm"

type winmmDevice struct {
	device
	mix     mixing.Mixer
	sampFmt sampling.Format
	waveout *winmm.WaveOut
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
	}

	switch settings.BitsPerSample {
	case 8:
		d.sampFmt = sampling.Format8BitUnsigned
	case 16:
		d.sampFmt = sampling.Format16BitLESigned
	}

	var err error
	d.waveout, err = winmm.New(settings.Channels, settings.SamplesPerSecond, settings.BitsPerSample)
	if err != nil {
		return nil, err
	}
	if d.waveout == nil {
		return nil, errors.New("could not create winmm device")
	}
	return &d, nil
}

// Play starts the wave output device playing
func (d *winmmDevice) Play(in <-chan *deviceCommon.Buffer) error {
	return d.PlayWithCtx(context.Background(), in)
}

// PlayWithCtx starts the wave output device playing
func (d *winmmDevice) PlayWithCtx(ctx context.Context, in <-chan *deviceCommon.Buffer) error {
	type RowWave struct {
		Wave *winmm.WaveOutData
		Row  *deviceCommon.Buffer
	}

	panmixer := mixing.GetPanMixer(d.mix.Channels)
	if panmixer == nil {
		return errors.New("invalid pan mixer - check channel count")
	}

	out := make(chan RowWave, 3)

	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case row, ok := <-in:
				if !ok {
					return
				}

				rowWave := RowWave{Row: row}
				if row.SamplesLen > 0 {
					rowWave.Wave = d.waveout.Write(row.PCM(d.mix.Channels, d.sampFmt))
				}

				out <- rowWave
			}
		}
	}()

	for rowWave := range out {
		if d.onRowOutput != nil {
			d.onRowOutput(deviceCommon.KindSoundCard, rowWave.Row.Row)
		}

		for rowWave.Wave != nil && !d.waveout.IsHeaderFinished(rowWave.Wave) {
			time.Sleep(time.Microsecond)
		}

		rowWave.Row.Release()
	}

	return ctx.Err()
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
