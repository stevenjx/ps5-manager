// Package beacon 让局域网里的 Overdrive 无需知道 NAS 地址就能找到 ps5-manager。
//
// 工作原理：
//   - Overdrive 向 255.255.255.255:48620 发一条 UDP 探测（内容含 "ps5-manager"）
//   - 本服务收到后把自身信息（HTTP 端口、名称、清单路径）以 JSON 原路回给发送方
//   - Overdrive 再用 HTTP 调 /api/overdrive/ping 校验，确认是真正的 ps5-manager
//
// 只做应答，不主动广播，因此不会在 NAS 上产生持续的多余流量；
// 关掉它不影响任何既有功能，Overdrive 会退回到缓存的上次地址。
package beacon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// DefaultPort Overdrive 约定的发现端口，可用环境变量 DISCOVERY_PORT 覆盖。
	DefaultPort = 48620
	// ProbePrefix Overdrive 发出的探测内容；只要报文里含 "ps5-manager" 或 "overdrive" 就应答。
	ProbePrefix = "OVERDRIVE/2 DISCOVER ps5-manager"
	// ManifestPath 清单接口，随应答一起下发，客户端不必写死。
	ManifestPath = "/api/overdrive/manifest"
	// APIVersion 与 internal/server/overdrive.go 的 overdriveAPIVersion 保持一致。
	APIVersion = 2
	// serviceName 应答里的服务标识，客户端据此判断是不是同类服务。
	serviceName = "ps5-manager"
)

// Reply 应答体。字段名与 Overdrive 端 app/nas/discovery.js 的解析一一对应。
type Reply struct {
	Service      string   `json:"service"`
	Version      int      `json:"version"`
	API          int      `json:"api"`
	Name         string   `json:"name"`
	HTTPPort     int      `json:"http_port"`
	ManifestPath string   `json:"manifest_path"`
	Platforms    []string `json:"platforms"`
	Time         string   `json:"time"`
}

// Server 一个 UDP 应答器。New 时即完成端口绑定，端口被占用会立刻返回错误。
type Server struct {
	conn    *net.UDPConn
	payload []byte
	// onProbe 收到探测时回调，用来记录「这台主机在找我们」。
	// 用 atomic.Pointer 而不是普通字段：Serve 在别的协程里读，
	// 而含锁的结构体一旦被整体赋值就会换掉锁本身（见项目里的并发教训）。
	onProbe atomic.Pointer[func(net.IP)]
}

// New 绑定 port 并准备好应答内容。port 传 0 表示由系统分配（测试用）。
func New(port, httpPort int, name string) (*Server, error) {
	if httpPort <= 0 || httpPort > 65535 {
		return nil, fmt.Errorf("beacon: invalid http port %d", httpPort)
	}
	if port < 0 || port > 65535 {
		return nil, fmt.Errorf("beacon: invalid discovery port %d", port)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "ps5-manager"
	}

	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: port})
	if err != nil {
		return nil, fmt.Errorf("beacon: listen udp :%d: %w", port, err)
	}

	body, err := json.Marshal(Reply{
		Service:      serviceName,
		Version:      APIVersion,
		API:          APIVersion,
		Name:         name,
		HTTPPort:     httpPort,
		ManifestPath: ManifestPath,
		Platforms:    []string{"PS5", "PS4"},
		Time:         time.Now().Format(time.RFC3339),
	})
	if err != nil {
		conn.Close()
		return nil, err
	}

	return &Server{conn: conn, payload: body}, nil
}

// Port 实际监听的端口（New 传 0 时由系统分配）。
func (s *Server) Port() int {
	if s == nil || s.conn == nil {
		return 0
	}
	if addr, ok := s.conn.LocalAddr().(*net.UDPAddr); ok {
		return addr.Port
	}
	return 0
}

// Close 关闭套接字，Serve 会随之返回。
func (s *Server) Close() error {
	if s == nil || s.conn == nil {
		return nil
	}
	return s.conn.Close()
}

// SetProbeHook 注册探测回调：每次收到匹配的探测包时，把发送方地址交给 fn。
//
// 主机不会在局域网监听端口，它主动发广播的这一刻是唯一能白拿到它 IP 的机会。
// fn 在 Serve 的读循环里同步执行，必须立即返回。
func (s *Server) SetProbeHook(fn func(net.IP)) {
	if s == nil || fn == nil {
		return
	}
	s.onProbe.Store(&fn)
}

// Serve 持续应答直到 ctx 结束或套接字被关闭。
//
// 读超时只用于周期性检查 ctx，不影响应答实时性（探测包到来会立刻唤醒 ReadFromUDP）。
func (s *Server) Serve(ctx context.Context) error {
	if s == nil || s.conn == nil {
		return errors.New("beacon: server not initialized")
	}
	go func() {
		<-ctx.Done()
		s.conn.Close()
	}()

	buf := make([]byte, 2048)
	for {
		_ = s.conn.SetReadDeadline(time.Now().Add(time.Second))
		n, from, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				continue
			}
			log.Printf("[Beacon] 读取失败: %v", err)
			continue
		}
		if !matches(buf[:n]) {
			continue
		}
		if hook := s.onProbe.Load(); hook != nil {
			(*hook)(from.IP)
		}
		if _, err := s.conn.WriteToUDP(s.payload, from); err != nil {
			log.Printf("[Beacon] 应答 %s 失败: %v", from, err)
		}
	}
}

// matches 判断一条探测是否在找本服务。
//
// 宽松匹配：报文里出现 ps5-manager 或 overdrive 即可应答。
// 前者兼容 Overdrive 的固定探测串，后者让 "OVERDRIVE/2 DISCOVER" 这类
// 不带服务名的探测也能找到本机；同时方便用 nc / 手机调试工具手写内容测试。
func matches(packet []byte) bool {
	text := strings.ToLower(string(packet))
	return strings.Contains(text, serviceName) || strings.Contains(text, "overdrive")
}
