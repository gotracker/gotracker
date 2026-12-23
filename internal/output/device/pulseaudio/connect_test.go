//go:build linux || pulseaudio

package pulseaudio

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jfreymuth/pulse"
	"github.com/jfreymuth/pulse/proto"
)

func TestServerAddress(t *testing.T) {
	for server, want := range map[string][2]string{
		"unix:/mnt/wslg/PulseServer": {"unix", "/mnt/wslg/PulseServer"},
		"/run/user/1/pulse/native":   {"unix", "/run/user/1/pulse/native"},
		"{local}unix:/pulse":         {"unix", "/pulse"},
		"{other}unix:/pulse":         {},
		"{broken":                    {},
		"tcp4:127.0.0.1:4156":        {"tcp4", "127.0.0.1:4156"},
		"tcp6:[::1]:4156":            {"tcp6", "[::1]:4156"},
		"desktop":                    {"tcp", "desktop:4713"},
		"tcp:desktop":                {"tcp", "desktop:4713"},
		"desktop:1234":               {"tcp", "desktop:1234"},
	} {
		network, address := serverAddress(server, "local")
		if network != want[0] || address != want[1] {
			t.Errorf("%q: got %s %s, want %v",
				server,
				network,
				address,
				want)
		}
	}
}

func readPacket(t *testing.T, server net.Conn, index uint32) []byte {
	t.Helper()
	var header [20]byte
	if _, err := io.ReadFull(server, header[:]); err != nil {
		t.Fatal(err)
	}

	if got := binary.BigEndian.Uint32(header[4:]); got != index {
		t.Fatalf("packet for index %d, want %d",
			got,
			index)
	}

	msg := make([]byte, binary.BigEndian.Uint32(header[:]))
	if _, err := io.ReadFull(server, msg); err != nil {
		t.Fatal(err)
	}

	return msg
}

func TestHandshakeDeadline(t *testing.T) {
	for _, silent := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			conn, server := net.Pipe()
			defer conn.Close()
			defer server.Close()
			start := time.Now()
			result := make(chan error, 1)
			go func() {
				result <- handshake(new(proto.Client), conn, "Music", make([]byte, 256))
			}()
			for _, op := range []uint32{proto.OpAuth, proto.OpSetClientName} {
				order := binary.BigEndian
				msg := readPacket(t, server, proto.Undefined)
				if got := order.Uint32(msg[1:]); got != op {
					t.Fatalf("got command %d, want %d",
						got,
						op)
				}

				if silent {
					err := <-result
					if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "authenticate") || time.Since(start) != 5*time.Second {
						t.Fatalf("silent server: %v after %v",
							err,
							time.Since(start))
					}

					return
				}

				time.Sleep(1200 * time.Millisecond)
				var header [20]byte
				order.PutUint32(header[:], 15)
				order.PutUint32(header[4:], proto.Undefined)
				order.PutUint32(msg[1:], proto.OpReply)
				reply := order.AppendUint32(append(msg[:10], 'L'), 13)
				if _, err := server.Write(append(header[:], reply...)); err != nil {
					t.Fatal(err)
				}
			}

			if err := <-result; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestStreamRefillsAndDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, server := net.Pipe()
		defer server.Close()
		out := &stream{conn: conn, ready: make(chan struct{}, 1), done: make(chan struct{})}
		client := Client{pc: out, index: 3, done: out.done, ch: make(chan []byte), copied: make(chan struct{})}
		out.playback = &client
		out.Callback = out.notify
		out.Open(out)
		defer client.Close()
		out.notify(&proto.Request{StreamIndex: client.index, Length: 4})
		out.notify(&proto.Request{StreamIndex: client.index, Length: 8})
		go out.run(make([]byte, 16))
		if err := client.Output(t.Context(), []byte("abcdefghijkl")); err != nil {
			t.Fatal(err)
		}

		if got := string(readPacket(t, server, client.index)); got != "abcdefghijkl" {
			t.Fatalf("combined refill sent %q",
				got)
		}

		result := make(chan error, 1)
		go func() { result <- client.Output(t.Context(), []byte("more")) }()
		synctest.Wait()
		server.Close()
		if err := <-result; err != pulse.ErrConnectionClosed {
			t.Fatalf("output on disconnect: %v",
				err)
		}

		if _, err := client.Read(make([]byte, 4)); err != pulse.ErrConnectionClosed {
			t.Fatalf("refill on disconnect: %v",
				err)
		}
	})
}
