package meta

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// 手动选图只给竖版：横图放进封面位会被裁成一条，反而更糟。
func TestGridsKeepsOnlyPortrait(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"data":[
			{"id":1,"url":"https://cdn.example.com/portrait.png","width":600,"height":900},
			{"id":2,"url":"https://cdn.example.com/wide.png","width":1920,"height":620},
			{"id":3,"url":"https://cdn.example.com/nsfw.png","width":600,"height":900,"nsfw":true},
			{"id":4,"url":"https://cdn.example.com/no-size.png"}
		]}`))
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.SteamGridDBKey = "test-key"
	p := NewPipeline(cfg, t.TempDir())
	p.sgdb.baseURL = srv.URL

	grids, err := p.Grids(context.Background(), 77)
	if err != nil {
		t.Fatal(err)
	}
	if len(grids) != 2 {
		t.Fatalf("应保留 2 张（竖版 + 无尺寸信息），得到 %d: %+v", len(grids), grids)
	}
	for _, g := range grids {
		if g.URL == "https://cdn.example.com/wide.png" || g.URL == "https://cdn.example.com/nsfw.png" {
			t.Errorf("不该返回横图或 NSFW 图: %s", g.URL)
		}
		if g.Thumb == "" {
			t.Errorf("缩略图不应为空: %+v", g)
		}
	}
}

func TestSearchGamesMapsYear(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// 1735689600 = 2025-01-01T00:00:00Z
		_, _ = w.Write([]byte(`{"success":true,"data":[{"id":9,"name":"Stellar Blade","release_date":1735689600}]}`))
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.SteamGridDBKey = "test-key"
	p := NewPipeline(cfg, t.TempDir())
	p.sgdb.baseURL = srv.URL

	games, err := p.SearchGames(context.Background(), "stellar")
	if err != nil {
		t.Fatal(err)
	}
	if len(games) != 1 || games[0].Name != "Stellar Blade" || games[0].Year != 2025 {
		t.Fatalf("搜索结果不符: %+v", games)
	}
}
