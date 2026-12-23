//go:build linux || pulseaudio

package pulseaudio

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jfreymuth/pulse/proto"
)

const requestTimeout = 5 * time.Second

func serverAddress(server, hostname string) (string, string) {
	if strings.HasPrefix(server, "{") {
		host, address, ok := strings.Cut(server[1:], "}")
		if !ok || host != hostname {
			return "", ""
		}

		server = address
	}

	if strings.HasPrefix(server, "/") {
		return "unix", server
	}

	if path, ok := strings.CutPrefix(server, "unix:"); ok {
		return "unix", path
	}

	network := "tcp"
	switch prefix, address, _ := strings.Cut(server, ":"); prefix {
	case "tcp", "tcp4", "tcp6":
		network, server = prefix, address
	}

	if server != "" && !strings.Contains(server, ":") {
		server = net.JoinHostPort(server, "4713")
	}

	return network, server
}

func dialServer(network, address string, timeout time.Duration) (net.Conn, error) {
	dialer := net.Dialer{Deadline: time.Now().Add(timeout)}
	delay := 10 * time.Millisecond
	for {
		conn, err := dialer.Dial(network, address)
		if network != "unix" || !errors.Is(err, syscall.EAGAIN) {
			return conn, err
		}

		time.Sleep(min(delay, time.Until(dialer.Deadline)))
		if !time.Now().Before(dialer.Deadline) {
			return nil, fmt.Errorf("socket still busy after %s: %w",
				timeout,
				err)
		}

		delay = min(2*delay, 250*time.Millisecond)
	}
}

func connect(appName string, pa *Client) (*stream, error) {
	hostname, err := os.Hostname()
	if err != nil {
		return nil, err
	}

	servers, explicit := os.LookupEnv("PULSE_SERVER")
	if !explicit {
		switch runtime.GOOS {
		case "linux", "dragonfly", "freebsd", "netbsd", "openbsd":
			servers = "unix:" + filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "pulse", "native")
		case "darwin":
			servers = "unix:" + filepath.Join(os.Getenv("HOME"), ".config", "pulse", hostname+"-runtime", "native")
		}
	}

	path, explicit := os.LookupEnv("PULSE_COOKIE")
	if !explicit {
		path = filepath.Join(os.Getenv("HOME"), ".config", "pulse", "cookie")
	}

	cookie, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		cookie = make([]byte, 256)
	} else if err != nil {
		return nil, err
	}

	lastErr := errors.New("no valid server")
	for _, server := range strings.Fields(servers) {
		network, address := serverAddress(server, hostname)
		if address == "" {
			continue
		}

		conn, err := dialServer(network, address, requestTimeout)
		if err != nil {
			lastErr = err
			continue
		}

		out := &stream{conn: conn, playback: pa, ready: make(chan struct{}, 1), done: make(chan struct{})}
		out.Callback = out.notify
		if err := handshake(&out.Client, out, appName, cookie); err != nil {
			out.Close()
			lastErr = fmt.Errorf("%s: %w",
				address,
				err)
			continue
		}

		return out, nil
	}

	return nil, lastErr
}

func handshake(client *proto.Client, conn io.ReadWriter, appName string, cookie []byte) error {
	client.SetTimeout(requestTimeout)
	client.Open(conn)
	var auth proto.AuthReply
	if err := client.Request(&proto.Auth{Version: client.Version(), Cookie: cookie}, &auth); err != nil {
		return fmt.Errorf("authenticate: %w",
			err)
	}

	client.SetVersion(auth.Version)
	props := proto.PropList{
		"application.name":           proto.PropListString(appName),
		"application.icon_name":      proto.PropListString("audio-x-generic"),
		"application.process.id":     proto.PropListString(strconv.Itoa(os.Getpid())),
		"application.process.binary": proto.PropListString(os.Args[0]),
		"window.x11.display":         proto.PropListString(os.Getenv("DISPLAY")),
		"media.name":                 proto.PropListString("go audio"),
	}

	if err := client.Request(&proto.SetClientName{Props: props}, &proto.SetClientNameReply{}); err != nil {
		return fmt.Errorf("set client name: %w",
			err)
	}

	return nil
}
