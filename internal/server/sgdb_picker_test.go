package server

import "testing"

// 这个接口的图片地址由浏览器传入，必须只放行 SteamGridDB 自家域名，
// 否则就成了任意地址的下载代理（SSRF）。
func TestIsSteamGridDBURL(t *testing.T) {
	ok := []string{
		"https://cdn2.steamgriddb.com/thumb/abc.png",
		"https://steamgriddb.com/grid/1.png",
		"https://cdn.steamgriddb.com/grids/1.jpg",
	}
	for _, u := range ok {
		if !isSteamGridDBURL(u) {
			t.Errorf("%s 应被允许", u)
		}
	}

	bad := []string{
		"",
		"http://cdn2.steamgriddb.com/x.png",           // 非 https
		"https://evil.com/x.png",                      // 外部域名
		"https://steamgriddb.com.evil.com/x.png",      // 后缀伪装
		"https://127.0.0.1:8280/api/v1/games",         // 内网地址
		"file:///etc/passwd",                          // 本地文件
		"https://cdn2.steamgriddb.com@evil.com/x.png", // userinfo 伪装
	}
	for _, u := range bad {
		if isSteamGridDBURL(u) {
			t.Errorf("%s 应被拒绝", u)
		}
	}
}
