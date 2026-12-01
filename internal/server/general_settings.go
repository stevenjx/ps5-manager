package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// 常规设置项在 settings 表中的键。
//
// 设计原则：只暴露「改了确实会生效」的项。像 EXTERNAL_IP 这种必须和容器网络
// 一致的值，改了反而容易造成下载失败，所以只做只读展示，不允许在界面上改。
const (
	settingUILanguage      = "ui_language"      // zh | en
	settingGridView        = "ui_grid_size"     // 每行卡片数 3-8
	settingSortOrder       = "ui_sort_order"    // updated_desc | title_asc | size_desc | version_desc
	settingShowVersion     = "ui_show_version"  // 卡片是否显示版本号
	settingShowRegion      = "ui_show_region"   // 卡片是否显示地区角标
	settingWatchInterval   = "watch_interval"   // 目录监测间隔，如 5s，0 关闭
	settingMetaConcurrency = "meta_concurrency" // 刮削并发
	settingArtCacheDays    = "art_cache_days"   // 素材缓存保留天数
	settingAutoScrape      = "auto_scrape_new"  // 扫描到新包后自动刮削
)

// generalSettingsPayload 常规设置的读写结构。
// 全部字段用指针：只有前端真正传上来的字段才写入，避免「没传就清空」。
type generalSettingsPayload struct {
	Language        *string `json:"language"`
	GridSize        *int    `json:"grid_size"`
	SortOrder       *string `json:"sort_order"`
	ShowVersion     *bool   `json:"show_version"`
	ShowRegion      *bool   `json:"show_region"`
	WatchInterval   *string `json:"watch_interval"`
	MetaConcurrency *int    `json:"meta_concurrency"`
	ArtCacheDays    *int    `json:"art_cache_days"`
	AutoScrapeNew   *bool   `json:"auto_scrape_new"`
}

// handleGeneralSettings 读写常规设置。
//
//	GET  /api/v1/settings/general  返回当前值 + 只读运行环境信息
//	POST /api/v1/settings/general  只更新请求体里出现的字段
func (h *ServerHandler) handleGeneralSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")

	switch r.Method {
	case http.MethodGet:
		_ = json.NewEncoder(w).Encode(map[string]any{
			"language":         h.getStr(settingUILanguage, "zh"),
			"grid_size":        h.getInt(settingGridView, 6),
			"sort_order":       h.getStr(settingSortOrder, "updated_desc"),
			"show_version":     h.getBool(settingShowVersion, true),
			"show_region":      h.getBool(settingShowRegion, true),
			"watch_interval":   h.currentWatchInterval(),
			"meta_concurrency": h.getInt(settingMetaConcurrency, 4),
			"art_cache_days":   h.getInt(settingArtCacheDays, 0),
			"auto_scrape_new":  h.getBool(settingAutoScrape, true),
			"env":              h.runtimeEnvInfo(),
		})
		return

	case http.MethodPost:
		var req generalSettingsPayload
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "Invalid json", http.StatusBadRequest)
			return
		}
		if err := h.applyGeneralSettings(req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		return
	}

	http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
}

func (h *ServerHandler) applyGeneralSettings(req generalSettingsPayload) error {
	if req.Language != nil {
		v := strings.ToLower(strings.TrimSpace(*req.Language))
		if v != "zh" && v != "en" {
			return fmt.Errorf("language 只能是 zh 或 en")
		}
		_ = h.store.SetSetting(settingUILanguage, v)
	}
	if req.GridSize != nil {
		n := *req.GridSize
		if n < 3 || n > 8 {
			return fmt.Errorf("grid_size 必须在 3-8 之间")
		}
		_ = h.store.SetSetting(settingGridView, strconv.Itoa(n))
	}
	if req.SortOrder != nil {
		v := strings.TrimSpace(*req.SortOrder)
		switch v {
		case "updated_desc", "title_asc", "size_desc", "version_desc":
			_ = h.store.SetSetting(settingSortOrder, v)
		default:
			return fmt.Errorf("未知的排序方式: %s", v)
		}
	}
	if req.ShowVersion != nil {
		_ = h.store.SetSetting(settingShowVersion, boolSetting(*req.ShowVersion))
	}
	if req.ShowRegion != nil {
		_ = h.store.SetSetting(settingShowRegion, boolSetting(*req.ShowRegion))
	}
	if req.WatchInterval != nil {
		raw := strings.TrimSpace(*req.WatchInterval)
		d, err := time.ParseDuration(raw)
		if err != nil || d < 0 {
			return fmt.Errorf("watch_interval 需要是 0 或 Go 时长（如 5s、30s）")
		}
		if d > 0 && d < time.Second {
			return fmt.Errorf("watch_interval 最小 1s，否则会拖垮 NAS")
		}
		_ = h.store.SetSetting(settingWatchInterval, raw)
	}
	if req.MetaConcurrency != nil {
		n := *req.MetaConcurrency
		if n < 1 || n > 8 {
			return fmt.Errorf("meta_concurrency 必须在 1-8 之间")
		}
		_ = h.store.SetSetting(settingMetaConcurrency, strconv.Itoa(n))
	}
	if req.ArtCacheDays != nil {
		n := *req.ArtCacheDays
		if n < 0 || n > 3650 {
			return fmt.Errorf("art_cache_days 必须在 0-3650 之间")
		}
		_ = h.store.SetSetting(settingArtCacheDays, strconv.Itoa(n))
	}
	if req.AutoScrapeNew != nil {
		_ = h.store.SetSetting(settingAutoScrape, boolSetting(*req.AutoScrapeNew))
	}
	return nil
}

// currentWatchInterval 返回生效的目录监测间隔。
// 环境变量优先于数据库（与 PKG_DIR 等保持一致），这样容器化部署时改 compose 即可。
func (h *ServerHandler) currentWatchInterval() string {
	if v := strings.TrimSpace(os.Getenv("WATCH_INTERVAL")); v != "" {
		return v
	}
	return h.getStr(settingWatchInterval, "5s")
}

// runtimeEnvInfo 返回只读的运行环境信息，供设置页展示。
//
// 这些值参与「PS5 能不能下载」的判断，改错了很麻烦，所以只展示不修改。
func (h *ServerHandler) runtimeEnvInfo() map[string]any {
	externalIP := strings.TrimSpace(h.cfg.ExternalIP)
	envIP := strings.TrimSpace(os.Getenv("EXTERNAL_IP"))
	if envIP != "" {
		externalIP = envIP
	}
	coverDir := h.cfg.CoverDir
	artCount, artBytes := dirUsage(filepath.Join(coverDir, "art"))
	coverCount, coverBytes := dirUsage(coverDir)

	return map[string]any{
		"external_ip":        externalIP,
		"port":               h.cfg.Port,
		"config_dir":         h.cfg.ConfigDir,
		"cover_dir":          coverDir,
		"art_files":          artCount,
		"art_size":           artBytes,
		"cover_files":        coverCount,
		"cover_size":         coverBytes,
		"watch_interval_env": strings.TrimSpace(os.Getenv("WATCH_INTERVAL")),
	}
}

// dirUsage 统计目录下（不含子目录）的文件数与总字节数。
// 只读一层即可：art 是平铺的，covers 根目录下只有封面文件 + art 子目录。
func dirUsage(dir string) (int, int64) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	var n int
	var total int64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if info, err := e.Info(); err == nil {
			n++
			total += info.Size()
		}
	}
	return n, total
}

// ------------- settings 读写小工具 -------------

func (h *ServerHandler) getStr(key, def string) string {
	if v, err := h.store.GetSetting(key); err == nil && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func (h *ServerHandler) getInt(key string, def int) int {
	if v, err := h.store.GetSetting(key); err == nil && strings.TrimSpace(v) != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return def
}

func (h *ServerHandler) getBool(key string, def bool) bool {
	if v, err := h.store.GetSetting(key); err == nil && v != "" {
		return v == "1" || strings.EqualFold(v, "true")
	}
	return def
}

// handleArtCacheCleanup 清理素材缓存。
//
//	POST /api/v1/art/cache/clean   body: {"days": 30}（0 = 全清）
//
// 只删 covers/art 下的内容寻址缓存文件，不碰用户上传的封面（covers/*.jpg）。
// 这些文件都能从原始 URL 重新下载，删掉是安全的。
func (h *ServerHandler) handleArtCacheCleanup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		Days int `json:"days"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.Days < 0 {
		req.Days = 0
	}

	artDir := filepath.Join(h.cfg.CoverDir, "art")
	entries, err := os.ReadDir(artDir)
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"removed": 0, "freed": int64(0)})
		return
	}

	cutoff := time.Time{}
	if req.Days > 0 {
		cutoff = time.Now().AddDate(0, 0, -req.Days)
	}

	var removed int
	var freed int64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if !cutoff.IsZero() && info.ModTime().After(cutoff) {
			continue // 还在保留期内
		}
		p := filepath.Join(artDir, e.Name())
		if err := os.Remove(p); err == nil {
			removed++
			freed += info.Size()
		}
	}

	// 顺带清掉失败避让表，让被误判的图有机会重新尝试
	h.artFailMu.Lock()
	h.artFailAt = make(map[string]time.Time)
	h.artFailMu.Unlock()

	_ = json.NewEncoder(w).Encode(map[string]any{
		"removed": removed,
		"freed":   freed,
	})
}

// runArtCacheAutoCleanup 按 art_cache_days 定期清理，0 表示不启用。
// 由 main 在启动时拉起。
func (h *ServerHandler) RunArtCacheAutoCleanup(ctx context.Context) {
	ticker := time.NewTicker(6 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			days := h.getInt(settingArtCacheDays, 0)
			if days <= 0 {
				continue
			}
			h.cleanArtCacheOlderThan(days)
		}
	}
}

func (h *ServerHandler) cleanArtCacheOlderThan(days int) {
	artDir := filepath.Join(h.cfg.CoverDir, "art")
	entries, err := os.ReadDir(artDir)
	if err != nil {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -days)
	var removed int
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		if os.Remove(filepath.Join(artDir, e.Name())) == nil {
			removed++
		}
	}
	if removed > 0 {
		fmt.Printf("[Art] 缓存清理：移除 %d 个超过 %d 天的素材\n", removed, days)
	}
}
