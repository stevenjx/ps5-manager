// Package meta 实现多平台元数据刮削：按「首个匹配成功即采用」的回退流水线，
// 依次尝试 本地 gamelist.xml（中文）→ Switch TitleDB → 哈希匹配（Hasheous）
// → RAWG（官方英文兜底）→ SteamGridDB（高清素材补齐）。
//
// 所有外部接口的 URL、路径、参数与字段名均来自各服务的官方规范，未做猜测：
//   - RAWG      : https://api.rawg.io/docs（games 字段见 rawg.go 注释）
//   - SteamGridDB: https://www.steamgriddb.com/static/openapi.yml
//   - Hasheous  : RomM backend/handler/metadata/hasheous_handler.py -> /Lookup/ByHash
//   - TitleDB   : RomM backend/tasks/scheduled/update_switch_titledb.py
//     （数据源 https://github.com/blawar/titledb）
package meta

import (
	"regexp"
	"strings"
	"unicode"
)

// Source 元数据来源标识
type Source string

const (
	SourceGamelist  Source = "gamelist"  // 本地 gamelist.xml（中文优先）
	SourceTitleDB   Source = "titledb"   // Switch TitleDB（官方 eShop 数据）
	SourceBangumi   Source = "bangumi"   // Bangumi 番组计划（免 Key 中文元数据）
	SourceHasheous  Source = "hasheous"  // Hasheous 哈希匹配（免 Key）
	SourceRAWG      Source = "rawg"      // RAWG Database API 元数据
	SourceSteam     Source = "steam"     // Steam 商店（免 Key，中文名可搜、带游戏内截图）
	SourceSGDB      Source = "sgdb"      // SteamGridDB 高清素材
	SourceOverdrive Source = "overdrive" // Overdrive 本地离线元数据（config/overdrive_games）
)

// 可被流水线填充的字段名（用于记录「每个字段来自哪个源」）
const (
	FieldTitle       = "title"
	FieldNameCN      = "name_cn"
	FieldSummary     = "summary"
	FieldReleaseDate = "release_date"
	FieldDeveloper   = "developer"
	FieldPublisher   = "publisher"
	FieldGenres      = "genres"
	FieldRating      = "rating"
	FieldCover       = "cover"
	FieldHero        = "hero"
	FieldLogo        = "logo"
	FieldBanner      = "banner"
	FieldScreenshots = "screenshots"
	FieldVideos      = "videos"
)

// Artwork 高清素材（均为可直接访问的图片 URL）
type Artwork struct {
	Cover       string   `json:"cover"`       // 高清竖版封面
	Hero        string   `json:"hero"`        // 横版 Hero 背景
	Logo        string   `json:"logo"`        // 无水印透明 Logo
	Banner      string   `json:"banner"`      // 横版 Banner
	Screenshots []string `json:"screenshots"` // 官方截图
	Videos      []string `json:"videos"`      // 宣传视频的 YouTube ID
}

// Result 一次刮削的归一化结果。
// 所有字段都是「尽力而为」，缺失即留空，由流水线逐源补齐。
type Result struct {
	Source Source `json:"source"`  // 最终主要来源（首个命中源）
	Title  string `json:"title"`   // 官方名称
	NameCN string `json:"name_cn"` // 中文译名（本地 gamelist / 中文 TitleDB）
	// TitleOriginal 源的原始名（如 Bangumi 的 name）。不落库，只用于在
	// 同一次刮削里把中文名解析成拉丁名，再交给 RAWG 检索。
	TitleOriginal string   `json:"title_original,omitempty"`
	Summary       string   `json:"summary"`      // 游戏简介
	ReleaseDate   string   `json:"release_date"` // YYYY-MM-DD
	Developer     string   `json:"developer"`    // 开发商
	Publisher     string   `json:"publisher"`    // 发行商
	Genres        []string `json:"genres"`       // 类型
	Rating        float64  `json:"rating"`       // 评分（统一换算为 0-100）
	RAWGID        int64    `json:"rawg_id"`      // RAWG 游戏 ID
	Artwork       Artwork  `json:"artwork"`

	// Sources 记录每个字段最终由哪个源提供，便于在 UI 上说明数据出处
	Sources map[string]Source `json:"sources"`
}

func newResult() *Result {
	return &Result{Sources: map[string]Source{}}
}

// setStr 仅在目标字段为空时写入，并记录来源（First match wins）
func (r *Result) setStr(field string, src Source, dst *string, val string) {
	if dst == nil || *dst != "" {
		return
	}
	val = strings.TrimSpace(val)
	if val == "" {
		return
	}
	*dst = val
	r.Sources[field] = src
}

// setList 仅在目标切片为空时写入
func (r *Result) setList(field string, src Source, dst *[]string, val []string) {
	if dst == nil || len(*dst) > 0 || len(val) == 0 {
		return
	}
	clean := make([]string, 0, len(val))
	for _, v := range val {
		if v = strings.TrimSpace(v); v != "" {
			clean = append(clean, v)
		}
	}
	if len(clean) == 0 {
		return
	}
	*dst = clean
	r.Sources[field] = src
}

// Merge 把 other 中非空、且当前为空字段的值合并进来。
func (r *Result) Merge(other *Result) {
	if other == nil {
		return
	}
	r.setStr(FieldTitle, other.Source, &r.Title, other.Title)
	r.setStr(FieldNameCN, other.Source, &r.NameCN, other.NameCN)
	r.setStr(FieldSummary, other.Source, &r.Summary, other.Summary)
	r.setStr(FieldReleaseDate, other.Source, &r.ReleaseDate, other.ReleaseDate)
	r.setStr(FieldDeveloper, other.Source, &r.Developer, other.Developer)
	r.setStr(FieldPublisher, other.Source, &r.Publisher, other.Publisher)
	r.setList(FieldGenres, other.Source, &r.Genres, other.Genres)
	r.setStr(FieldCover, other.Source, &r.Artwork.Cover, other.Artwork.Cover)
	r.setStr(FieldHero, other.Source, &r.Artwork.Hero, other.Artwork.Hero)
	r.setStr(FieldLogo, other.Source, &r.Artwork.Logo, other.Artwork.Logo)
	r.setStr(FieldBanner, other.Source, &r.Artwork.Banner, other.Artwork.Banner)
	r.setList(FieldScreenshots, other.Source, &r.Artwork.Screenshots, other.Artwork.Screenshots)
	r.setList(FieldVideos, other.Source, &r.Artwork.Videos, other.Artwork.Videos)

	if r.Rating == 0 && other.Rating > 0 {
		r.Rating = other.Rating
		r.Sources[FieldRating] = other.Source
	}
	if r.RAWGID == 0 && other.RAWGID > 0 {
		r.RAWGID = other.RAWGID
	}
	if r.Source == "" {
		r.Source = other.Source
	}
}

// IsEmpty 是否什么都没刮到
func (r *Result) IsEmpty() bool {
	return r.Title == "" && r.NameCN == "" && r.Summary == "" &&
		r.Artwork.Cover == "" && r.RAWGID == 0 && r.ReleaseDate == ""
}

// ---------- 名称归一化（多个 provider 共用） ----------

var nonAlnumRe = regexp.MustCompile(`[^a-z0-9]+`)

// normalizeName 归一化名称用于比较（小写、去标点、压空白）。
// 注意：该函数会剔除非 ASCII 字符，中文名请用 ToSimplified / bangumi 的专用比较。
// hasCJK 判断名称里是否含中日韩文字。
func hasCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
			unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			return true
		}
	}
	return false
}

// latinPart 从「鬼武者 Way of the Sword」这类混排名称里取出拉丁片段。
//
// 太短或只有一个词的片段一律丢弃（「ORIGINS」「5」这类是噪声，
// 拿它们去搜只会搜到别的游戏）。
func latinPart(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) ||
			r == ' ' || r == ':' || r == '-' || r == '\'' || r == '&' || r == '.') {
			b.WriteRune(r)
			continue
		}
		b.WriteRune(' ')
	}
	candidate := strings.Join(strings.Fields(b.String()), " ")
	if candidate == "" {
		return ""
	}
	if len(strings.Fields(candidate)) < 2 && len(candidate) < 8 {
		return ""
	}
	return candidate
}

func normalizeName(s string) string {
	s = strings.ToLower(s)
	s = nonAlnumRe.ReplaceAllString(s, " ")
	return strings.Join(strings.Fields(s), " ")
}

// tokenOverlapMin 词元重叠度的下限（Jaccard）。
const tokenOverlapMin = 0.6

// nameMatches 判断两个名称是否够得上「同一款游戏」。
//
// 只挑「候选里分最高的那个」并不等于命中：搜索接口对任何关键词都会返回
// 若干结果，当所有候选都与目标无关时，旧实现依然会把第一条当命中，
// 于是把别的游戏的名字、简介与封面贴到这个游戏上。宁可没有元数据，
// 也不要把 A 游戏的资料挂到 B 游戏上。
func nameMatches(want, got string) bool {
	want, got = normalizeName(want), normalizeName(got)
	if want == "" || got == "" {
		return false
	}
	if want == got {
		return true
	}
	if strings.HasPrefix(got, want) || strings.HasPrefix(want, got) {
		return true
	}
	// 仅「包含」还不够：短名可能只是长名里的一个词（"Reincarnation" ⊂
	// "Beast of Reincarnation"），那多半是另一款游戏。要求长度占比过半，
	// 剩下的交给词元重叠度判断（"Marvel's Spider-Man Remastered" 这类）。
	shorter, longer := want, got
	if len(shorter) > len(longer) {
		shorter, longer = longer, shorter
	}
	if strings.Contains(longer, shorter) && float64(len(shorter)) >= 0.6*float64(len(longer)) {
		return true
	}
	return tokenOverlap(want, got) >= tokenOverlapMin
}

// ---------- 目标平台与哈希策略 ----------

// Target 一个待刮削目标（由 scanner 组装）
type Target struct {
	// Platform 平台 slug：ps3 / ps4 / ps5 / switch
	Platform string
	// TitleID PS 平台的 TitleID / ContentID 前缀，或 Switch 的 16 位 TitleID
	TitleID string
	// FilePath 本地文件路径
	FilePath string
	// GameName 由命名规范解析出的游戏名（用于在线搜索）
	GameName string
	// ProviderID 内联 (rawg-xxxx) 标签提供的 ID；0 表示无
	ProviderID int64
}

// hashAllowedPlatforms 允许执行全文件哈希的平台白名单。
//
// 严格约束：PS4 / PS5 的 PKG 体积巨大，**严禁**做全文件哈希；
// Switch 的 NSP/XCI 同理（RomM 5.4.0 的 NON_HASHABLE_PLATFORMS 也包含它们）。
// 因此这里只允许 PS3（标准 Redump 镜像），其余平台一律走
// 「规范化文件名 + (rawg-xxxx) 语义化标签」纯文件名匹配。
var hashAllowedPlatforms = map[string]bool{
	"ps3": true,
}

// HashingAllowed 判断该平台是否允许计算文件哈希用于匹配
func HashingAllowed(platform string) bool {
	return hashAllowedPlatforms[strings.ToLower(strings.TrimSpace(platform))]
}
