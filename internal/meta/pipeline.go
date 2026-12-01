package meta

import (
	"context"
	"errors"
	"log"
	"os"
	"strings"
)

// Pipeline 元数据刮削流水线。
//
// 回退顺序（First match wins：每个字段首个填成功的源即被采用）：
//  1. gamelist  —— 本地 gamelist.xml，注入中文官方简介与中文译名（最高优先级）
//  2. bangumi   —— 中文在线源（免 Key）：简体中文名 / 中文简介 / 开发商 / 发行商 / 评分
//  3. titledb   —— Switch 专用：按 TitleID 精确匹配官方 eShop 名称 / 简介 / Banner / BoxArt
//  4. hasheous  —— 哈希匹配（仅 PS3 白名单平台），回填官方名称
//  5. rawg      —— 通用兜底：官方简介、发售日期、开发商/发行商、横版背景、截图
//  6. sgdb      —— SteamGridDB：补齐高清封面 / 透明 Logo / Hero 背景（不覆盖已有）
//
// 中文优先：gamelist 与 bangumi 都排在 TitleDB / RAWG 之前，因此有中文简介时
// 不会被英文数据顶替；只有中文源全部落空时才回退到英文源。
//
// 严格约束：PS4 / PS5 / Switch **不参与哈希计算**（见 HashingAllowed），
// 它们只走「规范化文件名 + (rawg-xxxx) 语义化标签」纯文件名匹配。
type Pipeline struct {
	cfg      Config
	gamelist *GamelistProvider
	titledb  *TitleDB
	bangumi  *BangumiClient
	hasheous *HasheousClient
	rawg     *RAWGClient
	steam    *SteamClient
	sgdb     *SGDBClient
}

// NewPipeline 构造流水线。cacheDir 用于 TitleDB 等大文件落盘缓存。
func NewPipeline(cfg Config, cacheDir string) *Pipeline {
	return &Pipeline{
		cfg:      cfg,
		gamelist: NewGamelistProvider(),
		titledb:  NewTitleDB(cfg, cacheDir),
		bangumi:  NewBangumiClient(cfg),
		hasheous: NewHasheousClient(cfg),
		rawg:     NewRAWGClient(cfg),
		steam:    NewSteamClient(cfg),
		sgdb:     NewSGDBClient(cfg),
	}
}

// Config 返回当前配置
func (p *Pipeline) Config() Config { return p.cfg }

// OnlineEnabled 是否有任何在线源可用
func (p *Pipeline) OnlineEnabled() bool {
	if p == nil || !p.cfg.Enabled {
		return false
	}
	return p.rawg.Enabled() || p.sgdb.Enabled() || p.bangumi.Enabled() ||
		p.steam.Enabled() || p.hasheous.Enabled() || len(p.cfg.SwitchTitleDBURLs) > 0
}

// Scrape 对单个目标执行完整回退流水线。
//
// scanRoot 为该文件所属扫描根目录（用于就近查找 gamelist.xml），可为空。
// 返回的 Result 可能为空（各源均未命中），但 err 只表示「出现了非致命错误」，
// 调用方应把 Result 落库、把 err 记日志即可，绝不能因此中断扫描。
func (p *Pipeline) Scrape(ctx context.Context, t Target, scanRoot string) (*Result, error) {
	if p == nil {
		return nil, nil
	}
	out := newResult()
	var errs []error

	// ---- 0) Overdrive 本地离线元数据（零网络 / 零延迟 / 免 Key）----
	//
	// config/overdrive_games/{TitleID}.json 是随仓库分发的官方素材整理结果，
	// 命中后若已具备「简介 + 封面」就直接短路，后续所有在线源都不再请求——
	// 这正是 Overdrive 客户端需要的「秒开」体验。
	if p.cfg.OverdriveDir != "" {
		var od *Result
		if t.TitleID != "" {
			od = overdriveAsResult(p.cfg.OverdriveDir, t.TitleID)
		}
		// TitleID 未命中时按名称回退：同一游戏在不同区的编号并不相同
		// （港版 PPSA26397 vs 欧美版 PPSA20397），只按 ID 匹配会整片落空。
		if od == nil {
			name := strings.TrimSpace(t.GameName)
			if name != "" && !strings.EqualFold(name, t.TitleID) {
				od = overdriveAsResultByName(p.cfg.OverdriveDir, name, t.Platform)
			}
		}
		if od != nil {
			out.Merge(od)
			if out.Summary != "" && out.Artwork.Cover != "" {
				return out, nil
			}
		}
	}

	// ---- 1) 本地 gamelist.xml（中文优先，离线可用）----
	if p.gamelist != nil {
		if gl, err := p.gamelist.Lookup(ctx, t, scanRoot); err != nil {
			errs = append(errs, err)
		} else if gl != nil {
			out.Merge(gl)
		}
	}

	if !p.cfg.Enabled {
		return out, errors.Join(errs...)
	}

	// ---- 2) Bangumi 中文元数据（免 Key；中文简介优先于英文源）----
	// 排在 TitleDB / RAWG 之前，确保中文名与中文简介不会被英文数据顶替。
	// 仅在「尚无简介」时检索，避免对已有中文本地简介的记录做无谓请求。
	// 封面此处先不合并，留给 RAWG / SteamGridDB 优先，最后再兜底（见函数末尾）。
	var bg *Result
	if p.bangumi.Enabled() && out.Summary == "" {
		if kws := bangumiKeywords(t, out); len(kws) > 0 {
			res, err := p.bangumi.Lookup(ctx, kws)
			if err != nil {
				errs = append(errs, err)
			} else if res != nil {
				bg = res
				cover := res.Artwork.Cover
				res.Artwork.Cover = ""
				out.Merge(res)
				res.Artwork.Cover = cover
			}
		}
	}

	// ---- 3) Switch TitleDB（仅 Switch，按 TitleID 精确匹配官方数据）----
	if strings.EqualFold(t.Platform, "switch") && t.TitleID != "" && p.titledb != nil {
		if m, err := p.titledb.Lookup(ctx, []string{t.TitleID}); err != nil {
			errs = append(errs, err)
		} else if e, ok := m[normalizeTitleID(t.TitleID)]; ok {
			out.Merge(e.ToResult())
		}
	}

	// ---- 4) 哈希匹配（仅白名单平台；PS4/PS5/Switch 严禁哈希）----
	// 已有 (rawg-xxxx) 内联 ID 时跳过，避免无谓的整文件哈希。
	if t.ProviderID == 0 && HashingAllowed(t.Platform) && strings.TrimSpace(t.FilePath) != "" {
		p.hashMatch(ctx, t, out, &errs)
	}

	// ---- 5) RAWG 官方元数据（英文兜底）----
	//
	// RAWG 只认拉丁文标题：库里「匹诺曹的谎言」「鬼武者：劍之道」这类纯中文名
	// 直接拿去做关键词，返回的全是无关条目。所以先联网把中文名解析成英文名
	// （Bangumi 的原始名 → Steam 商店的英文名），再交给 RAWG。
	var latinName string
	if p.rawg.Enabled() {
		latinName = p.resolveLatinName(ctx, t, out, bg, &errs)
		var rg *Result
		var err error
		if t.ProviderID > 0 {
			rg, err = p.rawg.FetchByID(ctx, t.ProviderID)
			if err != nil {
				errs = append(errs, err)
			}
		}
		if rg == nil {
			rg, err = p.rawg.Search(ctx, latinName, t.Platform)
			if err != nil {
				errs = append(errs, err)
			}
		}
		if rg != nil {
			out.Merge(rg)
		}
	}

	// ---- 5.5) Steam 商店补简介与游戏内截图 ----
	//
	// 排在 RAWG 之后：中文名游戏 RAWG 命中不了，这里按同一套关键词再试一次。
	// 只在「还缺简介或还缺截图」时才请求，避免每次都多打两个接口。
	if p.steam.Enabled() && (out.Summary == "" || len(out.Artwork.Screenshots) == 0) {
		if st, err := p.steam.Lookup(ctx, latinName); err != nil {
			errs = append(errs, err)
		} else if st != nil {
			out.Merge(st)
		}
	}

	// ---- 6) SteamGridDB 素材补齐（只填空缺字段）----
	if p.sgdb.Enabled() {
		if name := searchName(out, t); name != "" {
			sg, err := p.sgdb.FetchForName(ctx, name)
			if err != nil {
				errs = append(errs, err)
			} else if sg != nil {
				out.Merge(sg)
			}
		}
	}

	// 封面兜底：RAWG / SteamGridDB 均未提供封面时，采用 Bangumi 的竖版封面
	// （RAWG 本身没有竖版封面，只有 16:9 背景图，因此这条兜底比过去更常命中）
	if out.Artwork.Cover == "" && bg != nil && bg.Artwork.Cover != "" {
		out.Artwork.Cover = bg.Artwork.Cover
		out.Sources[FieldCover] = SourceBangumi
	}

	return out, errors.Join(errs...)
}

// bangumiKeywords 组装用于 Bangumi 检索的关键词（按优先级，并追加繁转简变体）。
//
// 港版 / 台版游戏名多为繁体（如「戰神」「最後生還者」），而 Bangumi 以简体为主，
// 因此先试原始名，再试简体名，任一命中即返回。
func bangumiKeywords(t Target, out *Result) []string {
	base := []string{t.GameName, out.Title, out.NameCN}

	var kws []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		kws = append(kws, s)
	}

	for _, s := range base {
		add(s)
	}
	for _, s := range base {
		if simp := ToSimplified(s); simp != s {
			add(simp)
		}
	}
	return kws
}

// searchName 选择用于在线检索的名称。
//
// RAWG 与 SteamGridDB 都只认拉丁字母标题：拿「剑星」「ゼルダの伝説」去搜，
// 返回的是一堆无关条目，按名称比对又全部落空。所以优先取能归一化成拉丁
// 字母的那个名字（通常是文件名里的原名或官方英文名）。
func searchName(out *Result, t Target) string {
	for _, s := range []string{out.Title, t.GameName, out.NameCN} {
		if s = strings.TrimSpace(s); s != "" && normalizeName(s) != "" && !hasCJK(s) {
			return s
		}
	}
	return ""
}

// resolveLatinName 为一个可能是中文的标题解析出可检索的拉丁名。
//
// RAWG 的检索只认拉丁文：把「匹诺曹的谎言」原样送去，返回的是完全无关的条目
// （再被 nameMatches 全部拒掉）。所以按代价从低到高试：
//  1. 已经能用的拉丁名（文件解析出的英文名等）——直接返回，零请求
//  2. Bangumi 原始名里的拉丁片段（「鬼武者 Way of the Sword」→ Way of the Sword）
//  3. Steam 商店：中文关键词 → App → l=english 的官方英文名
//
	// 全都失败时返回原中文名，让调用方自己决定要不要试。
func (p *Pipeline) resolveLatinName(ctx context.Context, t Target, out, bg *Result, errs *[]error) string {
	if latin := searchName(out, t); latin != "" {
		return latin
	}
	raw := rawName(out, t)
	if raw == "" {
		return ""
	}
	// 解析结果打一行日志：中文名换成英文名这一步最难排查，
	// 出错时（比如把别的游戏当成自己）全靠这行定位。
	resolved := ""
	if bg != nil {
		resolved = latinPart(bg.TitleOriginal)
	}
	if resolved == "" && p.steam.Enabled() {
		en, err := p.steam.EnglishName(ctx, raw)
		if err != nil {
			*errs = append(*errs, err)
		}
		resolved = strings.TrimSpace(en)
	}
	if resolved == "" {
		return raw
	}
	log.Printf("[Meta] 中文名解析: %q -> %q", raw, resolved)
	return resolved
}

// rawName 取标题里第一个非空的名字，不论语言（中文也要，Steam 能搜）。
func rawName(out *Result, t Target) string {
	for _, s := range []string{out.Title, t.GameName, out.NameCN} {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}

// hashMatch 计算文件哈希并交给 Hasheous 匹配官方名称。
func (p *Pipeline) hashMatch(ctx context.Context, t Target, out *Result, errs *[]error) {
	hashes, err := ComputeFileHashes(ctx, t.FilePath)
	if err != nil {
		*errs = append(*errs, err)
		return
	}
	if hashes.Empty() {
		return
	}
	log.Printf("[Meta] 哈希匹配 %s (%s) md5=%s", t.GameName, t.Platform, truncate(hashes.MD5, 12))

	if p.hasheous.Enabled() {
		if res, err := p.hasheous.Lookup(ctx, hashes); err != nil {
			*errs = append(*errs, err)
		} else if res != nil {
			out.Merge(res)
		}
	}
}

// SGDBEnabled 是否配置了 SteamGridDB（批量补 Hero 图需要它）
func (p *Pipeline) SGDBEnabled() bool {
	return p != nil && p.sgdb.Enabled()
}

// FetchHero 按游戏名从 SteamGridDB 取一张 16:9 横版 Hero 背景图。
//
// 仅用于「批量补 Hero 图」功能：SteamGridDB 只提供图片，不返回任何文字，
// 因此这里只取 Artwork.Hero，不触碰其他字段。
func (p *Pipeline) FetchHero(ctx context.Context, name string) (string, error) {
	if p == nil || !p.sgdb.Enabled() {
		return "", errors.New("未配置 SteamGridDB API Key")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil
	}
	res, err := p.sgdb.FetchForName(ctx, name)
	if err != nil {
		return "", err
	}
	if res == nil {
		return "", nil
	}
	return strings.TrimSpace(res.Artwork.Hero), nil
}

// FetchCoverBytes 按名称从 SteamGridDB 取一张 2:3 竖版封面并下载为字节流。
//
// 与 FetchHero 的区别：这里返回图片本身，供上层直接落盘缓存。
// 未配置 Key、未命中或下载失败时返回 (nil, nil)，调用方继续走降级链路。
func (p *Pipeline) FetchCoverBytes(ctx context.Context, name string) ([]byte, error) {
	if p == nil || !p.sgdb.Enabled() {
		return nil, errors.New("未配置 SteamGridDB API Key")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, nil
	}
	res, err := p.sgdb.FetchForName(ctx, name)
	if err != nil || res == nil {
		return nil, err
	}
	u := strings.TrimSpace(res.Artwork.Cover)
	if u == "" {
		return nil, nil
	}
	data, err := FetchImage(ctx, p.cfg, u)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// FetchImage 下载一张图片（供上层把刮削到的封面缓存到本地封面目录复用）。
// 返回的数据已校验确为图片格式。
func FetchImage(ctx context.Context, cfg Config, rawURL string) ([]byte, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, errors.New("空图片地址")
	}
	if strings.HasPrefix(rawURL, "file://") {
		return os.ReadFile(strings.TrimPrefix(rawURL, "file://"))
	}
	if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
		return nil, errors.New("不支持的图片地址协议")
	}
	return downloadImage(ctx, newHTTPClient(cfg.Timeout), rawURL)
}

// Status 返回刮削能力状态（供设置界面回显，凭证一律脱敏）
func (p *Pipeline) Status() map[string]any {
	if p == nil {
		return map[string]any{"enabled": false}
	}
	sources := []map[string]any{
		{"id": string(SourceGamelist), "name": "本地 gamelist.xml（中文优先）", "enabled": true, "free": true},
		{"id": string(SourceBangumi), "name": "Bangumi 番组计划（免 Key，中文简介）",
			"enabled": p.bangumi.Enabled(), "free": true},
		{"id": string(SourceTitleDB), "name": "Switch TitleDB（免 Key，首次下载约 90MB）",
			"enabled": p.cfg.TitleDBEnabled, "free": true},
		{"id": string(SourceHasheous), "name": "Hasheous（免 Key，仅 PS3 哈希）",
			"enabled": p.hasheous.Enabled(), "free": true},
		{"id": string(SourceRAWG), "name": "RAWG Database（官方元数据兜底）",
			"enabled": p.rawg.Enabled(), "free": false},
		{"id": string(SourceSGDB), "name": "SteamGridDB（高清素材）",
			"enabled": p.sgdb.Enabled(), "free": false},
	}

	return map[string]any{
		"enabled":          p.cfg.Enabled,
		"online_enabled":   p.OnlineEnabled(),
		"rawg_configured":  p.rawg.Enabled(),
		"sgdb_configured":  p.sgdb.Enabled(),
		"bangumi_enabled":  p.bangumi.Enabled(),
		"rawg_key":         Mask(p.cfg.RAWGAPIKey),
		"sgdb_key":         Mask(p.cfg.SteamGridDBKey),
		"concurrency":      p.cfg.Concurrency,
		"priority":         []string{"gamelist", "bangumi", "titledb", "hasheous", "rawg", "sgdb"},
		"hash_platforms":   []string{"ps3"},
		"chinese_sources":  []string{"gamelist", "bangumi", "titledb"},
		"no_key_available": p.bangumi.Enabled() || p.hasheous.Enabled() || p.cfg.TitleDBEnabled,
		"sources":          sources,
	}
}
