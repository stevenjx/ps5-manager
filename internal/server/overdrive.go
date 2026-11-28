package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"ps5-manager/internal/fsprobe"
	"ps5-manager/internal/installer"
	"ps5-manager/internal/meta"
	"ps5-manager/internal/store"
)

// Overdrive 专属协议（本地商店 API v2）。
//
// Overdrive 已不再是在线商店：它只展示「局域网 NAS 上真的有的 PS5 / PS4 游戏」，
// 选中后直接从本服务拉取 PKG 并交给主机安装。因此这一组接口就是商店的全部数据源：
//
//	GET /api/overdrive/ping                探活 + 库统计（秒回，不查库）
//	GET /api/overdrive/manifest            完整商品清单（卡片 / Spotlight / 筛选所需字段）
//	GET /api/overdrive/games/{title_id}    单款详情（长简介、截图、包清单）
//	GET /api/overdrive/releases/{title_id} 直装地址（本体 → 补丁 → DLC）
//	GET /api/overdrive/cover/{pkg_id}      竖版封面
//	GET /api/overdrive/icon/{pkg_id}       方形图标
//	GET /api/overdrive/art/{pkg_id}?kind=  高清素材（hero / logo / banner / screenshot）
//
// 约定：
//   - 只输出 PS5 / PS4；PS3 与 Switch 在任何入口都不可见（白名单 overdrivePlatforms）
//   - 全部只读，无鉴权、无副作用
//   - 素材地址一律返回**相对路径**，由客户端拼上自己实际连通的 host（Docker 桥接下最可靠）
//   - 下载地址返回**绝对路径**，因为 PS5 的下载器需要完整 URL
const (
	overdriveServiceName = "ps5-manager"
	// overdriveAPIVersion 协议版本。客户端据此判断字段是否齐全。
	overdriveAPIVersion = 2
)

// overdrivePlatforms Overdrive 可见的平台白名单。
var overdrivePlatforms = map[string]bool{"PS5": true, "PS4": true}

// overdrivePlatformAllowed 判断某个平台是否对 Overdrive 可见。
func overdrivePlatformAllowed(platform string) bool {
	return overdrivePlatforms[strings.ToUpper(strings.TrimSpace(platform))]
}

// CORS 全局跨域中间件。
//
// 放在最外层：Overdrive 的网页端 / 其他前端可以直接调用这些只读接口，
// 同时把 Range 相关的响应头暴露出去，否则浏览器端做分片下载时读不到。
func CORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS, HEAD")
		h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization, Range, If-Range, If-None-Match")
		h.Set("Access-Control-Expose-Headers",
			"Content-Length, Content-Range, Accept-Ranges, Content-Disposition, ETag")
		h.Set("Access-Control-Max-Age", "86400")

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// registerOverdriveRoutes 注册 Overdrive 专属接口。
func (h *ServerHandler) registerOverdriveRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/overdrive/ping", h.handleOverdrivePing)
	mux.HandleFunc("/api/overdrive/manifest", h.handleOverdriveManifest)
	mux.HandleFunc("/api/overdrive/commands", h.handleOverdriveCommands)
	mux.HandleFunc("/api/overdrive/games/", h.handleOverdriveGame)
	mux.HandleFunc("/api/overdrive/releases/", h.handleOverdriveReleases)
	mux.HandleFunc("/api/overdrive/cover/", h.handleOverdriveCover)
	mux.HandleFunc("/api/overdrive/icon/", h.handleOverdriveIcon)
	mux.HandleFunc("/api/overdrive/art/", h.handleOverdriveArt)
}

// handleOverdriveCommands 主机端来领取「网页上点了安装」的命令。
//
// 破解后的 PS5 不在局域网监听端口，服务端推不进去，只能反过来让主机来取。
// 按调用方 IP 匹配：同一条命令只会被同一台主机领一次。
func (h *ServerHandler) handleOverdriveCommands(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if ip == "" {
		writeTVJSON(w, map[string]any{"command": nil})
		return
	}
	cmd := installer.DefaultCommands.Take(ip)
	if cmd == nil {
		writeTVJSON(w, map[string]any{"command": nil})
		return
	}
	writeTVJSON(w, map[string]any{
		"command": map[string]any{
			"id":       cmd.ID,
			"task_id":  cmd.TaskID,
			"title_id": cmd.TitleID,
			"title":    cmd.Title,
			"game_id":  cmd.GameID,
		},
	})
}

// serviceName 对外展示的服务名（容器里 hostname 通常是一串随机 ID，用 OVERDRIVE_NAME 覆盖）。
func (h *ServerHandler) serviceName() string {
	if name := strings.TrimSpace(h.cfg.Name); name != "" {
		return name
	}
	if host, err := os.Hostname(); err == nil && strings.TrimSpace(host) != "" {
		return strings.TrimSpace(host)
	}
	return "NAS"
}

// handleOverdrivePing 秒级探活：不查库、不读盘，只回服务身份、库统计与时间。
func (h *ServerHandler) handleOverdrivePing(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	writeTVJSON(w, map[string]any{
		"ok":            true,
		"service":       overdriveServiceName,
		"api":           overdriveAPIVersion,
		"version":       "2",
		"name":          h.serviceName(),
		"time":          time.Now().Format(time.RFC3339),
		"elapsed":       time.Since(start).String(),
		"platform":      []string{"PS5", "PS4"},
		"games":         h.odGames.Load(),
		"manifest_path": "/api/overdrive/manifest",
		"http_port":     h.cfg.Port,
	})
}

// odGame manifest 中的一款游戏。字段命名与 Overdrive 的卡片 / 详情页一一对应。
type odGame struct {
	ID     string `json:"id"`      // TitleID，Overdrive 用它做主键
	GameID int64  `json:"game_id"` // 本体记录的数据库 ID，用于拼素材地址
	Title  string `json:"title"`
	// OriginalTitle 是未经中文刮削的原始标题（文件名 / PKG 内的 TITLE）。
	// Overdrive 用它把不同区的版本匹配到同一份本地游戏介绍。
	OriginalTitle string `json:"original_title,omitempty"`
	Platform      string `json:"platform"` // PS5 / PS4

	Version   string `json:"version,omitempty"`
	Region    string `json:"region,omitempty"`
	SizeBytes int64  `json:"size_bytes"` // 全部包合计（安装占用）
	BaseSize  int64  `json:"base_size"`  // 本体大小

	// 素材地址（相对路径）。客户端拼上实际连通的 host。
	CoverURL    string   `json:"cover_url"`
	IconURL     string   `json:"icon_url,omitempty"`
	HeroURL     string   `json:"hero_url,omitempty"`
	LogoURL     string   `json:"logo_url,omitempty"`
	BannerURL   string   `json:"banner_url,omitempty"`
	Screenshots []string `json:"screenshots,omitempty"`

	ReleaseDate string   `json:"release_date,omitempty"`
	Year        int      `json:"year,omitempty"`
	Rating      int      `json:"rating,omitempty"` // 0..100
	Developer   string   `json:"developer,omitempty"`
	Publisher   string   `json:"publisher,omitempty"`
	Genres      []string `json:"genres,omitempty"`
	Summary     string   `json:"summary,omitempty"` // 首段，卡片 / Spotlight 用
	About       []string `json:"about,omitempty"`   // 全部段落，详情页用

	PackageCount int    `json:"package_count"`
	HasPatch     bool   `json:"has_patch"`
	HasDLC       bool   `json:"has_dlc"`
	ContentID    string `json:"content_id,omitempty"`
	UpdatedAt    string `json:"updated_at,omitempty"`
}

// odManifest 在库游戏清单。
type odManifest struct {
	Service     string   `json:"service"`
	API         int      `json:"api"`
	Name        string   `json:"name"`
	GeneratedAt string   `json:"generated_at"`
	Count       int      `json:"count"`
	TotalBytes  int64    `json:"total_bytes"`
	Games       []odGame `json:"games"`
}

// handleOverdriveManifest 返回 NAS 上实际拥有的 PS5 / PS4 游戏清单。
//
// 这是 Overdrive 唯一的商品来源：卡片、Spotlight、筛选、搜索全部基于它。
// 因此这里一次性给足展示字段（封面 / Hero / Logo / 截图 / 类型 / 评分 / 简介），
// 客户端打开首页不需要再逐条请求详情。
//
// 只列「本体」；补丁与 DLC 通过 has_patch / has_dlc 与 package_count 表达。
func (h *ServerHandler) handleOverdriveManifest(w http.ResponseWriter, r *http.Request) {
	platform := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("platform")))
	games, err := h.store.GetGames("")
	if err != nil {
		writeTVJSONStatus(w, http.StatusInternalServerError, map[string]any{
			"error": "db_error", "message": err.Error(),
		})
		return
	}

	rows, err := h.store.ListPackageRows()
	if err != nil {
		writeTVJSONStatus(w, http.StatusInternalServerError, map[string]any{
			"error": "db_error", "message": err.Error(),
		})
		return
	}
	existing := existingPackageIDs(rows)

	// 按 TitleID 聚合：包数量、总容量、补丁 / DLC 标记。
	// 只统计真实存在的文件——外接盘拔掉后，对应的游戏不应继续出现在商店里。
	type aggregate struct {
		count    int
		total    int64
		hasPatch bool
		hasDLC   bool
	}
	agg := make(map[string]*aggregate, len(games))
	for i := range rows {
		p := rows[i]
		if !existing[p.ID] || p.TitleID == "" {
			continue
		}
		item := agg[p.TitleID]
		if item == nil {
			item = &aggregate{}
			agg[p.TitleID] = item
		}
		item.count++
		item.total += p.FileSize
		switch strings.ToLower(strings.TrimSpace(p.Category)) {
		case "patch":
			item.hasPatch = true
		case "dlc":
			item.hasDLC = true
		}
	}

	// 批量取元数据，避免 N+1。
	baseIDs := make([]int64, 0, len(games))
	for i := range games {
		if existing[games[i].ID] {
			baseIDs = append(baseIDs, games[i].ID)
		}
	}
	metaMap, _ := h.store.GetMetaForIDs(baseIDs)

	out := odManifest{
		Service:     overdriveServiceName,
		API:         overdriveAPIVersion,
		Name:        h.serviceName(),
		GeneratedAt: time.Now().Format(time.RFC3339),
		Games:       make([]odGame, 0, len(games)),
	}
	seen := make(map[string]bool, len(games))

	for i := range games {
		g := games[i]
		if !overdrivePlatformAllowed(g.Platform) || g.TitleID == "" {
			continue
		}
		if platform != "" && platform != "ALL" && strings.ToUpper(g.Platform) != platform {
			continue
		}
		// 本体文件必须真的在盘上；同 TitleID 只保留第一条。
		if !existing[g.ID] || seen[g.TitleID] {
			continue
		}
		seen[g.TitleID] = true

		item := agg[g.TitleID]
		entry := odGame{
			ID:            g.TitleID,
			GameID:        g.ID,
			Title:         firstNonEmpty(g.DisplayName, g.Title, g.TitleID),
			OriginalTitle: g.Title,
			Platform:      strings.ToUpper(g.Platform),
			Version:       g.Version,
			Region:        g.Region,
			SizeBytes:     g.FileSize,
			BaseSize:      g.FileSize,
			CoverURL:      h.odCoverURL(g.ID),
			IconURL:       h.odIconURL(g.ID),
			ContentID:     g.ContentID,
			PackageCount:  1,
			UpdatedAt:     g.UpdatedAt.Format(time.RFC3339),
		}
		if item != nil {
			entry.PackageCount = item.count
			entry.SizeBytes = item.total
			entry.HasPatch = item.hasPatch
			entry.HasDLC = item.hasDLC
		}
		// 离线介绍优先：即使从没跑过刮削，也能拿到简介 / 封面 / 评分。
		page := h.odOfflineMetaAny(g.TitleID, g.Title, g.DisplayName, g.Platform)
		applyODMeta(&entry, metaMap[g.ID], page, h, false)
		out.Games = append(out.Games, entry)
		out.TotalBytes += entry.SizeBytes
	}

	// 名称排序：客户端还会按自己的规则再排，这里保证同一份库每次输出顺序稳定。
	sort.SliceStable(out.Games, func(i, j int) bool {
		return strings.ToLower(out.Games[i].Title) < strings.ToLower(out.Games[j].Title)
	})
	out.Count = len(out.Games)
	h.odGames.Store(int64(out.Count))

	// 内容摘要：清单没变就让客户端继续用自己缓存的那份。
	// 上千款游戏的清单有几 MB，PS5 每次启动都重下一遍纯属浪费。
	etag := odManifestETag(out.Name, out.Games)
	w.Header().Set("ETag", etag)
	if odEtagMatches(r.Header.Get("If-None-Match"), etag) {
		// 304 必须带上与 200 相同的校验头，否则客户端会把它当成不可缓存。
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusNotModified)
		return
	}

	writeTVJSON(w, out)
}

// odManifestETag 清单的弱校验值。
//
// 只摘要真正会变的部分：服务名 + 游戏数组。generated_at 每次请求都不同，
// 若把它算进去，客户端永远命中不了，等于没做缓存。
//
// 用弱校验（W/）是因为同一份内容在不同时间输出只差时间戳，
// 语义上并不表示字节完全一致。
func odManifestETag(name string, games []odGame) string {
	payload, err := json.Marshal(games)
	if err != nil {
		return ""
	}
	sum := sha256.New()
	sum.Write([]byte(name))
	sum.Write([]byte{'\n'})
	sum.Write(payload)
	return `W/"` + hex.EncodeToString(sum.Sum(nil)[:16]) + `"`
}

// odEtagMatches 判断 If-None-Match 是否命中当前 ETag。
//
// 只处理本服务自己发出的形式：可带 W/ 前缀、可逗号分隔多个、可为 *。
// 弱比较按 RFC 9110 忽略 W/ 前缀，因此两边都先剥掉再比。
func odEtagMatches(header, etag string) bool {
	if header == "" || etag == "" {
		return false
	}
	want := strings.TrimPrefix(strings.TrimSpace(etag), "W/")
	for _, raw := range strings.Split(header, ",") {
		candidate := strings.TrimSpace(raw)
		if candidate == "*" {
			return true
		}
		if strings.TrimPrefix(candidate, "W/") == want {
			return true
		}
	}
	return false
}

// odOfflineMeta 读取 config/overdrive_games/ 里的离线介绍（支持港 / 欧 / 美跨区匹配）。
//
// 这条路径不依赖刮削流水线是否跑过：Overdrive 需要的简介与截图本来就随仓库分发，
// 直接按「TitleID → 标题 + 平台 → 核心标题 + 平台」匹配即可，零网络、零等待。
func (h *ServerHandler) odOfflineMeta(titleID, title, platform string) *store.Meta {
	if strings.TrimSpace(titleID) == "" && strings.TrimSpace(title) == "" {
		return nil
	}
	if strings.TrimSpace(h.cfg.ConfigDir) == "" {
		return nil
	}
	m, ok := meta.LookupOverdriveGameFor(h.cfg.ConfigDir, titleID, title, platform)
	if !ok {
		return nil
	}
	return m
}

// odOfflineMetaAny 先按原始标题匹配，再按展示名补一次。
//
// 文件名只有编号（PPSA26397.pkg）而 PKG 里读不到 TITLE 时，标题可能就是编号本身，
// 这时展示名才是唯一可用的线索。
func (h *ServerHandler) odOfflineMetaAny(titleID, title, displayName, platform string) *store.Meta {
	if m := h.odOfflineMeta(titleID, title, platform); m != nil {
		return m
	}
	if dn := strings.TrimSpace(displayName); dn != "" && !strings.EqualFold(dn, strings.TrimSpace(title)) {
		return h.odOfflineMeta("", dn, platform)
	}
	return nil
}

// mergeODMeta 合并离线介绍与库内刮削结果：离线优先，刮削补空。
//
// 离线数据来自 Overdrive 的官方素材整理，段落与截图最完整；
// 刮削可能补出中文简介或更多截图，所以按「谁的段落 / 截图更多」取更全的一方。
func mergeODMeta(page, m *store.Meta) *store.Meta {
	if page == nil {
		return m
	}
	if m == nil {
		return page
	}
	out := *page
	if len(splitParagraphs(m.Summary)) > len(splitParagraphs(page.Summary)) {
		out.Summary = m.Summary
	}
	if len(m.Screenshots) > len(out.Screenshots) {
		out.Screenshots = m.Screenshots
	}
	if out.Developer == "" {
		out.Developer = m.Developer
	}
	if out.Publisher == "" {
		out.Publisher = m.Publisher
	}
	if out.ReleaseDate == "" {
		out.ReleaseDate = m.ReleaseDate
	}
	if len(out.Genres) == 0 {
		out.Genres = m.Genres
	}
	if out.Rating == 0 {
		out.Rating = m.Rating
	}
	if out.Hero == "" {
		out.Hero = m.Hero
	}
	if out.Logo == "" {
		out.Logo = m.Logo
	}
	if out.Banner == "" {
		out.Banner = m.Banner
	}
	if out.Cover == "" {
		out.Cover = m.Cover
	}
	return &out
}

// applyODMeta 把简介 / 截图 / 榜单字段填进 manifest 条目。
//
// page 是离线介绍（可为 nil），m 是库内刮削结果（可为 nil）：两者合并后再写入，
// 因此即使一次刮削都没跑过，Overdrive 也能拿到完整的简介与截图。
//
// 图片一律改写成素材代理地址：PS5 只需要访问 NAS 的 8280 端口，
// 不依赖第三方 CDN 的可达性与防盗链策略（素材由 NAS 缓存）。
func applyODMeta(entry *odGame, m, page *store.Meta, h *ServerHandler, full bool) {
	src := mergeODMeta(page, m)
	if src == nil {
		return
	}
	if len(src.Genres) > 0 {
		entry.Genres = append([]string(nil), src.Genres...)
	}
	if src.Developer != "" {
		entry.Developer = src.Developer
	}
	if src.Publisher != "" {
		entry.Publisher = src.Publisher
	}
	if src.ReleaseDate != "" {
		entry.ReleaseDate = src.ReleaseDate
	}
	entry.Year = src.ReleaseYear()
	if src.Rating > 0 {
		entry.Rating = int(src.Rating + 0.5)
	}
	// 清单只带首段简介：完整段落与截图放进详情接口。
	// 这样 1000+ 款游戏的清单也不会撑爆客户端的单次响应上限（4 MiB）。
	if about := splitParagraphs(src.Summary); len(about) > 0 {
		entry.Summary = about[0]
		if full {
			entry.About = about
		}
	}
	if strings.TrimSpace(src.Hero) != "" {
		entry.HeroURL = h.odArtURL(entry.GameID, "hero", -1)
	}
	if strings.TrimSpace(src.Logo) != "" {
		entry.LogoURL = h.odArtURL(entry.GameID, "logo", -1)
	}
	if full {
		if strings.TrimSpace(src.Banner) != "" {
			entry.BannerURL = h.odArtURL(entry.GameID, "banner", -1)
		}
		for index := range src.Screenshots {
			if index >= 12 {
				break
			}
			entry.Screenshots = append(entry.Screenshots, h.odArtURL(entry.GameID, "screenshot", index))
		}
	}
}

// splitParagraphs 把刮削流水线里用空行连接的多段简介拆回段落数组。
func splitParagraphs(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	parts := strings.Split(text, "\n\n")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// handleOverdriveGame 单款详情：与 manifest 条目同构，额外带包清单。
//
// 路径：GET /api/overdrive/games/{title_id}
func (h *ServerHandler) handleOverdriveGame(w http.ResponseWriter, r *http.Request) {
	titleID := odTitleIDFromPath(r.URL.Path, "/api/overdrive/games/")
	if titleID == "" {
		writeTVJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "missing_title_id"})
		return
	}

	pkgs, err := h.store.GetPackagesByTitleID(titleID)
	if err != nil {
		writeTVJSONStatus(w, http.StatusInternalServerError, map[string]any{
			"error": "db_error", "message": err.Error(),
		})
		return
	}
	if len(pkgs) == 0 || !overdrivePlatformAllowed(pkgs[0].Platform) {
		writeTVJSONStatus(w, http.StatusNotFound, map[string]any{"error": "not_found", "title_id": titleID})
		return
	}

	base := pkgs[0]
	for _, p := range pkgs {
		if strings.EqualFold(strings.TrimSpace(p.Category), "game") {
			base = p
			break
		}
	}

	entry := odGame{
		ID:            base.TitleID,
		GameID:        base.ID,
		Title:         firstNonEmpty(base.DisplayName, base.Title, base.TitleID),
		OriginalTitle: base.Title,
		Platform:      strings.ToUpper(base.Platform),
		Version:       base.Version,
		Region:        base.Region,
		CoverURL:      h.odCoverURL(base.ID),
		IconURL:       h.odIconURL(base.ID),
		ContentID:     base.ContentID,
		PackageCount:  len(pkgs),
		UpdatedAt:     base.UpdatedAt.Format(time.RFC3339),
	}
	for i := range pkgs {
		p := pkgs[i]
		if p.FilePath != "" {
			if _, err := fsprobe.Stat(p.FilePath); err != nil {
				continue
			}
		}
		entry.SizeBytes += p.FileSize
		if strings.EqualFold(strings.TrimSpace(p.Category), "game") {
			entry.BaseSize = p.FileSize
		}
		switch strings.ToLower(strings.TrimSpace(p.Category)) {
		case "patch":
			entry.HasPatch = true
		case "dlc":
			entry.HasDLC = true
		}
	}
	var dbMeta *store.Meta
	if m, mErr := h.store.GetMeta(base.ID); mErr == nil {
		dbMeta = m
	}
	applyODMeta(&entry, dbMeta, h.odOfflineMetaAny(base.TitleID, base.Title, base.DisplayName, base.Platform), h, true)

	writeTVJSON(w, map[string]any{
		"service":  overdriveServiceName,
		"api":      overdriveAPIVersion,
		"game":     entry,
		"releases": h.odReleases(r, pkgs),
	})
}

// odRelease 一个可直装的包（本体 / 补丁 / DLC）。
type odRelease struct {
	ID        int64  `json:"id"`
	Kind      string `json:"kind"` // base | patch | dlc
	Title     string `json:"title"`
	TitleID   string `json:"title_id"`
	ContentID string `json:"content_id,omitempty"`
	Version   string `json:"version,omitempty"`
	SizeBytes int64  `json:"size_bytes"`
	Filename  string `json:"filename"`
	URL       string `json:"url"`
}

// handleOverdriveReleases 输出某款游戏的 Overdrive 直装 Release 数组。
//
// 路径：GET /api/overdrive/releases/{title_id}
// 顺序固定为「本体 → 补丁 → DLC」，与 PS5 安装服务要求的顺序一致。
func (h *ServerHandler) handleOverdriveReleases(w http.ResponseWriter, r *http.Request) {
	titleID := odTitleIDFromPath(r.URL.Path, "/api/overdrive/releases/")
	if titleID == "" {
		writeTVJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "missing_title_id"})
		return
	}

	pkgs, err := h.store.GetPackagesByTitleID(titleID)
	if err != nil {
		writeTVJSONStatus(w, http.StatusInternalServerError, map[string]any{
			"error": "db_error", "message": err.Error(),
		})
		return
	}
	if len(pkgs) == 0 {
		writeTVJSONStatus(w, http.StatusNotFound, map[string]any{"error": "not_found", "title_id": titleID})
		return
	}
	if !overdrivePlatformAllowed(pkgs[0].Platform) {
		writeTVJSONStatus(w, http.StatusNotFound, map[string]any{"error": "platform_not_supported", "title_id": titleID})
		return
	}

	releases := h.odReleases(r, pkgs)
	base := pkgs[0]
	for _, p := range pkgs {
		if strings.EqualFold(strings.TrimSpace(p.Category), "game") {
			base = p
			break
		}
	}
	writeTVJSON(w, map[string]any{
		"service":   overdriveServiceName,
		"api":       overdriveAPIVersion,
		"title_id":  titleID,
		"title":     firstNonEmpty(base.DisplayName, base.Title, base.TitleID),
		"platform":  strings.ToUpper(base.Platform),
		"count":     len(releases),
		"releases":  releases,
		"generated": time.Now().Format(time.RFC3339),
		"cover_url": h.odCoverURL(base.ID),
	})
}

// odReleases 把包记录转成直装清单（本体 → 补丁 → DLC）。
func (h *ServerHandler) odReleases(r *http.Request, pkgs []store.Package) []odRelease {
	releases := make([]odRelease, 0, len(pkgs))
	for i := range pkgs {
		p := pkgs[i]
		kind := strings.ToLower(strings.TrimSpace(p.Category))
		switch kind {
		case "", "game":
			kind = "base"
		case "patch", "dlc":
			// 保持原值
		default:
			kind = "dlc"
		}
		name := filepath.Base(p.FilePath)
		if name == "" || name == "." || name == string(filepath.Separator) {
			name = p.TitleID + ".pkg"
		}
		releases = append(releases, odRelease{
			ID:        p.ID,
			Kind:      kind,
			Title:     firstNonEmpty(p.DisplayName, p.Title, p.TitleID),
			TitleID:   p.TitleID,
			ContentID: p.ContentID,
			Version:   p.Version,
			SizeBytes: p.FileSize,
			Filename:  name,
			URL:       h.absoluteDownloadURL(r, p.ID, name),
		})
	}
	return releases
}

// handleOverdriveCover / handleOverdriveIcon / handleOverdriveArt 是素材代理。
//
// 它们让 PS5 只依赖 NAS 一个地址，素材仍由 ps5-manager 负责抓取与缓存。
// 封面、Hero、Logo 与截图都先看离线介绍（config/overdrive_games），
// 再看刮削结果——没跑过刮削的库也能正常显示。
func (h *ServerHandler) handleOverdriveCover(w http.ResponseWriter, r *http.Request) {
	game, ok := h.odPackageFromPath(r.URL.Path, "/api/overdrive/cover/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	// 用户上传 / 已缓存的封面优先，避免每次请求都走一遍代理。
	if local := h.covers.Find(game.TitleID, game.ID); local != "" {
		serveLocalFile(w, r, local)
		return
	}
	for _, raw := range h.odArtCandidates(game, "cover", -1) {
		if h.serveRemoteArt(w, r, raw) {
			return
		}
	}
	// 末端回退到既有链（PS Store 官方封面 → PKG 内置图标）。
	q := r.URL.Query()
	q.Set("mode", "cover")
	r.URL.RawQuery = q.Encode()
	h.serveGameImage(w, r, game)
}

func (h *ServerHandler) handleOverdriveIcon(w http.ResponseWriter, r *http.Request) {
	h.serveODImage(w, r, "icon")
}

func (h *ServerHandler) handleOverdriveArt(w http.ResponseWriter, r *http.Request) {
	game, ok := h.odPackageFromPath(r.URL.Path, "/api/overdrive/art/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	kind := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("kind")))
	if kind == "" {
		kind = "hero"
	}
	index := -1
	if raw := strings.TrimSpace(r.URL.Query().Get("i")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			index = n
		}
	}
	for _, raw := range h.odArtCandidates(game, kind, index) {
		if h.serveRemoteArt(w, r, raw) {
			return
		}
	}
	http.NotFound(w, r)
}

// odPackageFromPath 解析素材路径里的包主键，并确认它是 Overdrive 可见的平台。
func (h *ServerHandler) odPackageFromPath(path, prefix string) (*store.Package, bool) {
	id, ok := odIDFromPath(path, prefix)
	if !ok {
		return nil, false
	}
	game, err := h.store.GetPackageByID(id)
	if err != nil || game == nil || !overdrivePlatformAllowed(game.Platform) {
		return nil, false
	}
	return game, true
}

// odArtCandidates 按优先级给出某类素材的远端地址。
//
// 离线介绍排前面（与客户端内置的 pages 同源，且不依赖刮削）；
// 刮削结果作为补充，例如本地 JSON 只有 3 张截图、刮削抓到了更多。
func (h *ServerHandler) odArtCandidates(game *store.Package, kind string, index int) []string {
	if game == nil {
		return nil
	}
	var dbMeta *store.Meta
	if m, err := h.store.GetMeta(game.ID); err == nil {
		dbMeta = m
	}
	page := h.odOfflineMetaAny(game.TitleID, game.Title, game.DisplayName, game.Platform)

	out := make([]string, 0, 2)
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		for _, existing := range out {
			if existing == raw {
				return
			}
		}
		out = append(out, raw)
	}

	var field func(*store.Meta) string
	switch kind {
	case "cover":
		field = func(m *store.Meta) string { return m.Cover }
	case "hero":
		field = func(m *store.Meta) string { return m.Hero }
	case "logo":
		field = func(m *store.Meta) string { return m.Logo }
	case "banner":
		field = func(m *store.Meta) string { return m.Banner }
	case "screenshot":
		if index < 0 {
			return nil
		}
		field = func(m *store.Meta) string {
			if index < len(m.Screenshots) {
				return m.Screenshots[index]
			}
			return ""
		}
	default:
		return nil
	}

	if page != nil {
		add(field(page))
	}
	if dbMeta != nil {
		add(field(dbMeta))
	}
	return out
}

// serveODImage 按 mode 复用既有的封面 / 图标回退链（本地缓存 → PKG 内置 → 在线抓取）。
func (h *ServerHandler) serveODImage(w http.ResponseWriter, r *http.Request, mode string) {
	id, ok := odIDFromPath(r.URL.Path, "/api/overdrive/"+mode+"/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	game, err := h.store.GetPackageByID(id)
	if err != nil || game == nil || !overdrivePlatformAllowed(game.Platform) {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	q.Set("mode", mode)
	r.URL.RawQuery = q.Encode()
	h.serveGameImage(w, r, game)
}

// odCoverURL / odIconURL / odArtURL 生成相对素材地址。
func (*ServerHandler) odCoverURL(pkgID int64) string {
	return "/api/overdrive/cover/" + itoa(pkgID)
}

func (*ServerHandler) odIconURL(pkgID int64) string {
	return "/api/overdrive/icon/" + itoa(pkgID)
}

func (*ServerHandler) odArtURL(pkgID int64, kind string, index int) string {
	path := "/api/overdrive/art/" + itoa(pkgID) + "?kind=" + url.QueryEscape(kind)
	if index >= 0 {
		path += "&i=" + strconv.Itoa(index)
	}
	return path
}

// absoluteDownloadURL 拼出 PS5 可直接访问的绝对下载地址。
//
// 优先 EXTERNAL_IP；未配置时用请求的 Host（PS5 实际连通的地址），
// 这样 Docker 桥接 / 端口映射场景下也不会把 PS5 指到一个不可达的地址。
func (h *ServerHandler) absoluteDownloadURL(r *http.Request, pkgID int64, filename string) string {
	return h.publicBase(r) + "/download/" + itoa(pkgID) + "/" + url.PathEscape(filename)
}

// publicBase 本服务的对外基地址，形如 http://192.168.1.10:8280。
func (h *ServerHandler) publicBase(r *http.Request) string {
	host := strings.TrimSpace(h.cfg.ExternalIP)
	if host == "" && r != nil {
		if raw := strings.TrimSpace(r.Host); raw != "" {
			if h2, _, err := net.SplitHostPort(raw); err == nil {
				host = h2
			} else {
				host = raw
			}
		}
	}
	if host == "" {
		host = h.detectHostIP()
	}
	port := h.cfg.Port
	if port <= 0 {
		port = 8280
	}
	return "http://" + host + ":" + itoa(int64(port))
}

// odTitleIDFromPath 从 /api/overdrive/xxx/{title_id} 里取出并规范化 TitleID。
func odTitleIDFromPath(path, prefix string) string {
	raw := strings.TrimPrefix(path, prefix)
	raw = strings.Trim(raw, "/")
	if raw == "" || strings.Contains(raw, "/") {
		return ""
	}
	if decoded, err := url.PathUnescape(raw); err == nil {
		raw = decoded
	}
	return strings.ToUpper(strings.TrimSpace(raw))
}

// odIDFromPath 从 /api/overdrive/xxx/{id} 里取出数字主键。
func odIDFromPath(path, prefix string) (int64, bool) {
	raw := strings.Trim(strings.TrimPrefix(path, prefix), "/")
	if raw == "" || strings.Contains(raw, "/") {
		return 0, false
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// existingPackageIDs 并行探测文件是否存在，返回仍然存在的包 ID 集合。
//
// 外接盘离线时数据库记录还在，但商店不应继续展示无法安装的游戏。
func existingPackageIDs(rows []store.Package) map[int64]bool {
	out := make(map[int64]bool, len(rows))
	if len(rows) == 0 {
		return out
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 24)
	for i := range rows {
		p := rows[i]
		if p.FilePath == "" {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if _, err := fsprobe.Stat(p.FilePath); err != nil {
				return
			}
			mu.Lock()
			out[p.ID] = true
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}
