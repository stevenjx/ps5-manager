package meta

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Steam 商店数据源（免 API Key）。
//
// 存在的理由：RAWG 只认拉丁文标题，而库里很多游戏只有中文名
// （「匹诺曹的谎言」「鬼武者：劍之道」），拿中文去搜必然落空。
// Steam 商店能按中文名找到 App，再用 appdetails 拿英文名，
// 这一步就是「先把中文名换成英文名，再去 RAWG 匹配」。
//
// 接口（均为公开的 JSON 接口，无需鉴权）：
//   - 搜索：GET /api/storesearch/?term=<关键词>&l=schinese&cc=cn
//   - 详情：GET /api/appdetails?appids=<id>&l=<语言>&cc=cn
//
// 能力边界：
//   - 没有竖版封面（只有 460x215 的 header），封面仍交给 SteamGridDB / Bangumi
//   - 简介是商店文案，与官方新闻稿口径一致，比 RAWG 的社区抄写更可靠
//   - 搜索只匹配「该语言下的商店名」，所以中文名搜不到时必须换关键词，
//     见 searchForEnglish 的多级回退
const DefaultSteamURL = "https://store.steampowered.com"

// steamScreenshotLimit 单个游戏最多取几张截图。
// 商店详情页通常有 6~10 张，取太多会让图库失去重点。
const steamScreenshotLimit = 8

type SteamClient struct {
	cfg  Config
	base string
	http *http.Client
}

// NewSteamClient 构造 Steam 商店客户端。base 可用 cfg.SteamURL 覆盖（便于测试）。
func NewSteamClient(cfg Config) *SteamClient {
	base := strings.TrimRight(strings.TrimSpace(cfg.SteamURL), "/")
	if base == "" {
		base = DefaultSteamURL
	}
	return &SteamClient{cfg: cfg, base: base, http: &http.Client{Timeout: cfg.Timeout}}
}

// Enabled 是否启用
func (c *SteamClient) Enabled() bool {
	return c != nil && c.cfg.Enabled && c.cfg.SteamEnabled
}

// ---------- 响应结构 ----------

type steamSearchItem struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

type steamSearchResponse struct {
	Total int               `json:"total"`
	Items []steamSearchItem `json:"items"`
}

type steamAppData struct {
	Type             string   `json:"type"`
	Name             string   `json:"name"`
	ShortDescription string   `json:"short_description"`
	HeaderImage      string   `json:"header_image"`
	Developers       []string `json:"developers"`
	Publishers       []string `json:"publishers"`
	ReleaseDate      struct {
		Date string `json:"date"`
	} `json:"release_date"`
	Genres []struct {
		Description string `json:"description"`
	} `json:"genres"`
	Screenshots []struct {
		PathFull string `json:"path_full"`
	} `json:"screenshots"`
}

type steamAppDetailsResponse struct {
	Success bool `json:"success"`
	Data    steamAppData
}

// ---------- 请求 ----------

func (c *SteamClient) getJSON(ctx context.Context, path string, q url.Values, dst any) error {
	u := c.base + path + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("steam: %s 返回 %d", path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(dst)
}

// search 按关键词搜商店，lang 决定用哪种语言的商店名去匹配。
func (c *SteamClient) search(ctx context.Context, term, lang string) ([]steamSearchItem, error) {
	if strings.TrimSpace(term) == "" {
		return nil, nil
	}
	q := url.Values{}
	q.Set("term", term)
	q.Set("l", lang)
	q.Set("cc", "cn")
	var out steamSearchResponse
	if err := c.getJSON(ctx, "/api/storesearch/", q, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// details 取单个 App 的详情。appdetails 的返回是以 appid 为键的对象。
func (c *SteamClient) details(ctx context.Context, appID int64, lang string) (*steamAppData, error) {
	q := url.Values{}
	q.Set("appids", strconv.FormatInt(appID, 10))
	q.Set("l", lang)
	q.Set("cc", "cn")
	var raw map[string]steamAppDetailsResponse
	if err := c.getJSON(ctx, "/api/appdetails", q, &raw); err != nil {
		return nil, err
	}
	entry, ok := raw[strconv.FormatInt(appID, 10)]
	if !ok || !entry.Success || entry.Data.Type != "game" && entry.Data.Type != "" {
		return nil, nil
	}
	return &entry.Data, nil
}

// EnglishName 把任意语言的关键词解析成英文名。
//
// Steam 的搜索只匹配「当前语言的商店名」：拿「鬼武者：劍之道」搜不到任何东西，
// 但搜「鬼武者」能命中「鬼武者 Way of the Sword」，再用 l=english 查详情就得到
// 「Onimusha: Way of the Sword」。所以这里逐级缩短关键词重试。
func (c *SteamClient) EnglishName(ctx context.Context, term string) (string, error) {
	var lastErr error
	for _, kw := range steamKeywords(term) {
		apps, err := c.findApps(ctx, kw)
		if err != nil {
			lastErr = err
			continue
		}
		// 同一关键词下可能先命中 DLC / 原声带，逐个看详情，取第一款真游戏
		for _, app := range apps {
			d, err := c.details(ctx, app.ID, "english")
			if err != nil {
				lastErr = err
				continue
			}
			if d == nil || strings.TrimSpace(d.Name) == "" {
				continue
			}
			return strings.TrimSpace(d.Name), nil
		}
	}
	return "", lastErr
}

// findApps 用单个关键词搜一次，返回所有名字对得上的候选（最多 3 个）。
func (c *SteamClient) findApps(ctx context.Context, kw string) ([]steamSearchItem, error) {
	items, err := c.search(ctx, kw, "schinese")
	if err != nil {
		return nil, err
	}
	return pickSteamApps(items, kw), nil
}

// pickSteamApp 从搜索结果里挑出与关键词对应的那一条。
//
// 绝不能「取第一条」：搜 PRAGMATA 时商店把《Psalm 5:9-13》排在了前面，
// 照单全收就会把别人家的简介和截图贴到这个游戏上。
func pickSteamApps(items []steamSearchItem, kw string) []steamSearchItem {
	const maxCandidates = 3
	var out []steamSearchItem
	for i := range items {
		it := items[i]
		if it.Type != "app" || it.ID <= 0 {
			continue
		}
		if !steamNameOKExact(kw, it.Name) {
			continue
		}
		out = append(out, it)
		if len(out) >= maxCandidates {
			break
		}
	}
	return out
}

// steamNameOKExact 判断商店名是否就是这个关键词对应的游戏。
//
// 拉丁关键词走统一的 nameMatches；中文关键词没法归一化比对，
// 退一步要求商店名包含关键词，且关键词不能短到失去意义
// （「鬼武者」可以，「匹诺」不行）。
func steamNameOKExact(kw, name string) bool {
	kw = strings.TrimSpace(kw)
	if !hasCJK(kw) {
		return nameMatches(kw, name)
	}
	// 港版/台版多用繁体（真・三國無双），而商店名往往是简体
	//（真・三国无双 起源），所以两边都先转简体再比。
	kw = ToSimplified(kw)
	name = ToSimplified(name)
	if len([]rune(kw)) < 3 {
		return false
	}
	return strings.Contains(name, kw)
}

// Lookup 按关键词取简介与截图。
//
// 中文名优先拿中文简介（l=schinese），拿不到再退英文；
// 截图无论语言都是同一批 path_full 地址。
func (c *SteamClient) Lookup(ctx context.Context, term string) (*Result, error) {
	if !c.Enabled() {
		return nil, nil
	}
	term = strings.TrimSpace(term)
	if len([]rune(term)) < 2 {
		return nil, nil
	}

	var d *steamAppData
	var lastErr error
	for _, kw := range steamKeywords(term) {
		apps, err := c.findApps(ctx, kw)
		if err != nil {
			lastErr = err
			continue
		}
		for _, app := range apps {
			got, err := c.details(ctx, app.ID, "schinese")
			if err != nil {
				lastErr = err
				continue
			}
			// 搜索命中不等于同一款游戏：详情返回的名字要再对一次。
			// 比对对象是本次用的关键词而不是整名——「鬼武者：劍之道」的商店名
			// 是「鬼武者 Way of the Sword」，拿整名去比永远不相等。
			if got == nil || !steamNameOKExact(kw, got.Name) {
				continue
			}
			d = got
			break
		}
		if d != nil {
			break
		}
	}
	if d == nil {
		return nil, lastErr
	}

	r := newResult()
	r.Source = SourceSteam
	r.setStr(FieldSummary, SourceSteam, &r.Summary, d.ShortDescription)
	r.setStr(FieldDeveloper, SourceSteam, &r.Developer, firstOf(d.Developers))
	r.setStr(FieldPublisher, SourceSteam, &r.Publisher, firstOf(d.Publishers))
	r.setStr(FieldReleaseDate, SourceSteam, &r.ReleaseDate, steamReleaseDate(d.ReleaseDate.Date))
	r.setStr(FieldBanner, SourceSteam, &r.Artwork.Banner, d.HeaderImage)
	if len(r.Genres) == 0 {
		for _, g := range d.Genres {
			if v := strings.TrimSpace(g.Description); v != "" {
				r.Genres = append(r.Genres, v)
			}
		}
		if len(r.Genres) > 0 {
			r.Sources[FieldGenres] = SourceSteam
		}
	}
	for _, s := range d.Screenshots {
		if len(r.Artwork.Screenshots) >= steamScreenshotLimit {
			break
		}
		if v := strings.TrimSpace(s.PathFull); v != "" {
			r.Artwork.Screenshots = append(r.Artwork.Screenshots, v)
		}
	}
	if len(r.Artwork.Screenshots) > 0 {
		r.Sources[FieldScreenshots] = SourceSteam
	}

	if r.IsEmpty() {
		return nil, nil
	}
	return r, nil
}

// ---------- 工具 ----------

func firstOf(list []string) string {
	for _, v := range list {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// steamReleaseDate 把商店的「23 Feb, 2024」/「即将推出」转成 YYYY-MM-DD。
// 解析不出来就原样返回空串，绝不去猜日期。
func steamReleaseDate(s string) string {
	s = strings.TrimSpace(s)
	months := map[string]string{
		"Jan": "01", "Feb": "02", "Mar": "03", "Apr": "04", "May": "05", "Jun": "06",
		"Jul": "07", "Aug": "08", "Sep": "09", "Oct": "10", "Nov": "11", "Dec": "12",
	}
	fields := strings.Fields(strings.ReplaceAll(s, ",", " "))
	if len(fields) != 3 {
		return ""
	}
	mon, ok := months[fields[1][:min(3, len(fields[1]))]]
	if !ok {
		return ""
	}
	day := fields[0]
	if len(day) == 1 {
		day = "0" + day
	}
	if len(fields[2]) != 4 {
		return ""
	}
	return fields[2] + "-" + mon + "-" + day
}

// steamKeywords 生成逐级放宽的搜索关键词。
//
// 「女神異聞錄5皇家版」在 Steam 的中文商店名是「女神异闻录5 皇家版」，
// 整串搜不到时退到「女神异闻录5」就有结果；带副标题的「鬼武者：劍之道」
// 同样要靠「鬼武者」才能命中。
func steamKeywords(term string) []string {
	term = strings.TrimSpace(term)
	if term == "" {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] || len([]rune(s)) < 2 {
			return
		}
		seen[s] = true
		out = append(out, s)
	}

	add(term)
	if simp := ToSimplified(term); simp != term {
		add(simp)
	}
	// 副标题：冒号、破折号、间隔号之后的都不带
	for _, sep := range []string{"：", ":", " - ", "—", "・", "|"} {
		for _, base := range []string{term, ToSimplified(term)} {
			if i := strings.Index(base, sep); i > 0 {
				add(base[:i])
			}
		}
	}
	// 去掉尾部的「皇家版」「重制版」这类版本词，取前 4~6 个字符
	for _, base := range []string{ToSimplified(term), term} {
		r := []rune(base)
		for _, n := range []int{6, 4, 3} {
			if len(r) > n {
				add(string(r[:n]))
			}
		}
	}
	return out
}
