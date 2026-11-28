package server

import (
	"net"
	"net/http"
	"strings"

	"ps5-manager/internal/presence"
)

// consoleUAPrefix ps5-react 的 HTTP 客户端固定带这个 UA（见 native/shared/network.cpp）。
const consoleUAPrefix = "ps5react/"

// ObservePresence 把「谁在访问本服务」记进在线主机表。
//
// 只认两类请求，避免把浏览器也当成主机：
//   - UA 以 PS5React/ 开头：NASdrive 自己发的
//   - 路径是 /api/overdrive/* 或 /download/*，且 UA 不像浏览器：
//     给别的客户端（curl、自写脚本）留的后路
func ObservePresence(reg *presence.Registry, next http.Handler) http.Handler {
	if reg == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ip := clientIP(r); ip != "" && isConsoleRequest(r) {
			reg.Observe(ip, r.UserAgent(), "http")
		}
		next.ServeHTTP(w, r)
	})
}

// isConsoleRequest 判断这条请求是不是主机端客户端发来的。
func isConsoleRequest(r *http.Request) bool {
	ua := strings.ToLower(r.UserAgent())
	if strings.HasPrefix(ua, consoleUAPrefix) {
		return true
	}
	if strings.Contains(ua, "mozilla") {
		return false
	}
	path := r.URL.Path
	return strings.HasPrefix(path, "/api/overdrive/") || strings.HasPrefix(path, "/download/")
}

// clientIP 取对端地址里的 IP 部分。
//
// 不读 X-Forwarded-For：本服务直接暴露在局域网里，没有可信反代，
// 头里的值谁都能伪造，用它等于把「在线设备」交给客户端自己填。
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		// 某些测试构造的请求只有 IP，没有端口。
		host = r.RemoteAddr
	}
	host = strings.TrimSpace(host)
	if host == "" || net.ParseIP(host) == nil {
		return ""
	}
	return host
}
