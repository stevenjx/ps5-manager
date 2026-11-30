package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"ps5-manager/internal/meta"
	"ps5-manager/internal/store"
)

// handleSGDB 手动搜索 SteamGridDB 并选图。
//
//	GET  /api/v1/games/{id}/sgdb/search?q=...
//	GET  /api/v1/games/{id}/sgdb/grids?game_id=123
//	POST /api/v1/games/{id}/sgdb/apply   {"url": "https://cdn2.steamgriddb.com/..."}
//
// 自动刮削只在名称足够接近时才选图（见 meta.nameMatches）；匹配不到、
// 或选中的图不满意时走这里：用户输入关键词、看缩略图、点一张。
func (h *ServerHandler) handleSGDB(w http.ResponseWriter, r *http.Request, game *store.Package, id int64, action string) {
	if h.meta == nil || !h.meta.SGDBEnabled() {
		writeTVJSONStatus(w, http.StatusBadRequest, map[string]any{
			"error":   "sgdb_not_configured",
			"message": "请先在设置里填写 SteamGridDB API Key",
		})
		return
	}

	switch action {
	case "search":
		term := strings.TrimSpace(r.URL.Query().Get("q"))
		if term == "" {
			http.Error(w, "missing q", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		games, err := h.meta.SearchGames(ctx, term)
		if err != nil {
			writeTVJSONStatus(w, http.StatusBadGateway, map[string]any{"error": "sgdb_error", "message": err.Error()})
			return
		}
		writeTVJSON(w, map[string]any{"data": games})

	case "grids":
		gameID, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("game_id")))
		if gameID <= 0 {
			http.Error(w, "missing game_id", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		grids, err := h.meta.Grids(ctx, gameID)
		if err != nil {
			writeTVJSONStatus(w, http.StatusBadGateway, map[string]any{"error": "sgdb_error", "message": err.Error()})
			return
		}
		writeTVJSON(w, map[string]any{"data": grids})

	case "apply":
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			URL string `json:"url"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "Invalid payload", http.StatusBadRequest)
			return
		}
		// 只接受 SteamGridDB 自己的图片地址：这个接口会把拿到的字节落盘，
		// 放任任意 URL 等于给了一个可写的 SSRF 入口。
		if !isSteamGridDBURL(req.URL) {
			http.Error(w, "url must be a steamgriddb.com image", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		data, err := meta.FetchImage(ctx, h.meta.Config(), req.URL)
		if err != nil || len(data) <= 1024 {
			writeTVJSONStatus(w, http.StatusBadGateway, map[string]any{
				"error": "download_failed", "message": "图片下载失败",
			})
			return
		}
		if err := h.covers.Save(game.TitleID, game.ID, data); err != nil {
			http.Error(w, "Save failed", http.StatusInternalServerError)
			return
		}
		_ = h.store.SetCoverStatus(id, true)
		writeTVJSON(w, map[string]any{"status": "ok", "size": len(data)})

	default:
		http.NotFound(w, r)
	}
}

// isSteamGridDBURL 判断地址是否属于 SteamGridDB 的图片域名。
func isSteamGridDBURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "steamgriddb.com" || strings.HasSuffix(host, ".steamgriddb.com")
}
