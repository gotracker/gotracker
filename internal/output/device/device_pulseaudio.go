//go:build linux || pulseaudio
// +build linux pulseaudio

package device

import (
	"context"
	"errors"

	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/mixing/sampling"

	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/gotracker/internal/output/device/pulseaudio"
)

const pulseaudioName = "pulseaudio"

type pulseaudioDevice struct {
	device
	mix     mixing.Mixer
	sampFmt sampling.Format
	pa      *pulseaudio.Client
}

func (pulseaudioDevice) GetKind() deviceCommon.Kind {
	return deviceCommon.KindSoundCard
}

// Name returns the device name
func (pulseaudioDevice) Name() string {
	return pulseaudioName
}

func newPulseAudioDevice(settings deviceCommon.Settings) (Device, error) {
	d := pulseaudioDevice{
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

	play, err := pulseaudio.New("Music", settings.SamplesPerSecond, settings.Channels, settings.BitsPerSample)
	if err != nil {
		return nil, err
	}

	d.pa = play
	return &d, nil
}

// Play starts the wave output device playing
func (d *pulseaudioDevice) Play(in <-chan *deviceCommon.Buffer) error {
	return d.PlayWithCtx(context.Background(), in)
}

// PlayWithCtx starts the wave output device playing
func (d *pulseaudioDevice) PlayWithCtx(ctx context.Context, in <-chan *deviceCommon.Buffer) error {
	if mixing.SpeakerMask(d.mix.Channels) == 0 {
		return errors.New("invalid pan mixer - check channel count")
	}

	var queue deviceCommon.FrameQueue
	defer queue.Reset()
	d.pa.TrackPlayback(&queue)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case row, ok := <-in:
			if !ok {
				return d.pa.Drain(ctx)
			}

			queue.Append(row.Transfer(), row.SamplesLen)
			err := d.pa.Output(ctx, row.PCM(d.mix.Channels, d.sampFmt))
			metadata := row.Row
			row.Release()
			if err != nil {
				return err
			}

			if d.onRowOutput != nil {
				d.onRowOutput(deviceCommon.KindSoundCard, metadata)
			}
		}
	}
}

// Close closes the wave output device
func (d *pulseaudioDevice) Close() error {
	if d.pa != nil {
		return d.pa.Close()
	}

	return nil
}

func init() {
	Map[pulseaudioName] = deviceDetails{
		create: newPulseAudioDevice,
		Kind:   deviceCommon.KindSoundCard,
	}
}
