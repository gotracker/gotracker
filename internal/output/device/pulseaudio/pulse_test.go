//go:build linux || pulseaudio

package pulseaudio

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/jfreymuth/pulse"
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
		t.Fatalf("initial read: %d, %v", count, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	clear(data)
	go func() { done <- client.Output(ctx, nil) }()
	if count, err := client.Read(dst[4:]); count != 2 || err != nil || !bytes.Equal(dst[:6], []byte{1, 2, 3, 4, 5, 6}) {
		t.Fatalf("tail: %v (%d, %v)", dst, count, err)
	}
	select {
	case <-done:
		t.Fatal("drain acknowledged before the final read was submitted")
	default:
	}
	go func() {
		<-done
		close(client.ch)
	}()
	if count, err := client.Read(dst[:]); count != 0 || err != pulse.EndOfData {
		t.Fatalf("end: %d, %v", count, err)
	}
}

func TestCancelOutput(t *testing.T) {
	client := Client{ch: make(chan []byte), check: time.NewTicker(time.Hour)}
	defer client.check.Stop()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := client.Output(ctx, []byte{1}); err != context.Canceled {
		t.Fatalf("output after cancellation: %v", err)
	}
}
