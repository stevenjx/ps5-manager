package server

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"ps5-manager/internal/meta"
	"ps5-manager/internal/store"
)

// SetPipeline 注入元数据刮削流水线
func (h *ServerHandler) SetPipeline(p *meta.Pipeline) {
	h.meta = p
}

// ---------- 状态 ----------

// handleMetadataStatus 返回刮削能力、覆盖率与当前进度
func (h *ServerHandler) handleMetadataStatus(w http.ResponseWriter, _ *http.Request) {
	resp := map[string]any{
		"pipeline": nil,
		"stats":    nil,
		"progress": nil,
	}
	if h.meta != nil {
		resp["pipeline"] = h.meta.Status()
	}
	if stats, err := h.store.CountMeta(); err == nil {
		resp["stats"] = stats
	}
	resp["progress"] = h.scanner.Progress()

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	_ = json.NewEncoder(w).Encode(resp)
}

// ---------- 设置 ----------

type metadataSettingsRequest struct {
	Enabled         *bool   `json:"enabled"`
	RAWGAPIKey      *string `json:"rawg_api_key"`
	SteamGridDBKey  *string `json:"sgdb_api_key"`
	BangumiEnabled  *bool   `json:"bangumi_enabled"`
	SteamEnabled    *bool   `json:"steam_enabled"`
	Concurrency     *int    `json:"concurrency"`
}

// handleMetadataSettings 读写元数据刮削配置。
//
// 安全约定：密钥只落库/读库，回显时一律脱敏；接口不会把明文密钥返回给前端。
func (h *ServerHandler) handleMetadataSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")

	switch r.Method {
	case http.MethodGet:
		cfg := meta.ConfigFromEnv().Resolve(h.store)
		if h.meta != nil {
			cfg = h.meta.Config()
		}
		// 数据库中的开关与列表（覆盖默认值）
		enabled := cfg.Enabled
		if v, err := h.store.GetSetting("meta_enabled"); err == nil && v != "" {
			enabled = v == "1" || strings.EqualFold(v, "true")
		}
		bangumi := cfg.BangumiEnabled
		if v, err := h.store.GetSetting("meta_bangumi_enabled"); err == nil && v != "" {
			bangumi = v == "1" || strings.EqualFold(v, "true")
		}
		steam := cfg.SteamEnabled
		if v, err := h.store.GetSetting("meta_steam_enabled"); err == nil && v != "" {
			steam = v == "1" || strings.EqualFold(v, "true")
		}

		_ = json.NewEncoder(w).Encode(map[string]any{
			"enabled":          enabled,
			"bangumi_enabled":  bangumi,
			"steam_enabled":    steam,
			"rawg_key_mask":    meta.Mask(cfg.RAWGAPIKey),
			"sgdb_key_mask":    meta.Mask(cfg.SteamGridDBKey),
			"rawg_configured":  cfg.HasRAWG(),
			"sgdb_configured":  cfg.HasSGDB(),
			"chinese_sources":  []string{"gamelist", "bangumi"},
			"concurrency":      cfg.Concurrency,
			"platforms":        []string{"ps4", "ps5"},
		})
		return

	case http.MethodPost:
		var req metadataSettingsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "Invalid json", http.StatusBadRequest)
			return
		}

		if req.Enabled != nil {
			_ = h.store.SetSetting("meta_enabled", boolSetting(*req.Enabled))
		}
		if req.BangumiEnabled != nil {
			_ = h.store.SetSetting("meta_bangumi_enabled", boolSetting(*req.BangumiEnabled))
		}
		if req.SteamEnabled != nil {
			_ = h.store.SetSetting("meta_steam_enabled", boolSetting(*req.SteamEnabled))
		}
		// 密钥：留空表示不修改，避免前端回显脱敏值把密钥写坏
		if v := strings.TrimSpace(derefString(req.RAWGAPIKey)); v != "" && !isMasked(v) {
			_ = h.store.SetSetting(meta.SettingRAWGAPIKey, v)
		}
		if v := strings.TrimSpace(derefString(req.SteamGridDBKey)); v != "" && !isMasked(v) {
			_ = h.store.SetSetting(meta.SettingSGDBAPIKey, v)
		}
		if req.Concurrency != nil && *req.Concurrency > 0 {
			_ = h.store.SetSetting("meta_concurrency", strconv.Itoa(*req.Concurrency))
		}

		h.rebuildPipeline()

		_, _ = w.Write([]byte(`{"status":"success"}`))
		return
	}

	http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
}

// BuildPipeline 依据环境变量与数据库设置组装元数据流水线。
//
// 优先级：环境变量（部署期）> settings 表（界面配置）> 内置默认值。
// configDir 用于解析缓存目录等运行期路径。
func BuildPipeline(st *store.Store, configDir string) *meta.Pipeline {
	cfg := meta.ConfigFromEnv().Resolve(st)

	readBool := func(key string, dst *bool) {
		if v, err := st.GetSetting(key); err == nil && v != "" {
			*dst = v == "1" || strings.EqualFold(v, "true")
		}
	}
	readBool("meta_enabled", &cfg.Enabled)
	readBool("meta_bangumi_enabled", &cfg.BangumiEnabled)
	readBool("meta_steam_enabled", &cfg.SteamEnabled)

	if v, err := st.GetSetting("meta_concurrency"); err == nil && v != "" {
		if n, cerr := strconv.Atoi(v); cerr == nil && n > 0 {
			cfg.Concurrency = n
		}
	}

	// 本地离线元数据目录：config/overdrive_games/{TitleID}.json
	// 优先级最高（见 Pipeline.Scrape 第 0 步），命中即短路，不发任何网络请求。
	cfg.OverdriveDir = configDir

	return meta.NewPipeline(cfg)
}

// rebuildPipeline 依据最新设置重建流水线（使界面修改立即生效，无需重启）
func (h *ServerHandler) rebuildPipeline() {
	p := BuildPipeline(h.store, h.cfg.ConfigDir)
	h.meta = p
	h.scanner.SetPipeline(p)
}

// ---------- 单条记录的元数据 ----------

// handleGameMetadata 返回某个游戏的元数据
func (h *ServerHandler) handleGameMetadata(w http.ResponseWriter, _ *http.Request, gameID int64) {
	m, err := h.store.GetMeta(gameID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	_ = json.NewEncoder(w).Encode(map[string]any{"data": m})
}

// handleScrapeGame 手动（重新）刮削单个游戏
func (h *ServerHandler) handleScrapeGame(w http.ResponseWriter, r *http.Request, gameID int64) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.meta == nil {
		http.Error(w, "元数据刮削未启用", http.StatusServiceUnavailable)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()

	res, err := h.scanner.EnrichOne(ctx, gameID)
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		log.Printf("[Meta] 手动刮削失败 id=%d: %v", gameID, err)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "error",
			"error":  err.Error(),
		})
		return
	}

	matched := res != nil && !res.IsEmpty()
	src := ""
	if res != nil {
		src = string(res.Source)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":  map[bool]string{true: "ok", false: "not_found"}[matched],
		"source":  src,
		"summary": summaryOrEmpty(res),
	})
}

// handleScrapeAll 批量刮削（后台执行，前端轮询 /api/v1/metadata/status）
func (h *ServerHandler) handleScrapeAll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.meta == nil {
		http.Error(w, "元数据刮削未启用", http.StatusServiceUnavailable)
		return
	}

	var req struct {
		Platforms []string `json:"platforms"`
		Force     bool     `json:"force"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}

	started := h.scanner.EnrichAll(context.Background(), req.Platforms, req.Force)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":  map[bool]string{true: "started", false: "already_running"}[started],
		"started": started,
	})
}

// ---------- 素材代理（把远端高清素材缓存到本地后再提供） ----------

// handleGameArt 代理远端素材，避免前端直连第三方 CDN 带来的跨域与防盗链问题。
//
//	GET /api/v1/games/{id}/art?kind=hero|logo|banner|cover|screenshot&i=0
func (h *ServerHandler) handleGameArt(w http.ResponseWriter, r *http.Request, gameID int64) {
	m, err := h.store.GetMeta(gameID)
	if err != nil || m == nil {
		http.NotFound(w, r)
		return
	}

	kind := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("kind")))
	if kind == "" {
		kind = "hero"
	}

	var rawURL string
	switch kind {
	case "cover":
		rawURL = m.Cover
	case "hero":
		rawURL = m.Hero
	case "logo":
		rawURL = m.Logo
	case "banner":
		rawURL = m.Banner
	case "screenshot":
		idx, _ := strconv.Atoi(r.URL.Query().Get("i"))
		if idx >= 0 && idx < len(m.Screenshots) {
			rawURL = m.Screenshots[idx]
		}
	default:
		http.NotFound(w, r)
		return
	}

	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		http.NotFound(w, r)
		return
	}

	if !h.serveRemoteArt(w, r, rawURL) {
		http.NotFound(w, r)
	}
}

// serveRemoteArt 取回一张远端素材并直接输出（内容寻址缓存，同一 URL 只下载一次）。
//
// 成功返回 true；失败（空地址 / 没有刮削流水线 / 下载失败）返回 false，
// 由调用方决定是 404 还是换下一个候选地址。
//
// 提速要点：
//   - 同一个 URL 的并发请求合并成一次下载（singleflight）。TV 端一屏十几张图、
//     桌面端画廊连点时，旧实现会对同一张图发起多次 CDN 请求。
//   - 下载完立刻写盘，后续请求走 http.ServeFile 的 sendfile / 条件请求。
//   - 失败也记一条短 TTL 内存标记，避免坏图每次都重试（一次 30s 超时很伤首屏）。
func (h *ServerHandler) serveRemoteArt(w http.ResponseWriter, r *http.Request, rawURL string) bool {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return false
	}

	// 本地 file:// 素材（来自 gamelist.xml）直接落盘服务
	if strings.HasPrefix(rawURL, "file://") {
		serveLocalFile(w, r, strings.TrimPrefix(rawURL, "file://"))
		return true
	}

	sum := sha1.Sum([]byte(rawURL))
	cachePath := filepath.Join(h.cfg.CoverDir, "art", hex.EncodeToString(sum[:])[:20]+".img")
	if fi, statErr := os.Stat(cachePath); statErr == nil && fi.Size() > 0 {
		serveLocalFile(w, r, cachePath)
		return true
	}

	if h.artFailed(rawURL) {
		return false
	}

	// 合并并发请求：同一个 URL 只下载一次，其余等待结果
	data, err := h.artGroup.Do(rawURL, func() ([]byte, error) {
		// 二次检查：等锁期间可能已被别的请求写完
		if fi, statErr := os.Stat(cachePath); statErr == nil && fi.Size() > 0 {
			return os.ReadFile(cachePath)
		}
		if h.meta == nil {
			return nil, errNoPipeline
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		buf, ferr := meta.FetchImage(ctx, h.meta.Config(), rawURL)
		if ferr != nil || len(buf) == 0 {
			return nil, errArtFetch
		}
		// 原子写入：先写临时文件再 rename，避免并发读到半个文件
		if mkErr := os.MkdirAll(filepath.Dir(cachePath), 0o755); mkErr == nil {
			tmp := cachePath + ".tmp"
			if wErr := os.WriteFile(tmp, buf, 0o644); wErr == nil {
				_ = os.Rename(tmp, cachePath)
			}
		}
		return buf, nil
	})
	if err != nil {
		h.markArtFailed(rawURL)
		return false
	}

	writeImage(w, data, http.DetectContentType(data))
	return true
}

// singleFlight 是一个最小实现的请求合并器。
//
// 为什么不用 golang.org/x/sync/singleflight：本项目的依赖只有 go-sqlite3，
// 为了一个 40 行的功能引入新依赖不值得。行为一致：同 key 的并发调用只执行一次 fn，
// 其余调用等待同一个结果。
type singleFlight struct {
	mu sync.Mutex
	m  map[string]*sfCall
}

type sfCall struct {
	done chan struct{}
	val  []byte
	err  error
}

func (g *singleFlight) Do(key string, fn func() ([]byte, error)) ([]byte, error) {
	g.mu.Lock()
	if g.m == nil {
		g.m = make(map[string]*sfCall)
	}
	if c, ok := g.m[key]; ok {
		g.mu.Unlock()
		<-c.done
		return c.val, c.err
	}
	c := &sfCall{done: make(chan struct{})}
	g.m[key] = c
	g.mu.Unlock()

	func() {
		defer close(c.done)
		defer func() {
			// 回收：删除后新请求会重新发起（失败结果另有短 TTL 记忆兜底）
			g.mu.Lock()
			delete(g.m, key)
			g.mu.Unlock()
		}()
		c.val, c.err = fn()
	}()
	return c.val, c.err
}

// artFailed 判断某个素材 URL 是否刚失败过（短期避让，别反复等超时）
func (h *ServerHandler) artFailed(rawURL string) bool {
	h.artFailMu.Lock()
	defer h.artFailMu.Unlock()
	until, ok := h.artFailAt[rawURL]
	if !ok {
		return false
	}
	if time.Now().After(until) {
		delete(h.artFailAt, rawURL)
		return false
	}
	return true
}

func (h *ServerHandler) markArtFailed(rawURL string) {
	h.artFailMu.Lock()
	defer h.artFailMu.Unlock()
	if h.artFailAt == nil {
		h.artFailAt = make(map[string]time.Time)
	}
	h.artFailAt[rawURL] = time.Now().Add(artFailTTL)
	// 简单上限，避免长时间运行后无限增长
	if len(h.artFailAt) > 4096 {
		now := time.Now()
		for k, v := range h.artFailAt {
			if now.After(v) {
				delete(h.artFailAt, k)
			}
		}
	}
}

// 素材失败短期记忆：避免坏图每次刷新都重试一次完整超时。
const artFailTTL = 5 * time.Minute

var (
	errNoPipeline = errors.New("no metadata pipeline")
	errArtFetch   = errors.New("art fetch failed")
)

// ---------- 小工具 ----------

func boolSetting(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// isMasked 判断前端是否把脱敏值原样回传（形如 ********abcd）
func isMasked(v string) bool {
	return strings.HasPrefix(v, "********")
}

func summaryOrEmpty(res *meta.Result) string {
	if res == nil {
		return ""
	}
	if res.Summary != "" {
		return res.Summary
	}
	return res.NameCN
}
