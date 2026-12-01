package meta

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newTestSteam 起一个假的 Steam 商店：搜索接口按关键词返回预设结果，
// 详情接口按 appid 返回预设详情。全部走 httptest，不碰外网。
func newTestSteam(t *testing.T, search func(term string) []steamSearchItem, details map[string]map[string]any) *SteamClient {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/storesearch/", func(w http.ResponseWriter, r *http.Request) {
		term := r.URL.Query().Get("term")
		_ = json.NewEncoder(w).Encode(steamSearchResponse{Items: search(term)})
	})
	mux.HandleFunc("/api/appdetails", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("appids")
		lang := r.URL.Query().Get("l")
		payload, ok := details[id+"|"+lang]
		if !ok {
			_ = json.NewEncoder(w).Encode(map[string]any{id: map[string]any{"success": false}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			id: map[string]any{"success": true, "data": payload},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	cfg := DefaultConfig()
	cfg.SteamEnabled = true
	cfg.SteamURL = srv.URL
	cfg.Timeout = 3 * time.Second
	return NewSteamClient(cfg)
}

func TestSteamLookupMapsSummaryAndScreenshots(t *testing.T) {
	c := newTestSteam(t,
		func(term string) []steamSearchItem {
			if term == "Lies of P" {
				return []steamSearchItem{{ID: 1627720, Name: "Lies of P", Type: "app"}}
			}
			return nil
		},
		map[string]map[string]any{
			"1627720|schinese": {
				"type":              "game",
				"name":              "Lies of P",
				"short_description": "你是人偶，走在谎言与真相的边缘。",
				"header_image":      "https://cdn/x/header.jpg",
				"developers":        []string{"Round8 Studio"},
				"publishers":        []string{"NEOWIZ"},
				"release_date":      map[string]any{"date": "18 Sep, 2023"},
				"genres":            []any{map[string]any{"description": "动作"}},
				"screenshots": []any{
					map[string]any{"path_full": "https://cdn/x/ss1.jpg"},
					map[string]any{"path_full": "https://cdn/x/ss2.jpg"},
				},
			},
		})

	res, err := c.Lookup(context.Background(), "Lies of P")
	if err != nil {
		t.Fatalf("Lookup 失败: %v", err)
	}
	if res == nil {
		t.Fatal("应命中一条结果")
	}
	if !strings.Contains(res.Summary, "人偶") {
		t.Errorf("简介不对: %q", res.Summary)
	}
	if len(res.Artwork.Screenshots) != 2 {
		t.Errorf("截图应有 2 张，得到 %d", len(res.Artwork.Screenshots))
	}
	if res.ReleaseDate != "2023-09-18" {
		t.Errorf("发售日应规范化成 2023-09-18，得到 %q", res.ReleaseDate)
	}
	if res.Developer != "Round8 Studio" || res.Publisher != "NEOWIZ" {
		t.Errorf("开发商/发行商不对: %q / %q", res.Developer, res.Publisher)
	}
	if res.Source != SourceSteam {
		t.Errorf("来源应为 steam，得到 %q", res.Source)
	}
	// 商店没有竖版封面，绝不能凭空塞一张横图当封面
	if res.Artwork.Cover != "" {
		t.Errorf("不该提供封面，得到 %q", res.Artwork.Cover)
	}
}

// 中文名整串搜不到时，要退到「鬼武者」这样的前缀才有结果——
// 这是解决「RAWG 搜不到中文名」的关键一步。
func TestSteamEnglishNameFallsBackToShorterKeyword(t *testing.T) {
	var tried []string
	c := newTestSteam(t,
		func(term string) []steamSearchItem {
			tried = append(tried, term)
			if term == "鬼武者" {
				return []steamSearchItem{{ID: 2638890, Name: "鬼武者 Way of the Sword", Type: "app"}}
			}
			return nil
		},
		map[string]map[string]any{
			"2638890|english": {"type": "game", "name": "Onimusha: Way of the Sword"},
		})

	got, err := c.EnglishName(context.Background(), "鬼武者：劍之道")
	if err != nil {
		t.Fatalf("EnglishName 失败: %v", err)
	}
	if got != "Onimusha: Way of the Sword" {
		t.Errorf("应拿到 Steam 英文名，得到 %q", got)
	}
	if len(tried) < 2 {
		t.Errorf("应该逐级放宽关键词重试，实际只试了 %v", tried)
	}
	// 商店里的非 app 条目（DLC / 原声带）不该被当成游戏
	if !strings.Contains(strings.Join(tried, ","), "鬼武者") {
		t.Errorf("最终关键词应包含「鬼武者」，实际 %v", tried)
	}
}

func TestSteamKeywords(t *testing.T) {
	kws := steamKeywords("鬼武者：劍之道")
	if len(kws) < 2 || kws[0] != "鬼武者：劍之道" {
		t.Errorf("第一个关键词应是原名，得到 %v", kws)
	}
	joined := strings.Join(kws, "|")
	for _, want := range []string{"鬼武者", "鬼武者：剑之道"} {
		if !strings.Contains(joined, want) {
			t.Errorf("关键词里应包含 %q，实际 %v", want, kws)
		}
	}
}

func TestLatinPartAndCJK(t *testing.T) {
	cases := map[string]string{
		"Lies of P":            "Lies of P",
		"鬼武者 Way of the Sword": "Way of the Sword",
		"真・三國無双 ORIGINS":       "", // 只剩 ORIGINS 一个词，是噪声
		"ペルソナ5 ザ・ロイヤル":         "", // 只剩一个 5
		"匹诺曹的谎言":               "",
	}
	for in, want := range cases {
		if got := latinPart(in); got != want {
			t.Errorf("latinPart(%q) = %q，期望 %q", in, got, want)
		}
	}
	if !hasCJK("碧蓝幻想") || hasCJK("GRANBLUE FANTASY") {
		t.Error("hasCJK 判定错误")
	}
}

func TestSteamReleaseDate(t *testing.T) {
	cases := map[string]string{
		"18 Sep, 2023": "2023-09-18",
		"8 May, 2018":  "2018-05-08",
		"即将推出":         "",
		"Coming soon":  "",
	}
	for in, want := range cases {
		if got := steamReleaseDate(in); got != want {
			t.Errorf("steamReleaseDate(%q) = %q，期望 %q", in, got, want)
		}
	}
}

// 商店搜索对任何关键词都会返回东西：搜 PRAGMATA 时它把《Psalm 5:9-13》
// 排在了第一位。照单全收就会把别人家的简介与截图贴到这个游戏上。
func TestSteamRejectsUnrelatedTopResult(t *testing.T) {
	c := newTestSteam(t,
		func(term string) []steamSearchItem {
			return []steamSearchItem{{ID: 1837220, Name: "Psalm 5:9-13", Type: "app"}}
		},
		map[string]map[string]any{
			"1837220|schinese": {"type": "game", "name": "Psalm 5:9-13", "short_description": "恐怖游戏"},
			"1837220|english":  {"type": "game", "name": "Psalm 5:9-13"},
		})

	res, err := c.Lookup(context.Background(), "PRAGMATA")
	if err != nil {
		t.Fatalf("Lookup 失败: %v", err)
	}
	if res != nil {
		t.Fatalf("不该把别的游戏当成 PRAGMATA: %+v", res)
	}
	en, err := c.EnglishName(context.Background(), "PRAGMATA")
	if err != nil {
		t.Fatalf("EnglishName 失败: %v", err)
	}
	if en != "" {
		t.Errorf("不该解析出英文名，得到 %q", en)
	}
}

// 港版/台版用繁体名（真・三國無双），Steam 商店是简体（真・三国无双 起源），
// 不归一化就永远对不上，这款游戏也就一直拿不到简介与截图。
func TestSteamMatchesTraditionalAgainstSimplifiedStoreName(t *testing.T) {
	c := newTestSteam(t,
		func(term string) []steamSearchItem {
			if term == "真・三國無双" || term == "真・三國無双 ORIGINS" {
				return []steamSearchItem{{ID: 2384580, Name: "真・三国无双 起源", Type: "app"}}
			}
			return nil
		},
		map[string]map[string]any{
			"2384580|english": {"type": "game", "name": "DYNASTY WARRIORS: ORIGINS"},
		})

	got, err := c.EnglishName(context.Background(), "真・三國無双 ORIGINS")
	if err != nil {
		t.Fatalf("EnglishName 失败: %v", err)
	}
	if got != "DYNASTY WARRIORS: ORIGINS" {
		t.Errorf("应拿到英文名，得到 %q", got)
	}
}
