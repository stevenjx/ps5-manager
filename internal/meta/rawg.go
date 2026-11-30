package meta

import (
	"context"
	"fmt"
	"html"
	"math"
	"net/http"
	"regexp"
	"strings"
)

// RAWG Database API 客户端。
//
// 接口规范（https://api.rawg.io/docs）：
//   - 鉴权：所有请求带 key=<API Key> 查询参数
//   - 检索：GET /games?key=..&search=<名称>&page_size=20
//   - 详情：GET /games/{id}?key=..
//
// 字段来源说明（避免猜测）：
//   - 列表接口返回 name / released / rating / background_image / platforms / short_screenshots
//   - description_raw、developers、publishers、name_original 只在详情接口返回，
//     因此一次命中需要「检索 + 详情」两次请求。
//
// 能力边界（与已移除的 IGDB 相比，这些字段 RAWG 给不了）：
//   - 无竖版封面：只有 16:9 的 background_image，强行塞进 2:3 的封面位会被压扁，
//     因此这里只填 Hero，Cover 留给 SteamGridDB / Bangumi / 离线元数据。
//   - 无 YouTube 视频：movies 是 mp4 片段，与前端按 YouTube ID 拼 embed 的语义不符，
//     因此不填 Videos。
const DefaultRAWGURL = "https://api.rawg.io/api"

// rawgPlatformIDs RAWG 平台 ID（GET /api/platforms）。
//
//	ps3 -> 16, ps4 -> 18, ps5 -> 187, switch -> 7
var rawgPlatformIDs = map[string]int{
	"ps3": 16, "ps4": 18, "ps5": 187, "switch": 7,
}

// ---------- 响应结构 ----------

type rawgNamed struct {
	Name string `json:"name"`
}

type rawgShortScreenshot struct {
	ID    int    `json:"id"`
	Image string `json:"image"`
}

type rawgPlatform struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type rawgGame struct {
	ID                        int64                 `json:"id"`
	Slug                      string                `json:"slug"`
	Name                      string                `json:"name"`
	NameOriginal              string                `json:"name_original"`
	Description               string                `json:"description"`      // HTML，仅详情
	DescriptionRaw            string                `json:"description_raw"`  // 纯文本，仅详情
	Released                  string                `json:"released"`         // YYYY-MM-DD
	Rating                    float64               `json:"rating"`           // 0..5
	Metacritic                int                   `json:"metacritic"`       // 0..100，可能为 0
	BackgroundImage           string                `json:"background_image"` // 16:9
	BackgroundImageAdditional string                `json:"background_image_additional"`
	Website                   string                `json:"website"`
	Genres                    []rawgNamed           `json:"genres"`
	Developers                []rawgNamed           `json:"developers"`
	Publishers                []rawgNamed           `json:"publishers"`
	Platforms                 []rawgPlatform        `json:"platforms"`
	ShortScreenshots          []rawgShortScreenshot `json:"short_screenshots"`
}

type rawgListResponse struct {
	Count   int        `json:"count"`
	Results []rawgGame `json:"results"`
}

// ---------- 客户端 ----------

// RAWGClient RAWG Database API 客户端
type RAWGClient struct {
	apiKey string
	http   *http.Client

	// baseURL 默认取官方地址，测试时可注入 httptest 服务
	baseURL string
}

// NewRAWGClient 构造 RAWG 客户端
func NewRAWGClient(cfg Config) *RAWGClient {
	base := strings.TrimRight(strings.TrimSpace(cfg.RAWGURL), "/")
	if base == "" {
		base = DefaultRAWGURL
	}
	return &RAWGClient{
		apiKey:  strings.TrimSpace(cfg.RAWGAPIKey),
		http:    newHTTPClient(cfg.Timeout),
		baseURL: base,
	}
}

// Enabled 是否具备 API Key
func (c *RAWGClient) Enabled() bool {
	return c != nil && c.apiKey != ""
}

// get 执行一次 GET 请求，自动附加 key 参数
func (c *RAWGClient) get(ctx context.Context, path string, params map[string]string, out any) error {
	q := map[string]string{"key": c.apiKey}
	for k, v := range params {
		q[k] = v
	}
	return getJSON(ctx, c.http, joinQuery(c.baseURL+path, q), nil, out)
}

// FetchByID 按 RAWG ID 精确获取（用于 (rawg-xxxx) 内联标签）
func (c *RAWGClient) FetchByID(ctx context.Context, id int64) (*Result, error) {
	if !c.Enabled() || id <= 0 {
		return nil, nil
	}
	g, err := c.detail(ctx, id)
	if err != nil || g == nil {
		return nil, err
	}
	c.fillScreenshots(ctx, g)
	return convertRAWG(*g), nil
}

// Search 按名称检索并挑选最匹配的一条，命中后再取详情补齐简介与厂商
func (c *RAWGClient) Search(ctx context.Context, name, platform string) (*Result, error) {
	if !c.Enabled() {
		return nil, nil
	}
	name = strings.TrimSpace(name)
	if len([]rune(name)) < 2 {
		return nil, nil
	}

	var list rawgListResponse
	err := c.get(ctx, "/games", map[string]string{
		"search":    name,
		"page_size": "20",
	}, &list)
	if err != nil {
		return nil, err
	}

	best := pickBestRAWG(list.Results, name, platform)
	if best == nil {
		return nil, nil
	}

	// 列表结果已带 short_screenshots / background_image，详情里没有这两个字段，
	// 因此详情返回后要回填，避免把列表里拿到的素材丢掉。
	detail, derr := c.detail(ctx, best.ID)
	if detail == nil {
		return convertRAWG(*best), derr
	}
	if len(detail.ShortScreenshots) == 0 {
		detail.ShortScreenshots = best.ShortScreenshots
	}
	if detail.BackgroundImage == "" {
		detail.BackgroundImage = best.BackgroundImage
	}
	if detail.BackgroundImageAdditional == "" {
		detail.BackgroundImageAdditional = best.BackgroundImageAdditional
	}
	c.fillScreenshots(ctx, detail)
	return convertRAWG(*detail), derr
}

// fillScreenshots 在列表与详情都没带截图时，单独请求一次 /games/{id}/screenshots。
//
// 截图的常规来源是列表接口的 short_screenshots；详情接口不返回该字段。
// 这里只在前两者都为空时补一次请求，避免图库整片空白。
func (c *RAWGClient) fillScreenshots(ctx context.Context, g *rawgGame) {
	if g == nil || len(g.ShortScreenshots) > 0 || g.ID <= 0 {
		return
	}
	var resp struct {
		Results []struct {
			Image string `json:"image"`
		} `json:"results"`
	}
	if err := c.get(ctx, fmt.Sprintf("/games/%d/screenshots", g.ID), nil, &resp); err != nil {
		return
	}
	for _, s := range resp.Results {
		if u := strings.TrimSpace(s.Image); u != "" {
			g.ShortScreenshots = append(g.ShortScreenshots, rawgShortScreenshot{Image: u})
		}
	}
}

// detail 读取单个游戏详情；不存在返回 (nil, nil)
func (c *RAWGClient) detail(ctx context.Context, id int64) (*rawgGame, error) {
	if id <= 0 {
		return nil, nil
	}
	var g rawgGame
	if err := c.get(ctx, fmt.Sprintf("/games/%d", id), nil, &g); err != nil {
		return nil, err
	}
	if g.ID == 0 {
		return nil, nil
	}
	return &g, nil
}

// ---------- 匹配打分 ----------

// pickBestRAWG 在候选集中选出最匹配的条目；没有够格的候选就返回 nil。
func pickBestRAWG(games []rawgGame, want, platform string) *rawgGame {
	wantNorm := normalizeName(want)
	platID, hasPlat := rawgPlatformIDs[strings.ToLower(strings.TrimSpace(platform))]

	bestIdx, bestScore := -1, math.Inf(-1)
	for i := range games {
		// 名称对不上就直接丢弃：平台命中与素材加成只能给「同一个游戏」加分，
		// 不能把一款无关的作品抬成命中。
		if !nameMatches(wantNorm, games[i].Name) {
			continue
		}
		score := rawgScore(&games[i], wantNorm, platID, hasPlat)
		if score > bestScore {
			bestIdx, bestScore = i, score
		}
	}
	if bestIdx < 0 {
		return nil
	}
	return &games[bestIdx]
}

// rawgScore 综合名称相似度与平台命中打分。
//
// RAWG 没有 IGDB 的 game.category 字段，无法显式区分本体 / DLC，
// 因此这里不做分类降权，只按名称与平台判定。
func rawgScore(g *rawgGame, wantNorm string, platID int, hasPlat bool) float64 {
	gotNorm := normalizeName(g.Name)

	var score float64
	switch {
	case gotNorm == "" || wantNorm == "":
		score = 0
	case gotNorm == wantNorm:
		score = 100
	case strings.HasPrefix(gotNorm, wantNorm) || strings.HasPrefix(wantNorm, gotNorm):
		score = 80
	case strings.Contains(gotNorm, wantNorm) || strings.Contains(wantNorm, gotNorm):
		score = 65
	default:
		score = 40 * tokenOverlap(wantNorm, gotNorm) // 0..40
	}

	// 平台命中加成（软性，不做硬过滤，避免漏匹配）
	if hasPlat {
		for _, p := range g.Platforms {
			if p.ID == platID {
				score += 12
				break
			}
		}
	}

	if strings.TrimSpace(g.BackgroundImage) != "" {
		score += 3
	}
	if strings.TrimSpace(g.DescriptionRaw) != "" || strings.TrimSpace(g.Description) != "" {
		score += 2
	}
	if rawgDate(g.Released) != "" {
		score += 0.5
	}
	return score
}

// tokenOverlap 词元 Jaccard 相似度（0..1）
func tokenOverlap(a, b string) float64 {
	as := strings.Fields(a)
	bs := strings.Fields(b)
	if len(as) == 0 || len(bs) == 0 {
		return 0
	}
	set := make(map[string]bool, len(as))
	for _, t := range as {
		set[t] = true
	}
	hit := 0
	for _, t := range bs {
		if set[t] {
			hit++
		}
	}
	union := len(as) + len(bs) - hit
	if union <= 0 {
		return 0
	}
	return float64(hit) / float64(union)
}

// ---------- 转换 ----------

// convertRAWG 把 RAWG 响应转换为统一 Result
func convertRAWG(g rawgGame) *Result {
	r := newResult()
	r.Source = SourceRAWG
	r.RAWGID = g.ID

	r.Title = strings.TrimSpace(g.Name)
	if r.Title == "" {
		r.Title = strings.TrimSpace(g.NameOriginal)
	}
	if r.Title != "" {
		r.Sources[FieldTitle] = SourceRAWG
	}

	if s := rawgSummary(g); s != "" {
		r.Summary = s
		r.Sources[FieldSummary] = SourceRAWG
	}

	if d := rawgDate(g.Released); d != "" {
		r.ReleaseDate = d
		r.Sources[FieldReleaseDate] = SourceRAWG
	}

	if name := firstNamed(g.Developers); name != "" {
		r.Developer = name
		r.Sources[FieldDeveloper] = SourceRAWG
	}
	if name := firstNamed(g.Publishers); name != "" {
		r.Publisher = name
		r.Sources[FieldPublisher] = SourceRAWG
	}

	genres := make([]string, 0, len(g.Genres))
	for _, gn := range g.Genres {
		if name := strings.TrimSpace(gn.Name); name != "" {
			genres = append(genres, name)
		}
	}
	if len(genres) > 0 {
		r.Genres = genres
		r.Sources[FieldGenres] = SourceRAWG
	}

	// 评分：RAWG 为 0..5，统一换算成 0..100（界面按「★ x.x」展示，量纲保持不变）
	if g.Rating > 0 {
		r.Rating = math.Round(g.Rating*20*10) / 10
		r.Sources[FieldRating] = SourceRAWG
	}

	// 横版背景：background_image 就是 1920x1080 的主视觉
	hero := strings.TrimSpace(g.BackgroundImage)
	if hero == "" {
		hero = strings.TrimSpace(g.BackgroundImageAdditional)
	}
	if hero != "" {
		r.Artwork.Hero = hero
		r.Sources[FieldHero] = SourceRAWG
	}

	shots := make([]string, 0, len(g.ShortScreenshots))
	for _, s := range g.ShortScreenshots {
		if u := strings.TrimSpace(s.Image); u != "" {
			shots = append(shots, u)
		}
	}
	if len(shots) > 0 {
		r.Artwork.Screenshots = shots
		r.Sources[FieldScreenshots] = SourceRAWG
	}

	return r
}

// rawgSummary 取游戏简介：优先纯文本，其次把 HTML 描述剥成纯文本
func rawgSummary(g rawgGame) string {
	if s := strings.TrimSpace(g.DescriptionRaw); s != "" {
		return s
	}
	return stripHTML(g.Description)
}

var htmlTagRe = regexp.MustCompile(`(?s)<[^>]*>`)

// stripHTML 去掉标签、反转义实体、压缩空白
func stripHTML(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = htmlTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.Join(strings.Fields(s), " ")
}

// rawgDate 把 released 规整为 YYYY-MM-DD；格式不符返回空串
func rawgDate(s string) string {
	s = strings.TrimSpace(s)
	if len(s) < 10 {
		return ""
	}
	d := s[:10]
	if d[4] != '-' || d[7] != '-' {
		return ""
	}
	return d
}

// firstNamed 取列表里第一个非空名称
func firstNamed(list []rawgNamed) string {
	for _, item := range list {
		if name := strings.TrimSpace(item.Name); name != "" {
			return name
		}
	}
	return ""
}
