//go:build linux || pulseaudio
// +build linux pulseaudio

package pulseaudio

import (
	"bytes"
	"context"
	"time"

	"github.com/jfreymuth/pulse"
	"github.com/jfreymuth/pulse/proto"
)

type connection interface {
	RawRequest(proto.RequestArgs, proto.Reply) error
	Close()
}

type playbackStream interface {
	Running() bool
	StreamIndex() uint32
	Close()
}

type Client struct {
	pc     connection
	chmap  proto.ChannelMap
	strm   playbackStream
	ch     chan []byte
	copied chan struct{}
	check  *time.Ticker
	r      bytes.Buffer
}

func New(appName string, sampleRate int, channels int, bitsPerSample int) (*Client, error) {
	pa := Client{}

	switch channels {
	case 1:
		pa.chmap = append(pa.chmap, proto.ChannelMono)
	case 2:
		pa.chmap = append(pa.chmap, proto.ChannelLeft, proto.ChannelRight)
	case 4:
		pa.chmap = append(pa.chmap, proto.ChannelFrontLeft, proto.ChannelFrontRight, proto.ChannelRearLeft, proto.ChannelRearRight)
	}

	var r pulse.Reader
	switch bitsPerSample {
	case 8:
		r = pulse.NewReader(&pa, proto.FormatUint8)
	case 16:
		r = pulse.NewReader(&pa, proto.FormatInt16LE)
	}

	c, err := pulse.NewClient(pulse.ClientApplicationName(appName))
	if err != nil {
		return nil, err
	}
	pa.pc = c

	pa.ch = make(chan []byte)
	pa.copied = make(chan struct{})

	strm, err := c.NewPlayback(r,
		pulse.PlaybackSampleRate(sampleRate),
		pulse.PlaybackLatency(0.1),
		pulse.PlaybackChannels(pa.chmap))
	if err != nil {
		c.Close()
		close(pa.ch)
		return nil, err
	}

	pa.strm = strm
	// we need to prime the buffer with empty data, otherwise it'll stall out
	silence := make([]byte, strm.BufferSizeBytes())
	if bitsPerSample == 8 {
		for idx := range silence {
			silence[idx] = 128
		}
	}

	pa.r.Write(silence)
	strm.Start()
	pa.check = time.NewTicker(time.Second)

	return &pa, nil
}

func (pa *Client) Output(ctx context.Context, data []byte) error {
	if len(data) == 0 {
		return ctx.Err()
	}

	return pa.send(ctx, data)
}

func (pa *Client) send(ctx context.Context, data []byte) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-pa.check.C:
			if !pa.strm.Running() {
				return pulse.ErrConnectionClosed
			}
		case pa.ch <- data:
			<-pa.copied
			return nil
		}
	}
}

func (pa *Client) Drain(ctx context.Context) error {
	if err := pa.send(ctx, nil); err != nil {
		return err
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	closed := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		pa.pc.Close()
		close(closed)
	})
	err := pa.pc.RawRequest(&proto.DrainPlaybackStream{StreamIndex: pa.strm.StreamIndex()}, nil)
	if !stop() {
		<-closed
		pa.pc = nil
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}

	return err
}

func (pa *Client) Read(p []byte) (int, error) {
	for pa.r.Len() == 0 {
		buf, ok := <-pa.ch
		if !ok {
			return 0, pulse.EndOfData
		}

		pa.r.Write(buf)
		pa.copied <- struct{}{}
		if buf == nil {
			return 0, pulse.EndOfData
		}
	}

	return pa.r.Read(p)
}

func (pa *Client) Close() error {
	pa.check.Stop()
	close(pa.ch)
	if pa.strm != nil {
		pa.strm.Close()
	}

	if pa.pc != nil {
		pa.pc.Close()
	}

	return nil
}
