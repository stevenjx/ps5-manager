package server

import "testing"

// apply 接口会把下载到的字节落盘，所以只接受 SteamGridDB 自己的图片域名。
func TestIsSteamGridDBURL(t *testing.T) {
	cases := []struct {
		url string
		ok  bool
	}{
		{"https://cdn2.steamgriddb.com/grid/abc.png", true},
		{"https://steamgriddb.com/grid/abc.png", true},
		{"http://cdn2.steamgriddb.com/grid/abc.png", false},
		{"https://evil.com/x.png", false},
		{"https://steamgriddb.com.evil.com/x.png", false},
		{"https://127.0.0.1/x.png", false},
		{"", false},
	}
	for _, c := range cases {
		if got := isSteamGridDBURL(c.url); got != c.ok {
			t.Errorf("isSteamGridDBURL(%q) = %v，期望 %v", c.url, got, c.ok)
		}
	}
}
