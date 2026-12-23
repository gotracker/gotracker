//go:build linux || pulseaudio

package pulseaudio

import (
	"bytes"
	"context"
	"testing"
	"testing/synctest"
	"time"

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
	client := Client{ch: make(chan []byte), copied: make(chan struct{}), check: time.NewTicker(time.Hour)}
	defer client.check.Stop()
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

func (*testServer) Running() bool       { return true }
func (*testServer) StreamIndex() uint32 { return 42 }

func (server *testServer) Close() {
	if server.reply != nil {
		close(server.reply)
	}
}

func (server *testServer) RawRequest(req proto.RequestArgs, _ proto.Reply) error {
	server.request = req
	return <-server.reply
}

func TestDrainMarkerEndsRead(t *testing.T) {
	for _, want := range []error{nil, context.DeadlineExceeded} {
		synctest.Test(t, func(t *testing.T) {
			server := &testServer{reply: make(chan error)}
			client := Client{
				pc:     server,
				strm:   &testServer{},
				ch:     make(chan []byte),
				copied: make(chan struct{}),
				check:  time.NewTicker(time.Hour),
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
			if !ok || req.StreamIndex != server.StreamIndex() {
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
			if err := <-drained; err != want {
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
			strm:   &testServer{},
			ch:     make(chan []byte),
			copied: make(chan struct{}),
			check:  time.NewTicker(time.Hour),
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
	client := Client{ch: make(chan []byte), check: time.NewTicker(time.Hour)}
	defer client.check.Stop()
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
