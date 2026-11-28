package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"ps5-manager/internal/presence"
)

func TestObservePresenceRecordsConsoleRequests(t *testing.T) {
	cases := []struct {
		name   string
		ua     string
		path   string
		remote string
		want   bool
	}{
		{"NASdrive 的请求", "PS5React/0.1", "/api/overdrive/manifest", "10.10.10.42:5555", true},
		{"不带 UA 的下载请求", "", "/download/7", "10.10.10.42:5555", true},
		{"浏览器看清单不算主机", "Mozilla/5.0 (Macintosh)", "/api/overdrive/manifest", "10.10.10.9:5555", false},
		{"浏览器看管理页不算主机", "Mozilla/5.0 (Macintosh)", "/api/v1/games", "10.10.10.9:5555", false},
		{"回环地址不算主机", "PS5React/0.1", "/api/overdrive/ping", "127.0.0.1:5555", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := presence.New(time.Minute)
			handler := ObservePresence(reg, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))

			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.RemoteAddr = tc.remote
			if tc.ua != "" {
				req.Header.Set("User-Agent", tc.ua)
			}
			handler.ServeHTTP(httptest.NewRecorder(), req)

			got := len(reg.List()) > 0
			if got != tc.want {
				t.Fatalf("记录结果 = %v，期望 %v（表里: %v）", got, tc.want, reg.List())
			}
		})
	}
}

func TestObservePresenceKeepsServing(t *testing.T) {
	// 中间件不能让请求失败，否则整个服务就废了。
	reg := presence.New(time.Minute)
	called := false
	handler := ObservePresence(reg, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusTeapot)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/overdrive/ping", nil)
	req.RemoteAddr = "10.10.10.42:5555"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if !called {
		t.Fatal("下游 handler 没被调用")
	}
	if rec.Code != http.StatusTeapot {
		t.Fatalf("状态码被改成了 %d", rec.Code)
	}
}

func TestClientIP(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.10.10.42:5555"
	if got := clientIP(req); got != "10.10.10.42" {
		t.Fatalf("clientIP = %q", got)
	}

	// 没有端口时也要能用（测试里手搓的请求常见）。
	req.RemoteAddr = "10.10.10.42"
	if got := clientIP(req); got != "10.10.10.42" {
		t.Fatalf("clientIP = %q", got)
	}

	req.RemoteAddr = "垃圾地址"
	if got := clientIP(req); got != "" {
		t.Fatalf("非法地址应返回空，实际 %q", got)
	}
}
