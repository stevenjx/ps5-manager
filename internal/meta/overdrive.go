package meta

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"

	"ps5-manager/internal/store"
)

// OverdriveGameJSON 对应 config/overdrive_games/{TitleID}.json 的数据结构。
//
// 这批 JSON 由 Overdrive 素材整理而来，字段与 PlayStation 官方页面一致，
// 因此可以直接映射成 store.Meta，不需要任何在线请求。
type OverdriveGameJSON struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Platform    string   `json:"platform"`
	Developer   string   `json:"developer"`
	Publisher   string   `json:"publisher"`
	ReleaseDate string   `json:"release_date"`
	Year        int      `json:"year"`
	Genres      []string `json:"genres"`
	Metacritic  int      `json:"metacritic"`
	Cover       string   `json:"cover"`
	Hero        string   `json:"hero"`
	Logo        string   `json:"logo"`
	Tint        string   `json:"tint"`
	Summary     string   `json:"summary"`
	About       []string `json:"about"`
	Shots       []struct {
		URL   string `json:"url"`
		Thumb string `json:"thumb"`
	} `json:"shots"`
}

// OverdriveGamesSubdir 离线元数据在配置目录下的子目录名。
const OverdriveGamesSubdir = "overdrive_games"

// OverdriveFileFor 返回某个 TitleID 对应的离线 JSON 路径。
func OverdriveFileFor(configDir, titleID string) string {
	return filepath.Join(configDir, OverdriveGamesSubdir, normalizePSNTitleID(titleID)+".json")
}

// normalizePSNTitleID 统一成「大写、无空白」的形式，用于拼文件名。
func normalizePSNTitleID(titleID string) string {
	return strings.ToUpper(strings.TrimSpace(titleID))
}

// LookupOverdriveGame 按 TitleID 从 config/overdrive_games/ 目录读取单体文件。
//
// 这是整条元数据链路里最快的一环：本地文件读取，零网络、零延迟、免 Key。
// 未命中（文件不存在 / 解析失败 / 内容为空）时返回 (nil, false)，调用方继续走在线源。
func LookupOverdriveGame(configDir, titleID string) (*store.Meta, bool) {
	cleanID := normalizePSNTitleID(titleID)
	if cleanID == "" || configDir == "" {
		return nil, false
	}

	data, err := os.ReadFile(OverdriveFileFor(configDir, cleanID))
	if err != nil {
		return nil, false
	}

	var item OverdriveGameJSON
	if err := json.Unmarshal(data, &item); err != nil {
		return nil, false
	}

	screenshots := make([]string, 0, len(item.Shots))
	for _, s := range item.Shots {
		if strings.TrimSpace(s.URL) != "" {
			screenshots = append(screenshots, strings.TrimSpace(s.URL))
		}
	}

	// about 是分段长文（Overdrive 的官方介绍），比 summary 一句话更完整。
	// 用空行连接成可直接展示的多段文本；about 为空时退回 summary。
	fullSummary := strings.TrimSpace(item.Summary)
	if len(item.About) > 0 {
		paras := make([]string, 0, len(item.About))
		for _, p := range item.About {
			if p = strings.TrimSpace(p); p != "" {
				paras = append(paras, p)
			}
		}
		if len(paras) > 0 {
			fullSummary = strings.Join(paras, "\n\n")
		}
	}

	// 注意：store.Meta 没有 Title / DisplayName 字段——
	// 展示名由 packages 表自身的 title/display_name 提供，元数据只补描述性字段。
	m := &store.Meta{
		Summary:     fullSummary,
		Developer:   strings.TrimSpace(item.Developer),
		Publisher:   strings.TrimSpace(item.Publisher),
		ReleaseDate: normalizeReleaseDate(item.ReleaseDate, item.Year),
		Genres:      normalizeGenres(item.Genres),
		Rating:      float64(item.Metacritic),
		Source:      string(SourceOverdrive),
		Cover:       strings.TrimSpace(item.Cover),
		Hero:        strings.TrimSpace(item.Hero),
		Logo:        strings.TrimSpace(item.Logo),
		Screenshots: screenshots,
	}
	m.Sources = map[string]string{
		FieldSummary:     string(SourceOverdrive),
		FieldDeveloper:   string(SourceOverdrive),
		FieldPublisher:   string(SourceOverdrive),
		FieldReleaseDate: string(SourceOverdrive),
		FieldGenres:      string(SourceOverdrive),
		FieldRating:      string(SourceOverdrive),
		FieldCover:       string(SourceOverdrive),
		FieldHero:        string(SourceOverdrive),
		FieldLogo:        string(SourceOverdrive),
	}
	if len(screenshots) > 0 {
		m.Sources[FieldScreenshots] = string(SourceOverdrive)
	}

	if m.IsEmpty() {
		return nil, false
	}
	return m, true
}

// normalizeReleaseDate 保证输出 YYYY-MM-DD：优先用原始字符串，缺失时用年份补。
func normalizeReleaseDate(raw string, year int) string {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 10 {
		return raw[:10]
	}
	if len(raw) == 4 {
		return raw + "-01-01"
	}
	if year > 0 {
		return strconvItoa(year) + "-01-01"
	}
	return raw
}

// normalizeGenres 去掉空串与重复项，保留原始顺序。
func normalizeGenres(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, g := range in {
		g = strings.TrimSpace(g)
		if g == "" || seen[strings.ToLower(g)] {
			continue
		}
		seen[strings.ToLower(g)] = true
		out = append(out, g)
	}
	return out
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// overdriveAsResult 把离线元数据转成流水线通用的 Result。
//
// 与 LookupOverdriveGame 共用同一份解析逻辑，避免两处字段映射漂移。
func overdriveAsResult(configDir, titleID string) *Result {
	m, ok := LookupOverdriveGame(configDir, titleID)
	if !ok {
		return nil
	}
	r := newResult()
	r.Source = SourceOverdrive
	r.Summary = m.Summary
	r.Developer = m.Developer
	r.Publisher = m.Publisher
	r.ReleaseDate = m.ReleaseDate
	r.Genres = m.Genres
	r.Rating = m.Rating
	r.Artwork.Cover = m.Cover
	r.Artwork.Hero = m.Hero
	r.Artwork.Logo = m.Logo
	r.Artwork.Screenshots = m.Screenshots
	for k, v := range m.Sources {
		r.Sources[k] = Source(v)
	}
	return r
}

// ---------- 名称回退索引 ----------
//
// 同一个游戏在不同区（港版 / 欧美版）的 TitleID 并不相同，例如
// 《Assassin's Creed Shadows》在离线库里是 PPSA20397，用户手上的港版是 PPSA26397。
// 只按 TitleID 精确匹配会让这类记录全部落空，因此额外维护一份
// 「规范化游戏名 → 条目」的索引作为回退。

// odEntry 索引中的一条候选。
type odEntry struct {
	TitleID  string
	Platform string // 已转小写：ps5 / ps4
}

// odNameIndex 懒加载的名称索引（只读，可并发访问）。
type odNameIndex struct {
	byName map[string][]odEntry
}

var (
	odIndexes = map[string]*odNameIndex{}
	odIndexMu sync.Mutex
)

// loadOverdriveIndex 建立（或复用）某配置目录下的名称索引。
func loadOverdriveIndex(configDir string) *odNameIndex {
	odIndexMu.Lock()
	defer odIndexMu.Unlock()
	if idx, ok := odIndexes[configDir]; ok {
		return idx
	}

	idx := &odNameIndex{byName: make(map[string][]odEntry, 2048)}
	entries, err := os.ReadDir(filepath.Join(configDir, OverdriveGamesSubdir))
	if err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
				continue
			}
			titleID := strings.ToUpper(strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())))
			data, rerr := os.ReadFile(filepath.Join(configDir, OverdriveGamesSubdir, e.Name()))
			if rerr != nil {
				continue
			}
			var item OverdriveGameJSON
			if json.Unmarshal(data, &item) != nil {
				continue
			}
			key := normalizeGameName(item.Title)
			if key == "" {
				continue
			}
			idx.byName[key] = append(idx.byName[key], odEntry{
				TitleID:  titleID,
				Platform: strings.ToLower(strings.TrimSpace(item.Platform)),
			})
		}
	}
	odIndexes[configDir] = idx
	return idx
}

// normalizeGameName 把游戏名压成便于比较的形式。
//
// 去掉商标符号、标点与多余空白，并统一大小写：
// "Assassin's Creed® Shadows" 与 "Assassins Creed Shadows" 会得到同一个 key。
func normalizeGameName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	lastSpace := true // 避免开头空格
	for _, r := range strings.ToLower(name) {
		switch {
		case r == '™' || r == '®' || r == '©' || r == '℠':
			continue
		// 撇号直接删除而不是转空格：Assassin's 与 Assassins 必须等价，
		// 否则会被拆成 "assassin s" 而匹配不上。
		case r == '\'' || r == '\u2018' || r == '\u2019' || r == '`':
			continue
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			lastSpace = false
		default:
			// 标点 / 空白统一折叠成单个空格
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// LookupOverdriveGameByName 在 TitleID 未命中时按游戏名回退查找。
//
// platform 用于消歧（ps4 / ps5 / 大小写不敏感），为空表示不限。
// 只有规范化后完全同名才算命中——不做模糊匹配，避免把不同作品串到一起。
func LookupOverdriveGameByName(configDir, name, platform string) (*store.Meta, bool) {
	key := normalizeGameName(name)
	if key == "" || configDir == "" {
		return nil, false
	}
	idx := loadOverdriveIndex(configDir)
	cands := idx.byName[key]
	if len(cands) == 0 {
		return nil, false
	}

	want := strings.ToLower(strings.TrimSpace(platform))
	for _, c := range cands {
		if want != "" && c.Platform != "" && c.Platform != want {
			continue
		}
		if m, ok := LookupOverdriveGame(configDir, c.TitleID); ok {
			return m, true
		}
	}
	return nil, false
}

// overdriveAsResultByName 名称回退版本的 Result 转换。
func overdriveAsResultByName(configDir, name, platform string) *Result {
	m, ok := LookupOverdriveGameByName(configDir, name, platform)
	if !ok {
		return nil
	}
	r := newResult()
	r.Source = SourceOverdrive
	r.Summary = m.Summary
	r.Developer = m.Developer
	r.Publisher = m.Publisher
	r.ReleaseDate = m.ReleaseDate
	r.Genres = m.Genres
	r.Rating = m.Rating
	r.Artwork.Cover = m.Cover
	r.Artwork.Hero = m.Hero
	r.Artwork.Logo = m.Logo
	r.Artwork.Screenshots = m.Screenshots
	for k, v := range m.Sources {
		r.Sources[k] = Source(v)
	}
	return r
}
