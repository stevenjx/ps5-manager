package server

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Overdrive 专属协议。
//
// Overdrive 是 PS5 上的第三方商店前端，它只关心「NAS 上真的有的 PS5 / PS4 游戏」，
// 因此这一组接口与桌面管理界面刻意分开：
//   - 只输出 PS5 / PS4（PS3 与 Switch 严格隔离，任何入口都不出现）
//   - 全部只读，且不带任何需要鉴权的副作用
//   - 允许跨域，方便 Overdrive 页面直接 fetch
const (
	overdriveServiceName = "ps5-manager"
	// overdrivePingTimeout 探活接口的语义上限：必须秒回，不能碰数据库。
	overdrivePingTimeout = 2 * time.Second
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
		h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization, Range, If-Range")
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
	mux.HandleFunc("/api/overdrive/releases/", h.handleOverdriveReleases)
}

// handleOverdrivePing 秒级探活：不查库、不读盘，只回服务身份与时间。
func (*ServerHandler) handleOverdrivePing(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	hostName, _ := os.Hostname()
	writeTVJSON(w, map[string]any{
		"ok":       true,
		"service":  overdriveServiceName,
		"version":  "1",
		"name":     hostName,
		"time":     time.Now().Format(time.RFC3339),
		"elapsed":  time.Since(start).String(),
		"platform": []string{"PS5", "PS4"},
	})
}

// odManifestGame manifest 中的一款游戏。
type odManifestGame struct {
	ID           string `json:"id"`       // TitleID，Overdrive 用它做主键
	Title        string `json:"title"`    // 展示名（中文优先）
	Platform     string `json:"platform"` // PS5 / PS4
	Version      string `json:"version"`
	SizeBytes    int64  `json:"size_bytes"`
	CoverURL     string `json:"cover_url"`
	ReleaseDate  string `json:"release_date,omitempty"`
	Rating       int    `json:"rating,omitempty"`
	Developer    string `json:"developer,omitempty"`
	PackageCount int    `json:"package_count"`
	HasPatch     bool   `json:"has_patch"`
	HasDLC       bool   `json:"has_dlc"`
}

// odManifest 在库游戏清单。
type odManifest struct {
	Service     string           `json:"service"`
	GeneratedAt string           `json:"generated_at"`
	Count       int              `json:"count"`
	Games       []odManifestGame `json:"games"`
}

// handleOverdriveManifest 返回 NAS 上实际拥有的 PS5 / PS4 游戏清单。
//
// Overdrive 用它来决定「商店里显示哪些游戏」——只列已入库的，
// 因此 PS3 / Switch 以及 DLC / 补丁记录都不会出现在这里。
func (h *ServerHandler) handleOverdriveManifest(w http.ResponseWriter, r *http.Request) {
	games, err := h.store.GetGames("")
	if err != nil {
		writeTVJSONStatus(w, http.StatusInternalServerError, map[string]any{
			"error": "db_error", "message": err.Error(),
		})
		return
	}

	// 一次取回所有包的分类，避免逐条查询造成 N+1
	byTitle := make(map[string]*odManifestGame, len(games))
	baseIDs := make(map[string]int64, len(games))
	order := make([]string, 0, len(games))
	for i := range games {
		g := games[i]
		if !overdrivePlatformAllowed(g.Platform) {
			continue
		}
		if cat := strings.ToLower(strings.TrimSpace(g.Category)); cat != "" && cat != "game" {
			continue // manifest 只列本体
		}
		if g.TitleID == "" {
			continue
		}
		entry := &odManifestGame{
			ID:        g.TitleID,
			Title:     firstNonEmpty(g.DisplayName, g.Title, g.TitleID),
			Platform:  strings.ToUpper(g.Platform),
			Version:   g.Version,
			SizeBytes: g.FileSize,
			CoverURL:  h.coverURL(g.ID),
		}
		if _, seen := byTitle[g.TitleID]; !seen {
			order = append(order, g.TitleID)
			baseIDs[g.TitleID] = g.ID
		}
		byTitle[g.TitleID] = entry
	}

	// 补齐包数量、补丁/DLC 标记与元数据（元数据只取已刮削的，纯本地查询）
	for _, titleID := range order {
		entry := byTitle[titleID]
		if pkgs, err := h.store.GetPackagesByTitleID(titleID); err == nil {
			entry.PackageCount = len(pkgs)
			for _, p := range pkgs {
				switch strings.ToLower(p.Category) {
				case "patch":
					entry.HasPatch = true
				case "dlc":
					entry.HasDLC = true
				}
			}
		}
		if id := baseIDs[titleID]; id > 0 {
			if m, err := h.store.GetMeta(id); err == nil && m != nil {
				entry.ReleaseDate = m.ReleaseDate
				entry.Rating = int(m.Rating + 0.5)
				entry.Developer = m.Developer
			}
		}
	}

	out := odManifest{
		Service:     overdriveServiceName,
		GeneratedAt: time.Now().Format(time.RFC3339),
		Count:       len(order),
		Games:       make([]odManifestGame, 0, len(order)),
	}
	for _, titleID := range order {
		out.Games = append(out.Games, *byTitle[titleID])
	}

	writeTVJSON(w, out)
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
// 顺序固定为「本体 → 补丁 → DLC」，与 PS5 安装守护进程要求的顺序一致。
func (h *ServerHandler) handleOverdriveReleases(w http.ResponseWriter, r *http.Request) {
	titleID := strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/overdrive/releases/")))
	titleID = strings.Trim(titleID, "/")
	if titleID == "" {
		writeTVJSONStatus(w, http.StatusBadRequest, map[string]any{
			"error": "missing_title_id",
		})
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
		writeTVJSONStatus(w, http.StatusNotFound, map[string]any{
			"error": "not_found", "title_id": titleID,
		})
		return
	}

	// 平台白名单：PS3 / Switch 一律不对外暴露直装地址
	if !overdrivePlatformAllowed(pkgs[0].Platform) {
		writeTVJSONStatus(w, http.StatusNotFound, map[string]any{
			"error": "platform_not_supported", "title_id": titleID,
		})
		return
	}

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
			URL:       h.absoluteDownloadURL(p.ID, name),
		})
	}

	base := pkgs[0]
	writeTVJSON(w, map[string]any{
		"service":     overdriveServiceName,
		"title_id":    titleID,
		"title":       firstNonEmpty(base.DisplayName, base.Title, base.TitleID),
		"platform":    strings.ToUpper(base.Platform),
		"count":       len(releases),
		"releases":    releases,
		"generated":   time.Now().Format(time.RFC3339),
		"cover_url":   h.coverURL(base.ID),
		"base_pkg_id": base.ID,
	})
}

// coverURL 封面地址（相对路径，客户端自行拼 host）。
func (*ServerHandler) coverURL(gameID int64) string {
	return "/api/v1/games/" + itoa(gameID) + "/icon?mode=cover"
}

// absoluteDownloadURL 拼出 PS5 / Overdrive 可直接访问的绝对下载地址。
//
// 文件名作为路径段的一部分：既方便 Overdrive 展示，也让浏览器下载时
// 直接得到正确的文件名（配合 Content-Disposition）。
func (h *ServerHandler) absoluteDownloadURL(pkgID int64, filename string) string {
	ip := strings.TrimSpace(h.cfg.ExternalIP)
	if ip == "" {
		ip = h.detectHostIP()
	}
	return "http://" + ip + ":" + itoa(int64(h.cfg.Port)) +
		"/download/" + itoa(pkgID) + "/" + url.PathEscape(filename)
}
