package wsclient

import (
	"bufio"
	"context"
	"net"
	"testing"
	"time"
)

func TestCallerCanExtendQuietWebSocketRead(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	client := &Conn{Conn: a, in: bufio.NewReader(a)}
	go func() { time.Sleep(100 * time.Millisecond); _, _ = b.Write([]byte{0x81, 5, 'h', 'e', 'l', 'l', 'o'}) }()
	data, err := client.ReadWithIdleTimeout(context.Background(), 300*time.Millisecond)
	if err != nil || string(data) != "hello" {
		t.Fatalf("quiet WebSocket disconnected: %q %v", data, err)
	}
}

func TestQuietWebSocketStillHasFiniteDeadline(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	client := &Conn{Conn: a, in: bufio.NewReader(a)}
	started := time.Now()
	_, err := client.ReadWithIdleTimeout(context.Background(), 40*time.Millisecond)
	if err == nil || time.Since(started) > time.Second {
		t.Fatalf("missing idle deadline: %v", err)
	}
}
