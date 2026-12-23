//go:build linux || pulseaudio

package pulseaudio

import (
	"bytes"
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/jfreymuth/pulse"
	"github.com/jfreymuth/pulse/proto"
)

func TestSpeakerMap(t *testing.T) {
	for channels, want := range map[int][]byte{1: {0}, 2: {1, 2}, 4: {1, 2, 5, 6}, 6: {1, 2, 3, 7, 5, 6}, 8: {1, 2, 3, 7, 5, 6, 10, 11}} {
		got := speakerMap(channels)
		if len(got) != channels {
			t.Fatalf("missing speaker map: %d",
				channels)
		}

		for lane := range want {
			if byte(got[lane]) != want[lane] {
				t.Fatalf("unexpected channel order for %d speakers: %v",
					channels,
					got)
			}
		}
	}
}

func TestOutputOwnership(t *testing.T) {
	client := Client{ch: make(chan []byte), copied: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	data := []byte{1, 2, 3, 4, 5, 6}
	done := make(chan error, 1)
	go func() { done <- client.Output(ctx, data) }()
	var dst [8]byte
	if count, err := client.Read(dst[:4]); count != 4 || err != nil {
		t.Fatalf("initial read: %d, %v",
			count,
			err)
	}

	if err := <-done; err != nil {
		t.Fatal(err)
	}

	clear(data)
	go func() { done <- client.send(ctx, nil) }()
	if count, err := client.Read(dst[4:]); count != 2 || err != nil || !bytes.Equal(dst[:6], []byte{1, 2, 3, 4, 5, 6}) {
		t.Fatalf("tail: %v (%d, %v)",
			dst,
			count,
			err)
	}

	select {
	case <-done:
		t.Fatal("drain acknowledged before the final read was submitted")
	default:
	}

	if count, err := client.Read(dst[:]); count != 0 || err != pulse.EndOfData {
		t.Fatalf("end: %d, %v",
			count,
			err)
	}

	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type testServer struct {
	request proto.RequestArgs
	reply   chan error
}

func (server *testServer) Close() {
	if server.reply != nil {
		close(server.reply)
	}
}

func (server *testServer) Request(req proto.RequestArgs, _ proto.Reply) error {
	server.request = req
	return <-server.reply
}

func TestPlaybackRefills(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, server := net.Pipe()
		defer server.Close()
		out := &stream{conn: conn, ready: make(chan struct{}, 1), done: make(chan struct{})}
		client := Client{
			pc:         out,
			done:       out.done,
			ch:         make(chan []byte),
			copied:     make(chan struct{}),
			frameBytes: 4,
			primed:     4,
		}

		out.playback = &client
		out.submitted.Store(16)
		out.Open(out)
		defer client.Close()
		var queue common.FrameQueue
		client.TrackPlayback(&queue)
		var queued atomic.Int64
		writeRow := func(pcm string) {
			t.Helper()
			frames := len(pcm) / client.frameBytes
			queued.Add(int64(frames))
			queue.Append(&queued, frames)
			if err := client.Output(t.Context(), []byte(pcm)); err != nil {
				t.Fatal(err)
			}
		}

		checkPacket := func(want string, frames int64) {
			t.Helper()
			got := string(readPacket(t, server, client.index))
			synctest.Wait()
			if got != want || queued.Load() != frames {
				t.Fatalf("packet %q, queued %d; want %q, queued %d",
					got,
					queued.Load(),
					want,
					frames)
			}
		}

		out.notify(&proto.Request{Length: 16})
		out.notify(&proto.Request{Length: 8})
		go out.run(make([]byte, 16))
		writeRow("abcdefghijklmnopqrstuvwx")
		checkPacket("abcdefghijklmnop", 6)
		checkPacket("qrstuvwx", 6)

		out.notify(&proto.Request{Length: 16})
		synctest.Wait()
		if queued.Load() != 2 {
			t.Fatalf("four-frame refill: queued %d, want 2",
				queued.Load())
		}

		writeRow("12345678")
		checkPacket("12345678", 4)
		writeRow("ABCDEFGH")
		checkPacket("ABCDEFGH", 6)

		out.notify(&proto.Request{Length: 24})
		synctest.Wait()
		out.notify(&proto.Request{Length: 8})
		writeRow("abcdefghijklmnopqrstuvwx12345678")
		checkPacket("abcdefghijklmnop", 8)
		checkPacket("qrstuvwx12345678", 8)
	})
}

func TestDrainMarkerEndsRead(t *testing.T) {
	for _, want := range []error{nil, context.DeadlineExceeded} {
		synctest.Test(t, func(t *testing.T) {
			server := &testServer{reply: make(chan error)}
			client := Client{
				pc:     server,
				index:  42,
				ch:     make(chan []byte),
				copied: make(chan struct{}),
			}

			defer client.Close()
			var readErr error
			go func() {
				var dst [4]byte
				_, readErr = client.Read(dst[:])
			}()
			if err := client.Output(t.Context(), nil); err != nil {
				t.Fatalf("empty PCM: %v",
					err)
			}

			drained := make(chan error, 1)
			go func() { drained <- client.Drain(t.Context()) }()
			synctest.Wait()
			if readErr != pulse.EndOfData {
				t.Fatalf("reader did not finish before the drain reply: %v",
					readErr)
			}

			req, ok := server.request.(*proto.DrainPlaybackStream)
			if !ok || req.StreamIndex != client.index {
				t.Fatalf("unexpected drain request: %#v",
					server.request)
			}

			select {
			case err := <-drained:
				t.Fatalf("drain returned before the server replied: %v",
					err)
			default:
			}
			server.reply <- want
			if err := <-drained; !errors.Is(err, want) {
				t.Fatalf("drain returned %v, want %v",
					err,
					want)
			}
		})
	}
}

func TestCancelPendingDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := &testServer{reply: make(chan error)}
		client := Client{
			pc:     server,
			ch:     make(chan []byte),
			copied: make(chan struct{}),
		}

		defer client.Close()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		drained := make(chan error, 1)
		go func() {
			drained <- client.Drain(ctx)
		}()
		var dst [4]byte
		if _, err := client.Read(dst[:]); err != pulse.EndOfData {
			t.Fatalf("drain marker: %v",
				err)
		}

		synctest.Wait()
		if server.request == nil {
			t.Fatal("drain request not issued")
		}

		cancel()
		synctest.Wait()
		select {
		case err := <-drained:
			if err != context.Canceled {
				t.Fatalf("drain after cancellation: %v",
					err)
			}
		default:
			t.Fatal("drain still waiting for a reply after cancellation")
		}

		select {
		case <-server.reply:
		default:
			t.Fatal("pending drain request was not interrupted")
		}
	})
}

func TestCancelOutput(t *testing.T) {
	client := Client{ch: make(chan []byte)}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := client.Output(ctx, []byte{1}); err != context.Canceled {
		t.Fatalf("output after cancellation: %v",
			err)
	}

	if err := client.Drain(ctx); err != context.Canceled {
		t.Fatalf("drain after cancellation: %v",
			err)
	}
}
