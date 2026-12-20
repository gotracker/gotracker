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
func (*testServer) Close()              {}

func (server *testServer) RawRequest(req proto.RequestArgs, _ proto.Reply) error {
	server.request = req
	return <-server.reply
}

func TestDrainMarkerEndsRead(t *testing.T) {
	for _, want := range []error{nil, context.DeadlineExceeded} {
		synctest.Test(t, func(t *testing.T) {
			server := &testServer{reply: make(chan error)}
			defer close(server.reply)
			client := Client{
				pc:     server,
				strm:   server,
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
