package meta

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeOverdriveJSON 在临时配置目录下写一个 overdrive_games/{id}.json
func writeOverdriveJSON(t *testing.T, dir, id, body string) {
	t.Helper()
	sub := filepath.Join(dir, OverdriveGamesSubdir)
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, id+".json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

const sampleOverdriveJSON = `{
  "id": "PPSA03753",
  "title": "Marvel's Spider-Man 2",
  "platform": "ps5",
  "developer": "Insomniac Games",
  "publisher": "Sony Interactive Entertainment",
  "release_date": "2023-10-20",
  "year": 2023,
  "genres": ["Action", "Adventure", "Action", "  "],
  "metacritic": 90,
  "cover": "https://img.example.com/cover.jpg",
  "hero": "https://img.example.com/hero.jpg",
  "logo": "https://img.example.com/logo.png",
  "tint": "#1a2b3c",
  "summary": "一句话简介",
  "about": ["第一段", "  ", "第二段"],
  "shots": [
    {"url": "https://img.example.com/s1.jpg", "thumb": "https://img.example.com/t1.jpg"},
    {"url": "", "thumb": "https://img.example.com/t2.jpg"},
    {"url": "https://img.example.com/s3.jpg", "thumb": ""}
  ]
}`

func TestLookupOverdriveGame(t *testing.T) {
	dir := t.TempDir()
	writeOverdriveJSON(t, dir, "PPSA03753", sampleOverdriveJSON)

	m, ok := LookupOverdriveGame(dir, "ppsa03753") // 小写也要命中
	if !ok || m == nil {
		t.Fatal("应命中离线元数据")
	}

	if m.Developer != "Insomniac Games" || m.Publisher != "Sony Interactive Entertainment" {
		t.Errorf("开发商/发行商 = %q / %q", m.Developer, m.Publisher)
	}
	if m.ReleaseDate != "2023-10-20" {
		t.Errorf("ReleaseDate = %q", m.ReleaseDate)
	}
	if m.Rating != 90 {
		t.Errorf("Rating = %v, 期望 90", m.Rating)
	}
	if m.Cover == "" || m.Hero == "" || m.Logo == "" {
		t.Errorf("素材缺失: cover=%q hero=%q logo=%q", m.Cover, m.Hero, m.Logo)
	}

	// 类型去重 + 去空白，保留顺序
	if len(m.Genres) != 2 || m.Genres[0] != "Action" || m.Genres[1] != "Adventure" {
		t.Errorf("Genres = %v", m.Genres)
	}

	// about 分段用空行连接，空段被丢弃
	if m.Summary != "第一段\n\n第二段" {
		t.Errorf("Summary = %q", m.Summary)
	}

	// 只保留有 URL 的截图（2 张有效）
	if len(m.Screenshots) != 2 {
		t.Fatalf("Screenshots = %v", m.Screenshots)
	}
	if m.Screenshots[0] != "https://img.example.com/s1.jpg" {
		t.Errorf("首张截图 = %q", m.Screenshots[0])
	}

	if m.Source != string(SourceOverdrive) {
		t.Errorf("Source = %q", m.Source)
	}
	if m.Sources[FieldCover] != string(SourceOverdrive) {
		t.Errorf("封面来源 = %q", m.Sources[FieldCover])
	}
}

func TestLookupOverdriveGameMiss(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name  string
		dir   string
		id    string
		setup func()
	}{
		{"文件不存在", dir, "CUSA99999", nil},
		{"空 TitleID", dir, "   ", nil},
		{"空配置目录", "", "PPSA03753", nil},
		{"JSON 损坏", dir, "CUSA11111", func() {
			writeOverdriveJSON(t, dir, "CUSA11111", `{not json`)
		}},
		{"内容为空", dir, "CUSA22222", func() {
			writeOverdriveJSON(t, dir, "CUSA22222", `{"id":"CUSA22222","title":"x"}`)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.setup != nil {
				c.setup()
			}
			if m, ok := LookupOverdriveGame(c.dir, c.id); ok || m != nil {
				t.Fatalf("应未命中，实际 meta=%+v ok=%v", m, ok)
			}
		})
	}
}

func TestOverdriveReleaseDateFallback(t *testing.T) {
	dir := t.TempDir()
	writeOverdriveJSON(t, dir, "CUSA00003", `{
	  "id":"CUSA00003","title":"DRIVECLUB","platform":"ps4",
	  "release_date":"","year":2014,"metacritic":66,
	  "cover":"https://img.example.com/c.jpg"
	}`)

	m, ok := LookupOverdriveGame(dir, "CUSA00003")
	if !ok {
		t.Fatal("应命中")
	}
	if m.ReleaseDate != "2014-01-01" {
		t.Errorf("只有年份时应补 -01-01，实际 %q", m.ReleaseDate)
	}
	// 没有 about 时退回 summary
	if m.Summary != "" {
		t.Errorf("Summary 应为空，实际 %q", m.Summary)
	}
}

func TestOverdriveAsResult(t *testing.T) {
	dir := t.TempDir()
	writeOverdriveJSON(t, dir, "PPSA03753", sampleOverdriveJSON)

	r := overdriveAsResult(dir, "PPSA03753")
	if r == nil {
		t.Fatal("应产出 Result")
	}
	if r.Source != SourceOverdrive {
		t.Errorf("Source = %q", r.Source)
	}
	if r.Artwork.Cover == "" || r.Artwork.Hero == "" {
		t.Error("Result 应带上封面与 Hero")
	}
	if len(r.Artwork.Screenshots) != 2 {
		t.Errorf("截图数量 = %d", len(r.Artwork.Screenshots))
	}
	if r.Summary == "" || !strings.Contains(r.Summary, "第一段") {
		t.Errorf("Summary = %q", r.Summary)
	}
	// 未命中时返回 nil
	if got := overdriveAsResult(dir, "NOPE00000"); got != nil {
		t.Errorf("未命中应返回 nil，实际 %+v", got)
	}
}

func TestNormalizeGameName(t *testing.T) {
	same := [][2]string{
		{"Assassin's Creed® Shadows", "Assassins Creed Shadows"},
		{"Assassin's Creed™ Black Flag Resynced", "assassins creed black flag resynced"},
		{"  Marvel’s  Spider-Man 2  ", "marvels spider man 2"},
		{"Sekiro™: Shadows Die Twice", "sekiro shadows die twice"},
	}
	for _, pair := range same {
		if a, b := normalizeGameName(pair[0]), normalizeGameName(pair[1]); a != b {
			t.Errorf("应等价:\n  %q -> %q\n  %q -> %q", pair[0], a, pair[1], b)
		}
	}
	// 不同作品不能被压成同一个 key
	if normalizeGameName("Assassin's Creed Shadows") == normalizeGameName("Assassin's Creed Odyssey") {
		t.Error("不同作品不应等价")
	}
}

func TestLookupOverdriveByNameFallback(t *testing.T) {
	dir := t.TempDir()
	// 模拟「欧美版编号」的离线数据
	writeOverdriveJSON(t, dir, "PPSA20397", `{
	  "id":"PPSA20397","title":"Assassin's Creed® Shadows","platform":"ps5",
	  "developer":"Ubisoft Quebec","release_date":"2025-03-19","metacritic":82,
	  "cover":"https://img.example.com/ac.jpg",
	  "summary":"第一段","about":["第一段","第二段"],
	  "shots":[{"url":"https://img.example.com/s1.jpg"}]
	}`)

	// 用户手上是港版编号 PPSA26397，按 ID 查不到
	if _, ok := LookupOverdriveGame(dir, "PPSA26397"); ok {
		t.Fatal("PPSA26397 不应按 ID 命中")
	}

	// 按名称回退应命中（名称来自文件夹，可能没有 ® 或带不同标点）
	for _, name := range []string{
		"Assassin's Creed® Shadows",
		"Assassins Creed Shadows",
		"assassin's creed shadows",
	} {
		m, ok := LookupOverdriveGameByName(dir, name, "PS5")
		if !ok || m == nil {
			t.Fatalf("%q 应命中名称回退", name)
		}
		if m.Developer != "Ubisoft Quebec" || len(m.Screenshots) != 1 {
			t.Errorf("%q 命中的数据不完整: %+v", name, m)
		}
	}

	// 完全不同名不应命中
	if _, ok := LookupOverdriveGameByName(dir, "Assassin's Creed Odyssey", "PS5"); ok {
		t.Error("不同作品不应命中")
	}
}

func TestLookupOverdriveByNamePlatformDisambiguation(t *testing.T) {
	dir := t.TempDir()
	writeOverdriveJSON(t, dir, "PPSA11111", `{
	  "id":"PPSA11111","title":"Same Game","platform":"ps5","developer":"PS5 Studio",
	  "cover":"https://img.example.com/ps5.jpg","summary":"ps5"
	}`)
	writeOverdriveJSON(t, dir, "CUSA22222", `{
	  "id":"CUSA22222","title":"Same Game","platform":"ps4","developer":"PS4 Studio",
	  "cover":"https://img.example.com/ps4.jpg","summary":"ps4"
	}`)

	if m, ok := LookupOverdriveGameByName(dir, "Same Game", "PS5"); !ok || m.Developer != "PS5 Studio" {
		t.Errorf("PS5 应选到 PS5 条目，实际 %+v", m)
	}
	if m, ok := LookupOverdriveGameByName(dir, "Same Game", "PS4"); !ok || m.Developer != "PS4 Studio" {
		t.Errorf("PS4 应选到 PS4 条目，实际 %+v", m)
	}
	// 不指定平台时取第一个（顺序不定，但必须命中一个）
	if _, ok := LookupOverdriveGameByName(dir, "Same Game", ""); !ok {
		t.Error("不指定平台也应命中")
	}
}

// TestOverdriveGameForCrossRegion 覆盖「港 / 欧 / 美版本共用一个介绍」的完整匹配顺序。
func TestOverdriveGameForCrossRegion(t *testing.T) {
	dir := t.TempDir()
	writeOverdriveJSON(t, dir, "PPSA11111", `{"id":"PPSA11111","title":"Alpha Game","platform":"ps5","summary":"ps5 alpha"}`)
	writeOverdriveJSON(t, dir, "CUSA22222", `{"id":"CUSA22222","title":"Alpha Game","platform":"ps4","summary":"ps4 alpha"}`)
	writeOverdriveJSON(t, dir, "PPSA33333", `{"id":"PPSA33333","title":"Beta Game","platform":"ps5","summary":"ps5 beta"}`)
	writeOverdriveJSON(t, dir, "CUSA44444", `{"id":"CUSA44444","title":"Beta Game","platform":"ps4","summary":"ps4 beta"}`)
	writeOverdriveJSON(t, dir, "PPSA55555", `{"id":"PPSA55555","title":"Gamma Game","platform":"ps5","summary":"only gamma"}`)
	writeOverdriveJSON(t, dir, "PPSA66666", `{"id":"PPSA66666","title":"只狼","platform":"ps5","summary":"sekiro"}`)

	cases := []struct {
		name     string
		titleID  string
		title    string
		platform string
		want     string // 期望命中的 TitleID，空表示不该命中
	}{
		{"TitleID 精确命中", "PPSA55555", "whatever", "PS5", "PPSA55555"},
		{"同名不同区按平台选", "", "Alpha Game", "PS4", "CUSA22222"},
		{"文件名带区域标签", "", "Alpha Game (USA) [CUSA99999]", "PS5", "PPSA11111"},
		{"版本后缀", "", "Beta Game Ultimate Edition", "PS4", "CUSA44444"},
		{"中文版本后缀", "", "只狼 豪华版", "PS5", "PPSA66666"},
		{"任意平台唯一时兜底", "", "Gamma Game", "PS4", "PPSA55555"},
		{"不同作品不串", "", "Delta Game", "PS5", ""},
	}
	for _, c := range cases {
		item, ok := OverdriveGameFor(dir, c.titleID, c.title, c.platform)
		got := ""
		if ok && item != nil {
			got = item.ID
		}
		if got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestCoreGameName(t *testing.T) {
	cases := [][2]string{
		{"red dead redemption 2 ultimate edition", "red dead redemption 2"},
		{"the last of us part ii digital deluxe edition", "the last of us part ii"},
		{"只狼 豪华版", "只狼"},
		{"ghost of tsushima ps5", "ghost of tsushima"},
		{"uncharted 4 remastered", "uncharted 4 remastered"}, // Remastered 是不同作品，不能删
	}
	for _, c := range cases {
		if got := coreGameName(c[0]); got != c[1] {
			t.Errorf("coreGameName(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}
