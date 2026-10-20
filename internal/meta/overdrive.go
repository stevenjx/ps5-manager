package meta

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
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
	return metaFromOverdriveJSON(&item)
}

// metaFromOverdriveJSON 把一份离线 JSON 转成 store.Meta。
//
// 单独抽出来是为了让「按 TitleID 读取」与「按名称跨区匹配」共用同一套字段映射，
// 两条路径的简介 / 截图语义必须完全一致。
func metaFromOverdriveJSON(item *OverdriveGameJSON) (*store.Meta, bool) {
	if item == nil {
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

// ---------- 跨区匹配索引 ----------
//
// 同一个游戏在不同区（港版 / 欧美版）的 TitleID 并不相同，例如
// 《Assassin's Creed Shadows》在离线库里是 PPSA20397，用户手上的港版是 PPSA26397。
// 只按 TitleID 精确匹配会让这类记录全部落空，因此额外维护一份
// 「规范化游戏名 → 条目」的索引作为回退。
//
// 匹配顺序（与 Overdrive 客户端的 app/nas/pages.js 保持一致）：
//
//  1. TitleID 精确命中（同区版本）
//  2. 规范化标题 + 平台
//  3. 去掉版本后缀（Deluxe / Ultimate / 豪华版…）的标题 + 平台
//  4. 任意平台同名（仅当索引里唯一）
//
// 平台这一层不能省：PS4 与 PS5 是两个不同的包，介绍可以共享，
// 但把某款 PS4 独占作品的简介套到同名的 PS5 作品上并不合适。

// odEntry 索引中的一条候选。
type odEntry struct {
	TitleID  string
	Platform string // 已转小写：ps5 / ps4
}

// odNameIndex 懒加载的离线介绍索引（只读，可并发访问）。
//
// 把 1950 份 JSON 的「标题 → TitleID」与解析结果都放进内存：
// 清单接口每款游戏都要查一次，靠文件系统逐个打开在 NAS 上太慢。
type odNameIndex struct {
	byID   map[string]*OverdriveGameJSON
	byName map[string][]odEntry
	byCore map[string][]odEntry
	// dirMod 索引建立时配置目录的 mtime，用于发现「用户新增了 JSON」。
	dirMod  time.Time
	checked int64 // 上次 stat 的时间（Unix 秒）
}

var (
	odIndexes = map[string]*odNameIndex{}
	odIndexMu sync.Mutex
)

// indexCheckInterval 目录变化检查间隔：清单每次请求都会查索引，
// 不必每次都 stat；10 秒足够快地反映用户手工放入的新文件。
const indexCheckInterval = 10

// loadOverdriveIndex 建立（或复用）某配置目录下的索引。
func loadOverdriveIndex(configDir string) *odNameIndex {
	odIndexMu.Lock()
	defer odIndexMu.Unlock()
	if idx, ok := odIndexes[configDir]; ok && !idx.stale(configDir) {
		return idx
	}
	idx := buildOverdriveIndex(configDir)
	odIndexes[configDir] = idx
	return idx
}

// WarmOverdriveGames 预热离线介绍索引。
//
// 1950 份 JSON 首次解析约 200ms；放在服务启动时做，第一次清单请求就不用等读盘。
func WarmOverdriveGames(configDir string) {
	if strings.TrimSpace(configDir) == "" {
		return
	}
	loadOverdriveIndex(configDir)
}

// ReloadOverdriveGames 丢弃缓存，下一次查询重新扫描目录。
func ReloadOverdriveGames(configDir string) {
	odIndexMu.Lock()
	delete(odIndexes, configDir)
	odIndexMu.Unlock()
}

// stale 判断目录是否在索引建立后被改动（节流到每 10 秒一次）。
func (idx *odNameIndex) stale(configDir string) bool {
	now := time.Now().Unix()
	if now-idx.checked < indexCheckInterval {
		return false
	}
	idx.checked = now
	fi, err := os.Stat(filepath.Join(configDir, OverdriveGamesSubdir))
	if err != nil {
		return false
	}
	return !fi.ModTime().Equal(idx.dirMod)
}

func buildOverdriveIndex(configDir string) *odNameIndex {
	dir := filepath.Join(configDir, OverdriveGamesSubdir)
	idx := &odNameIndex{
		byID:    make(map[string]*OverdriveGameJSON, 2048),
		byName:  make(map[string][]odEntry, 2048),
		byCore:  make(map[string][]odEntry, 2048),
		checked: time.Now().Unix(),
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return idx
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		titleID := strings.ToUpper(strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())))
		data, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
		if rerr != nil {
			continue
		}
		item := &OverdriveGameJSON{}
		if json.Unmarshal(data, item) != nil {
			continue
		}
		item.Title = strings.TrimSpace(item.Title)
		if item.ID == "" {
			item.ID = titleID
		}
		idx.byID[titleID] = item

		key := normalizeGameName(item.Title)
		if key == "" {
			continue
		}
		entry := odEntry{TitleID: titleID, Platform: strings.ToLower(strings.TrimSpace(item.Platform))}
		idx.byName[key] = append(idx.byName[key], entry)
		// 核心标题表里也放一份「不带后缀」的标准条目：
		// 用户文件名带 Ultimate / 豪华版 时，靠它落回标准版。
		if core := coreGameName(key); core != "" {
			idx.byCore[core] = append(idx.byCore[core], entry)
		}
	}

	// 同一标题可能有多个区域版本：排序让结果稳定，避免同一次请求里挑来挑去。
	sortEntries := func(m map[string][]odEntry) {
		for key := range m {
			list := m[key]
			sort.Slice(list, func(i, j int) bool { return list[i].TitleID < list[j].TitleID })
		}
	}
	sortEntries(idx.byName)
	sortEntries(idx.byCore)

	if fi, err := os.Stat(dir); err == nil {
		idx.dirMod = fi.ModTime()
	}
	return idx
}

// pick 在候选里挑一个平台相符的条目（platform 为空表示不限）。
func (idx *odNameIndex) pick(cands []odEntry, platform string) *OverdriveGameJSON {
	for _, c := range cands {
		if platform != "" && c.Platform != "" && c.Platform != platform {
			continue
		}
		if item, ok := idx.byID[c.TitleID]; ok {
			return item
		}
	}
	return nil
}

// only 仅当候选全局唯一时返回——跨平台兜底必须唯一，否则宁可不用。
func (idx *odNameIndex) only(cands []odEntry) *OverdriveGameJSON {
	if len(cands) != 1 {
		return nil
	}
	return idx.byID[cands[0].TitleID]
}

// OverdriveGameFor 按 TitleID → 标题 + 平台 → 核心标题 + 平台 → 任意平台唯一
// 的顺序，找出某款游戏对应的离线介绍条目。
func OverdriveGameFor(configDir, titleID, name, platform string) (*OverdriveGameJSON, bool) {
	if configDir == "" {
		return nil, false
	}
	idx := loadOverdriveIndex(configDir)

	if id := normalizePSNTitleID(titleID); id != "" {
		if item, ok := idx.byID[id]; ok {
			return item, true
		}
	}

	key := normalizeGameName(name)
	if key == "" {
		return nil, false
	}
	core := coreGameName(key)
	want := strings.ToLower(strings.TrimSpace(platform))

	if item := idx.pick(idx.byName[key], want); item != nil {
		return item, true
	}
	if core != "" && core != key {
		if item := idx.pick(idx.byCore[core], want); item != nil {
			return item, true
		}
	}
	if item := idx.only(idx.byName[key]); item != nil {
		return item, true
	}
	if core != "" && core != key {
		if item := idx.only(idx.byCore[core]); item != nil {
			return item, true
		}
	}
	return nil, false
}

// LookupOverdriveGameFor 跨区匹配版本的元数据查询，供 Overdrive 接口直接使用。
func LookupOverdriveGameFor(configDir, titleID, name, platform string) (*store.Meta, bool) {
	item, ok := OverdriveGameFor(configDir, titleID, name, platform)
	if !ok {
		return nil, false
	}
	return metaFromOverdriveJSON(item)
}

// odRegionNoise 文件名 / 目录名里常见的区域标签与 TitleID 括号。
var odRegionNoise = regexp.MustCompile(`(?i)\[\s*(?:[a-z]{4}\d{5}|usa|eur|jpn|asia|hk|kor|chn)\s*\]|\(\s*(?:usa|europe|eu|japan|jp|asia|hong kong|korea|china|world|global|region free)\s*\)`)

// normalizeGameName 把游戏名压成便于比较的形式。
//
// 去掉商标符号、区域标签、标点与多余空白，并统一大小写：
// "Assassin's Creed® Shadows" 与 "Assassins Creed Shadows" 会得到同一个 key；
// "Red Dead Redemption 2 (USA) [CUSA03041]" 也会收敛成 "red dead redemption 2"。
func normalizeGameName(name string) string {
	name = odRegionNoise.ReplaceAllString(name, " ")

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

// odEditionSuffixes 版本后缀。用户手上的文件名常带 "Ultimate Edition" / "豪华版"，
// 而离线库里的条目往往是不带后缀的标准版，去掉后才能对上。
//
// 只处理明确的「版本」词：Remastered / Remake 不改，它们是不同作品。
var odEditionSuffixes = []string{
	"digital deluxe edition",
	"ultimate edition",
	"deluxe edition",
	"gold edition",
	"standard edition",
	"complete edition",
	"definitive edition",
	"special edition",
	"collector s edition",
	"collectors edition",
	"game of the year edition",
	"goty edition",
	"enhanced edition",
	"premium edition",
	"launch edition",
	"day one edition",
	"数字豪华版",
	"终极豪华版",
	"豪华版",
	"终极版",
	"黄金版",
	"标准版",
	"完全版",
	"年度版",
	"典藏版",
	"珍藏版",
}

// coreGameName 去掉标题末尾的版本后缀与平台标签，得到「基础标题」。
func coreGameName(key string) string {
	key = strings.TrimSpace(key)
	for changed := true; changed; {
		changed = false
		for _, suffix := range odEditionSuffixes {
			if strings.HasSuffix(key, " "+suffix) {
				key = strings.TrimSpace(strings.TrimSuffix(key, " "+suffix))
				changed = true
			} else if key == suffix {
				key = ""
				changed = true
			}
		}
	}
	for _, tag := range []string{" ps5", " ps4", " ps3"} {
		key = strings.TrimSpace(strings.TrimSuffix(key, tag))
	}
	return key
}

// LookupOverdriveGameByName 在 TitleID 未命中时按游戏名回退查找。
//
// platform 用于消歧（ps4 / ps5 / 大小写不敏感），为空表示不限。
// 名称匹配走 OverdriveGameFor 的完整顺序，因此带区域标签 / 版本后缀的
// 文件名也能落到同一份介绍上。
func LookupOverdriveGameByName(configDir, name, platform string) (*store.Meta, bool) {
	return LookupOverdriveGameFor(configDir, "", name, platform)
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
