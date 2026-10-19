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
