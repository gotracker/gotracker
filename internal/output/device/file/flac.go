//go:build flac
// +build flac

package file

import (
	"bufio"
	"context"
	"errors"
	"os"

	"github.com/mewkiz/flac"
	"github.com/mewkiz/flac/frame"
	"github.com/mewkiz/flac/meta"

	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/playback/mixing"
)

type fileFlac struct {
	mix              mixing.Mixer
	samplesPerSecond int
	bitsPerSample    int

	f *os.File
	w *bufio.Writer
}

func newFileFlacDevice(settings deviceCommon.Settings) (File, error) {
	fd := fileFlac{
		mix: mixing.Mixer{
			Channels: settings.Channels,
		},
		samplesPerSecond: settings.SamplesPerSecond,
		bitsPerSample:    settings.BitsPerSample,
	}
	f, err := os.OpenFile(settings.Filepath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0644)
	if err != nil {
		return nil, err
	}

	if f == nil {
		return nil, errors.New("unexpected file error")
	}

	fd.f = f

	return &fd, nil
}

// Play starts the wave output device playing
func (d *fileFlac) Play(in <-chan *deviceCommon.Buffer, onWrittenCallback WrittenCallback) error {
	return d.PlayWithCtx(context.Background(), in, onWrittenCallback)
}

// PlayWithCtx starts the wave output device playing
func (d *fileFlac) PlayWithCtx(ctx context.Context, in <-chan *deviceCommon.Buffer, onWrittenCallback WrittenCallback) error {
	w := bufio.NewWriter(d.f)
	d.w = w
	// Encode FLAC stream.
	si := &meta.StreamInfo{
		BlockSizeMin:  16,
		BlockSizeMax:  65535,
		SampleRate:    uint32(d.samplesPerSecond),
		NChannels:     uint8(d.mix.Channels),
		BitsPerSample: uint8(d.bitsPerSample),
	}
	enc, err := flac.NewEncoder(w, si)
	if err != nil {
		return err
	}

	panmixer := mixing.GetPanMixer(d.mix.Channels)
	if panmixer == nil {
		return errors.New("invalid pan mixer - check channel count")
	}

	var channels frame.Channels
	switch d.mix.Channels {
	case 1:
		channels = frame.ChannelsMono
	case 2:
		channels = frame.ChannelsLR
	case 4:
		channels = frame.ChannelsLRLsRs
	}

	subframes := make([]*frame.Subframe, d.mix.Channels)
	for idx := range subframes {
		subframes[idx] = new(frame.Subframe)
	}

	for {
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), enc.Close())
		case row, ok := <-in:
			if !ok {
				return enc.Close()
			}

			metadata := row.Row
			if row.SamplesLen == 0 {
				row.Release()
				if onWrittenCallback != nil {
					onWrittenCallback(metadata)
				}

				continue
			}

			mixedData := row.Ints(panmixer.NumChannels(), d.bitsPerSample)
			for idx, subframe := range subframes {
				*subframe = frame.Subframe{
					SubHeader: frame.SubHeader{
						Pred: frame.PredVerbatim,
					},
					Samples:  mixedData[idx],
					NSamples: row.SamplesLen,
				}

				sample := subframe.Samples[0]
				constant := true
				for _, s := range subframe.Samples[1:] {
					if sample != s {
						constant = false
						break
					}
				}

				if constant {
					subframe.SubHeader.Pred = frame.PredConstant
				}
			}

			fr := &frame.Frame{
				Header: frame.Header{
					HasFixedBlockSize: false,
					BlockSize:         uint16(row.SamplesLen),
					SampleRate:        uint32(d.samplesPerSecond),
					Channels:          channels,
					BitsPerSample:     uint8(d.bitsPerSample),
				},
				Subframes: subframes,
			}
			err := enc.WriteFrame(fr)
			row.Release()
			if err != nil {
				return errors.Join(err, enc.Close())
			}

			if onWrittenCallback != nil {
				onWrittenCallback(metadata)
			}
		}
	}
}

// Close closes the wave output device
func (d *fileFlac) Close() error {
	err := d.w.Flush()
	d.w = nil
	return errors.Join(err, d.f.Close())
}

func init() {
	fileDeviceMap[".flac"] = newFileFlacDevice
}
