//go:build linux || pulseaudio

package pulseaudio

import (
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jfreymuth/pulse/proto"
)

type stream struct {
	proto.Client
	conn      net.Conn
	requested atomic.Int64
	ready     chan struct{}
	done      chan struct{}
	stop      sync.Once
}

func (out *stream) start(pa *Client, rate int, format byte) error {
	target := uint32(rate / 10 * pa.frameBytes)
	volumes := make(proto.ChannelVolumes, len(pa.chmap))
	for channel := range volumes {
		volumes[channel] = proto.VolumeNorm
	}

	request := proto.CreatePlaybackStream{
		SampleSpec:            proto.SampleSpec{Format: format, Channels: byte(len(pa.chmap)), Rate: uint32(rate)},
		ChannelMap:            pa.chmap,
		ChannelVolumes:        volumes,
		SinkIndex:             proto.Undefined,
		BufferTargetLength:    target,
		BufferMaxLength:       2 * target,
		BufferPrebufferLength: proto.Undefined,
		BufferMinimumRequest:  proto.Undefined,
		AdjustLatency:         true,
		Corked:                true,
	}

	var reply proto.CreatePlaybackStreamReply
	if err := out.Request(&request, &reply); err != nil {
		return fmt.Errorf("create playback stream: %w",
			err)
	}

	if reply.BufferTargetLength == 0 || reply.BufferTargetLength > reply.BufferMaxLength || reply.BufferTargetLength > 64<<20 {
		return fmt.Errorf("invalid playback buffer size %d",
			reply.BufferTargetLength)
	}

	pa.index = reply.StreamIndex
	buffer := make([]byte, reply.BufferTargetLength)
	if format == proto.FormatUint8 {
		for index := range buffer {
			buffer[index] = 128
		}
	}

	if err := out.Send(pa.index, buffer); err != nil {
		return fmt.Errorf("prime playback stream: %w",
			err)
	}

	pa.primed = len(buffer) / pa.frameBytes
	pa.submitted = int64(len(buffer))
	if err := out.Request(&proto.CorkPlaybackStream{StreamIndex: pa.index}, nil); err != nil {
		return fmt.Errorf("start playback stream: %w",
			err)
	}

	go out.run(pa, buffer)
	return nil
}

func (out *stream) notify(event any) {
	switch event := event.(type) {
	case *proto.Request:
		out.requested.Add(int64(event.Length))
		select {
		case out.ready <- struct{}{}:
		default:
		}

	case *proto.PlaybackStreamKilled:
		out.Close()
	}
}

func (out *stream) run(pa *Client, buffer []byte) {
	for {
		select {
		case <-out.done:
			return
		case <-out.ready:
		}

		pending := out.requested.Swap(0)
		for pending > 0 {
			count, err := pa.Read(buffer[:min(pending, int64(len(buffer)))])
			if err != nil {
				return
			}

			if err := out.Send(pa.index, buffer[:count]); err != nil {
				out.Close()
				return
			}

			pending += out.requested.Swap(0) - int64(count)
		}
	}
}

func (out *stream) Read(data []byte) (int, error) {
	count, err := out.conn.Read(data)
	if err != nil {
		out.Close()
	}

	return count, err
}

func (out *stream) Write(data []byte) (int, error) {
	out.conn.SetWriteDeadline(time.Now().Add(requestTimeout))
	count, err := out.conn.Write(data)
	if err != nil {
		out.Close()
	}

	return count, err
}

func (out *stream) Close() {
	out.stop.Do(func() {
		close(out.done)
		out.conn.Close()
	})
}
