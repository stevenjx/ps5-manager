package server

import (
	"testing"

	"ps5-manager/internal/store"
)

func TestBuildTVMediaScreensThenVideos(t *testing.T) {
	base := &store.Package{ID: 42, TitleID: "PPSA00001", Platform: "PS5"}
	m := &store.Meta{
		Screenshots: []string{"a.jpg", "b.jpg"},
		Videos:      []string{"dQw4w9WgXcQ"},
	}

	media := buildTVMedia(base, m)
	if len(media) != 3 {
		t.Fatalf("media 数量 = %d, 期望 3（2 截图 + 1 视频）", len(media))
	}

	// 截图在前，走本地代理端点
	if media[0].Kind != "image" || media[1].Kind != "image" {
		t.Fatalf("前两项应为 image，实际 %q / %q", media[0].Kind, media[1].Kind)
	}
	const wantShot = "/api/v1/games/42/art?kind=screenshot&i=0"
	if media[0].URL != wantShot {
		t.Errorf("首张截图 URL = %q, 期望 %q", media[0].URL, wantShot)
	}

	// 视频在后，带 YouTube 观看地址与封面
	if media[2].Kind != "video" {
		t.Fatalf("末项应为 video，实际 %q", media[2].Kind)
	}
	if media[2].URL != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Errorf("视频 URL = %q", media[2].URL)
	}
	if media[2].Thumb != "https://img.youtube.com/vi/dQw4w9WgXcQ/hqdefault.jpg" {
		t.Errorf("视频封面 = %q", media[2].Thumb)
	}
}

func TestBuildTVMediaSkipsBadVideoIDs(t *testing.T) {
	base := &store.Package{ID: 7, TitleID: "PPSA00002", Platform: "PS5"}
	m := &store.Meta{
		Videos: []string{"", "short", "toolongvideoid", "dQw4w9WgXcQ"},
	}

	media := buildTVMedia(base, m)
	if len(media) != 1 {
		t.Fatalf("命中数量 = %d, 期望 1（只有合法 11 位 ID）", len(media))
	}
	if media[0].Kind != "video" {
		t.Fatalf("kind = %q", media[0].Kind)
	}
}

func TestBuildTVMediaFallbackWhenEmpty(t *testing.T) {
	// 完全没有截图/视频时也必须返回一项，否则详情页画廊会空着
	base := &store.Package{ID: 9, TitleID: "PPSA00003", Platform: "PS5"}

	for _, m := range []*store.Meta{nil, {}} {
		media := buildTVMedia(base, m)
		if len(media) != 1 {
			t.Fatalf("meta=%v 时 media 数量 = %d, 期望 1", m, len(media))
		}
		if media[0].Kind != "image" {
			t.Fatalf("兜底项应为 image，实际 %q", media[0].Kind)
		}
		// 没有 Hero 时退到竖版封面
		if media[0].URL != "/api/v1/games/9/icon?mode=cover" {
			t.Errorf("兜底 URL = %q", media[0].URL)
		}
	}
}

func TestBuildTVMediaFallbackPrefersHero(t *testing.T) {
	base := &store.Package{ID: 11, TitleID: "PPSA00004", Platform: "PS5"}
	m := &store.Meta{Hero: "https://example.com/hero.jpg"} // Hero 只用于判断走哪条兜底

	media := buildTVMedia(base, m)
	if len(media) != 1 {
		t.Fatalf("media 数量 = %d", len(media))
	}
	if media[0].URL != "/api/v1/games/11/art?kind=hero" {
		t.Errorf("有 Hero 时应走 hero 端点，实际 %q", media[0].URL)
	}
}
