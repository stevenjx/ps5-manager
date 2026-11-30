package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"ps5-manager/internal/cover"
	"ps5-manager/internal/meta"
)

// SteamGridDB 手动匹配封面。
//
// 自动匹配（按名称打分）总会遇到搜不到或搜错的情况：日文名、缩写、同名续作。
// 这里把选择权交给用户：搜名称 → 选条目 → 选封面，三步覆盖自动匹配的全部失败场景。
// 与 Decky 的 SteamGridDB 插件行为一致。
//
//	GET  /api/v1/sgdb/search?q=       候选条目
//	GET  /api/v1/sgdb/grids?game_id=  该条目的竖版封面
//	POST /api/v1/games/{id}/cover/sgdb  采用选中的封面

// sgdbReady 检查 SteamGridDB 是否可用，未配置时直接回 400。
func (h *ServerHandler) sgdbReady(w http.ResponseWriter) bool {
	if h.meta != nil && h.meta.SGDBEnabled() {
		return true
	}
	writeTVJSONStatus(w, http.StatusBadRequest, map[string]any{
		"error":   "sgdb_not_configured",
		"message": "请先在「设置 → 元数据」里填写 SteamGridDB API Key",
	})
	return false
}

// handleSGDBSearch GET /api/v1/sgdb/search?q=God of War
func (h *ServerHandler) handleSGDBSearch(w http.ResponseWriter, r *http.Request) {
	if !h.sgdbReady(w) {
		return
	}
	term := strings.TrimSpace(r.URL.Query().Get("q"))
	if term == "" {
		http.Error(w, "missing q", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	games, err := h.meta.SGDBSearch(ctx, term)
	if err != nil {
		writeTVJSONStatus(w, http.StatusBadGateway, map[string]any{"error": "sgdb_error", "message": err.Error()})
		return
	}
	writeTVJSON(w, map[string]any{"data": games})
}

// handleSGDBGrids GET /api/v1/sgdb/grids?game_id=123
func (h *ServerHandler) handleSGDBGrids(w http.ResponseWriter, r *http.Request) {
	if !h.sgdbReady(w) {
		return
	}
	gameID, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("game_id")))
	if err != nil || gameID <= 0 {
		http.Error(w, "invalid game_id", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	grids, err := h.meta.SGDBGrids(ctx, gameID)
	if err != nil {
		writeTVJSONStatus(w, http.StatusBadGateway, map[string]any{"error": "sgdb_error", "message": err.Error()})
		return
	}
	writeTVJSON(w, map[string]any{"data": grids})
}

// handleCoverFromSGDB POST /api/v1/games/{id}/cover/sgdb  {"url": "https://cdn2.steamgriddb.com/..."}
//
// 服务端下载后落盘成与自动抓取相同的本地封面，后续请求不再依赖外网。
func (h *ServerHandler) handleCoverFromSGDB(w http.ResponseWriter, r *http.Request, gameID int64) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.sgdbReady(w) {
		return
	}

	game, err := h.store.GetPackageByID(gameID)
	if err != nil || game == nil {
		http.NotFound(w, r)
		return
	}

	var req struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid payload", http.StatusBadRequest)
		return
	}
	rawURL := strings.TrimSpace(req.URL)
	if !isSteamGridDBURL(rawURL) {
		http.Error(w, "only steamgriddb.com images are allowed", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	data, ferr := meta.FetchImage(ctx, h.meta.Config(), rawURL)
	if ferr != nil || len(data) <= 1024 {
		writeTVJSONStatus(w, http.StatusBadGateway, map[string]any{"error": "download_failed"})
		return
	}
	// 卡片按 2:3 裁切，方形 / 横版图放进去只会露一条边，直接拒绝
	if cover.IsSquareish(data) {
		http.Error(w, "not a portrait cover", http.StatusBadRequest)
		return
	}
	if serr := h.covers.Save(game.TitleID, game.ID, data); serr != nil {
		writeTVJSONStatus(w, http.StatusInternalServerError, map[string]any{"error": "save_failed", "message": serr.Error()})
		return
	}
	_ = h.store.SetCoverStatus(game.ID, true)

	writeTVJSON(w, map[string]any{"status": "ok", "size": len(data)})
}

// isSteamGridDBURL 只允许下载 SteamGridDB 自家的图片地址。
//
// 这个接口的 URL 由浏览器传入，不校验就等于给了一个任意地址的代理，
// 可以把内网服务当成图片源反复拉取（SSRF）。
func isSteamGridDBURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "steamgriddb.com" || strings.HasSuffix(host, ".steamgriddb.com")
}
