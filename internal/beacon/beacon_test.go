package beacon

import (
	"context"
	"encoding/json"
	"net"
	"strconv"
	"testing"
	"time"
)

// roundTrip 起一个应答器，发一条探测，返回解析后的应答。
func roundTrip(t *testing.T, probe string) (Reply, error) {
	t.Helper()

	srv, err := New(0, 8280, "nas-test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go srv.Serve(ctx)

	conn, err := net.Dial("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(srv.Port())))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	if _, err := conn.Write([]byte(probe)); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 2048)
	n, err := conn.Read(buf)
	if err != nil {
		return Reply{}, err
	}
	var reply Reply
	if err := json.Unmarshal(buf[:n], &reply); err != nil {
		t.Fatalf("unmarshal %q: %v", buf[:n], err)
	}
	return reply, nil
}

func TestRespondsToOverdriveProbe(t *testing.T) {
	reply, err := roundTrip(t, ProbePrefix)
	if err != nil {
		t.Fatalf("no reply: %v", err)
	}
	if reply.Service != "ps5-manager" {
		t.Fatalf("service = %q", reply.Service)
	}
	if reply.HTTPPort != 8280 {
		t.Fatalf("http_port = %d", reply.HTTPPort)
	}
	if reply.Name != "nas-test" {
		t.Fatalf("name = %q", reply.Name)
	}
	if reply.ManifestPath != ManifestPath {
		t.Fatalf("manifest_path = %q", reply.ManifestPath)
	}
}

// 手写探测（大小写随意）也应答，方便调试工具验证。
func TestRespondsToLooseProbe(t *testing.T) {
	if _, err := roundTrip(t, "hello PS5-Manager?"); err != nil {
		t.Fatalf("no reply: %v", err)
	}
}

// 无关报文必须保持沉默，避免在局域网里对任何广播都回包。
func TestIgnoresUnrelatedPacket(t *testing.T) {
	srv, err := New(0, 8280, "nas-test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go srv.Serve(ctx)

	conn, err := net.Dial("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(srv.Port())))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	if _, err := conn.Write([]byte("some other broadcast")); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	buf := make([]byte, 256)
	if n, err := conn.Read(buf); err == nil {
		t.Fatalf("unexpected reply: %q", buf[:n])
	}
}

func TestInvalidHTTPPort(t *testing.T) {
	if _, err := New(0, 0, "x"); err == nil {
		t.Fatal("expected error for port 0")
	}
}
