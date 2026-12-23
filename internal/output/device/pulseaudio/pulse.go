//go:build linux || pulseaudio
// +build linux pulseaudio

package pulseaudio

import (
	"bytes"
	"context"
	"fmt"
	"sync/atomic"

	"github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/jfreymuth/pulse"
	"github.com/jfreymuth/pulse/proto"
)

type connection interface {
	Request(proto.RequestArgs, proto.Reply) error
	Close()
}

type Client struct {
	pc                 connection
	chmap              proto.ChannelMap
	index              uint32
	ch                 chan []byte
	copied             chan struct{}
	done               <-chan struct{}
	r                  bytes.Buffer
	frameBytes, primed int
	submitted          int64
	queue              atomic.Pointer[common.FrameQueue]
}

func speakerMap(channels int) proto.ChannelMap {
	switch channels {
	case 1:
		return proto.ChannelMap{proto.ChannelMono}
	case 2:
		return proto.ChannelMap{proto.ChannelLeft, proto.ChannelRight}
	case 4:
		return proto.ChannelMap{proto.ChannelFrontLeft, proto.ChannelFrontRight, proto.ChannelRearLeft, proto.ChannelRearRight}
	case 6, 8:
		return proto.ChannelMap{
			proto.ChannelFrontLeft, proto.ChannelFrontRight, proto.ChannelFrontCenter, proto.ChannelLFE,
			proto.ChannelRearLeft, proto.ChannelRearRight, proto.ChannelLeftSide, proto.ChannelRightSide,
		}[:channels]
	}

	return nil
}

func New(appName string, sampleRate int, channels int, bitsPerSample int) (*Client, error) {
	pa := Client{
		chmap:      speakerMap(channels),
		frameBytes: channels * bitsPerSample / 8,
	}

	if pa.chmap == nil {
		return nil, fmt.Errorf("unsupported PulseAudio channel count %d",
			channels)
	}

	var format byte
	switch bitsPerSample {
	case 8:
		format = proto.FormatUint8
	case 16:
		format = proto.FormatInt16LE
	default:
		return nil, fmt.Errorf("unsupported PulseAudio sample size %d",
			bitsPerSample)
	}

	out, err := connect(appName)
	if err != nil {
		return nil, fmt.Errorf("PulseAudio: connect to server: %w",
			err)
	}

	pa.pc = out
	pa.done = out.done
	pa.ch = make(chan []byte)
	pa.copied = make(chan struct{})
	if err := out.start(&pa, sampleRate, format); err != nil {
		out.Close()
		return nil, fmt.Errorf("PulseAudio: %w",
			err)
	}

	return &pa, nil
}

func (pa *Client) TrackPlayback(queue *common.FrameQueue) {
	queue.Append(nil, pa.primed)
	pa.queue.Store(queue)
}

func (pa *Client) Output(ctx context.Context, data []byte) error {
	if len(data) == 0 {
		return ctx.Err()
	}

	return pa.send(ctx, data)
}

func (pa *Client) send(ctx context.Context, data []byte) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-pa.done:
		return pulse.ErrConnectionClosed
	case pa.ch <- data:
		<-pa.copied
		return nil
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
	err := pa.pc.Request(&proto.DrainPlaybackStream{StreamIndex: pa.index}, nil)
	if !stop() {
		<-closed
		pa.pc = nil
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}

	if err != nil {
		return fmt.Errorf("PulseAudio: drain playback stream: %w",
			err)
	}

	return nil
}

func (pa *Client) Read(p []byte) (int, error) {
	if queue := pa.queue.Load(); queue != nil {
		buffered := max(0, pa.primed*pa.frameBytes-len(p))
		queue.Advance((pa.submitted - int64(buffered)) / int64(pa.frameBytes))
	}

	for pa.r.Len() == 0 {
		select {
		case <-pa.done:
			return 0, pulse.ErrConnectionClosed
		case buf, ok := <-pa.ch:
			if !ok {
				return 0, pulse.EndOfData
			}

			pa.r.Write(buf)
			pa.copied <- struct{}{}
			if buf == nil {
				return 0, pulse.EndOfData
			}
		}
	}

	count, err := pa.r.Read(p)
	pa.submitted += int64(count)
	return count, err
}

func (pa *Client) Close() error {
	pa.queue.Store(nil)
	close(pa.ch)
	if pa.pc != nil {
		pa.pc.Close()
	}

	return nil
}
