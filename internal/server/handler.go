package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ps5-manager/internal/cover"
	"ps5-manager/internal/discovery"
	"ps5-manager/internal/fsprobe"
	"ps5-manager/internal/installer"
	"ps5-manager/internal/meta"
	"ps5-manager/internal/pkg"
	"ps5-manager/internal/presence"
	"ps5-manager/internal/scanner"
	"ps5-manager/internal/store"
	"ps5-manager/internal/sw"
)

type Config struct {
	Port       int
	ExternalIP string
	CoverDir   string
	GamesDir   string
	ConfigDir  string
	SubnetCIDR string
	// Name 对外展示的服务名（Overdrive 的服务器列表用它），留空取 hostname。
	Name string
}

type ServerHandler struct {
	cfg        Config
	store      *store.Store
	scanner    *scanner.Scanner
	discoverer *discovery.Discoverer
	installer  *installer.Client
	presence   *presence.Registry
	covers     *cover.Store
	meta       *meta.Pipeline
	// odGames 最近一次 Overdrive manifest 的游戏数，供 ping 秒回（探活不查库）。
	odGames atomic.Int64
}

func NewServerHandler(cfg Config, st *store.Store, sc *scanner.Scanner, disc *discovery.Discoverer, inst *installer.Client, reg *presence.Registry) *ServerHandler {
	return &ServerHandler{
		cfg:        cfg,
		store:      st,
		scanner:    sc,
		discoverer: disc,
		installer:  inst,
		presence:   reg,
		covers:     cover.NewStore(cfg.CoverDir),
	}
}

func (h *ServerHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/games", h.handleGetGames)
	mux.HandleFunc("/api/v1/games/dlcs", h.handleGetGameDLCs)
	mux.HandleFunc("/api/v1/games/", h.handleGameResource)
	mux.HandleFunc("/api/v1/devices", h.handleGetDevices)
	mux.HandleFunc("/api/v1/scan", h.handleTriggerScan)
	mux.HandleFunc("/api/v1/install", h.handleInstall)
	mux.HandleFunc("/api/v1/install/status", h.handleInstallStatus)
	mux.HandleFunc("/api/v1/install/report", h.handleInstallReport)
	mux.HandleFunc("/api/v1/settings", h.handleSettings)
	mux.HandleFunc("/api/v1/browse", h.handleBrowse)
	mux.HandleFunc("/api/v1/progress", h.handleProgress)

	// 存储（NAS）检测：已挂载共享 + 局域网扫描
	mux.HandleFunc("/api/v1/storage/mounts", h.handleStorageMounts)
	mux.HandleFunc("/api/v1/storage/scan", h.handleStorageScan)

	// 元数据刮削
	mux.HandleFunc("/api/v1/metadata/status", h.handleMetadataStatus)
	mux.HandleFunc("/api/v1/metadata/settings", h.handleMetadataSettings)
	mux.HandleFunc("/api/v1/metadata/scrape", h.handleScrapeAll)

	// SteamGridDB 手动匹配封面（自动匹配失败时的兜底）
	mux.HandleFunc("/api/v1/sgdb/search", h.handleSGDBSearch)
	mux.HandleFunc("/api/v1/sgdb/grids", h.handleSGDBGrids)

	// Overdrive 专属协议（只读，只暴露 PS5 / PS4）
	h.registerOverdriveRoutes(mux)

	// TV 大屏端（Overdrive 风格）：手柄驱动的目录 / 详情 / 安装
	mux.HandleFunc("/api/tv/catalog", h.handleTVCatalog)
	mux.HandleFunc("/api/tv/spotlight", h.handleTVSpotlight)
	mux.HandleFunc("/api/tv/pages/", h.handleTVPage)
	mux.HandleFunc("/api/tv/install", h.handleTVInstall)
	mux.HandleFunc("/api/tv/tasks", h.handleTVTasks)
	mux.HandleFunc("/api/tv/artwork/heroes", h.handleTVFetchHeroes)
	mux.HandleFunc("/api/tv/artwork/status", h.handleTVHeroStatus)

	// TV 前端（内嵌单页应用）
	mux.HandleFunc("/tv", h.handleTVIndex)
	mux.HandleFunc("/tv/", h.handleTVIndex)

	// 静态资源（CSS / JS 等 embed 资源）
	mux.Handle("/static/", h.assetsHandler())

	// PKG 下载
	mux.HandleFunc("/download/", h.handleDownload)

	// 根路由
	mux.HandleFunc("/", h.handleWebIndex)
}

func (h *ServerHandler) handleGetGames(w http.ResponseWriter, r *http.Request) {
	search := r.URL.Query().Get("search")
	if search == "" {
		search = r.URL.Query().Get("q")
	}

	games, err := h.store.GetGames(search)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// 实时可用性过滤：本地文件已不存在（例如外接硬盘已退出）的游戏不显示，
	// 并按「实际存在的 DLC 文件」重算 DLC 数量。
	if all, lerr := h.store.ListFilePaths(); lerr == nil {
		existing := filterExistingPackages(all)
		existIDs := make(map[int64]bool, len(existing))
		counts := make(map[string]int)
		for _, p := range existing {
			existIDs[p.ID] = true
			if p.Category == "dlc" {
				counts[p.TitleID]++
			}
		}
		kept := make([]store.Package, 0, len(games))
		for _, g := range games {
			if !existIDs[g.ID] {
				continue
			}
			g.DLCCount = counts[g.TitleID]
			kept = append(kept, g)
		}
		games = kept
	}

	// 附加刮削到的元数据（一次性批量查询，避免 N+1）
	if len(games) > 0 {
		ids := make([]int64, 0, len(games))
		for i := range games {
			ids = append(ids, games[i].ID)
		}
		if metaMap, merr := h.store.GetMetaForIDs(ids); merr == nil {
			for i := range games {
				games[i].Meta = metaMap[games[i].ID]
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"data": games,
	})
}

// filterExistingPackages 并行探测文件是否存在，只保留本地文件仍存在的记录。
// 这样界面完全跟随本地文件状态实时变化。
//
// 探测走 fsprobe：NAS 失联时 os.Stat 不会返回，24 个 worker 会把信号量一直占着，
// 循环里的 sem <- struct{}{} 就永久阻塞，整个请求跟着卡死。有上限之后，
// 每个 worker 最多占用信号量一个超时周期，请求总能结束。
func filterExistingPackages(list []store.Package) []store.Package {
	if len(list) == 0 {
		return list
	}
	keep := make([]bool, len(list))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 24)
	for i := range list {
		if list[i].FilePath == "" {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			keep[i] = fsprobe.Exists(list[i].FilePath)
		}(i)
	}
	wg.Wait()

	out := make([]store.Package, 0, len(list))
	for i := range list {
		if keep[i] {
			out = append(out, list[i])
		}
	}
	return out
}

func (h *ServerHandler) handleGetGameDLCs(w http.ResponseWriter, r *http.Request) {
	titleID := r.URL.Query().Get("title_id")
	if titleID == "" {
		http.Error(w, "missing title_id", http.StatusBadRequest)
		return
	}

	dlcs, err := h.store.GetDLCsByTitleID(titleID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// 实时过滤：只返回本地仍存在的 DLC 文件
	dlcs = filterExistingPackages(dlcs)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"data": dlcs,
	})
}

// deviceView /api/v1/devices 的统一视图：被动发现与端口扫描共用一种形状。
type deviceView struct {
	IP       string `json:"ip"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	Online   bool   `json:"online"`
	Name     string `json:"name,omitempty"`
	Source   string `json:"source"`
	LastSeen string `json:"last_seen,omitempty"`
}

func (h *ServerHandler) handleGetDevices(w http.ResponseWriter, r *http.Request) {
	views := h.connectedDevices()

	// scan=0：只报已经连过来的主机，绝不扫端口（前端定时刷新用这个，
	// 否则每 30 秒就要对 /24 发五百多个 TCP 连接）。
	// scan=1：强制扫一次（用户点刷新按钮）。
	// 不带参数：没有主机连过来时才扫，兼顾首次打开页面的体验。
	q := r.URL.Query().Get("scan")
	passive := q == "0"
	if !passive && (q == "1" || len(views) == 0) {
		cidr := h.cfg.SubnetCIDR
		if cidr == "" {
			cidr = h.detectSubnetCIDR()
		}
		if devices, err := h.discoverer.ScanSubnet(r.Context(), cidr); err == nil {
			views = append(views, scannedDevices(devices, views)...)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"data": views,
	})
}

// connectedDevices 正在跟本服务通信的主机。
//
// 这是唯一能认出破解 PS5 的途径：它不在局域网监听端口，只主动往外连。
func (h *ServerHandler) connectedDevices() []deviceView {
	if h.presence == nil {
		return nil
	}
	consoles := h.presence.List()
	views := make([]deviceView, 0, len(consoles))
	for _, c := range consoles {
		views = append(views, deviceView{
			IP:       c.IP,
			Protocol: "nasdrive",
			Online:   true,
			Name:     c.Name,
			Source:   "connected",
			LastSeen: c.LastSeen.Format(time.RFC3339),
		})
	}
	return views
}

// scannedDevices 把扫描结果转成视图，跳过已经在 connected 里的 IP。
func scannedDevices(devices []discovery.Device, known []deviceView) []deviceView {
	seen := make(map[string]bool, len(known))
	for _, v := range known {
		seen[v.IP] = true
	}
	out := make([]deviceView, 0, len(devices))
	for _, d := range devices {
		if seen[d.IP] {
			continue
		}
		out = append(out, deviceView{
			IP:       d.IP,
			Port:     d.Port,
			Protocol: d.Protocol,
			Online:   d.Online,
			Source:   "scan",
		})
	}
	return out
}

func (h *ServerHandler) handleTriggerScan(w http.ResponseWriter, _ *http.Request) {
	scanDirs := h.store.GetScanDirs(h.cfg.GamesDir)
	go func() {
		h.scanner.ScanDirectories(context.Background(), scanDirs)
	}()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status": "scan_started",
	})
}

func (h *ServerHandler) handleInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		GameID int64  `json:"game_id"`
		PS5IP  string `json:"ps5_ip"`
		Port   int    `json:"port"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid payload", http.StatusBadRequest)
		return
	}

	if req.Port == 0 {
		req.Port = 9090
	}
	if strings.TrimSpace(req.PS5IP) == "" {
		http.Error(w, "缺少 PS5 IP", http.StatusBadRequest)
		return
	}

	game, err := h.store.GetPackageByID(req.GameID)
	if err != nil {
		http.Error(w, "Game not found", http.StatusNotFound)
		return
	}

	dlcs, _ := h.store.GetDLCsByTitleID(game.TitleID)

	urlBuilder := func(pkgID int64) string {
		serverIP := h.cfg.ExternalIP
		if serverIP == "" {
			serverIP = h.detectHostIP()
		}
		return fmt.Sprintf("http://%s:%d/download/%d", serverIP, h.cfg.Port, pkgID)
	}

	// 两条安装路径，按目标地址上有没有监听器来选：
	//   有 DPI 之类会应答 /api/is_exists 的安装器 → 直接推
	//   没有（只跑 NASdrive 的普通破解机）→ 排队，等主机来取
	// 探测只等 1.5 秒：这是在 HTTP 请求里同步做的，不能让用户干等。
	var task *installer.InstallTask
	if discovery.ProbeService(req.PS5IP, req.Port, 1500*time.Millisecond) {
		task = h.installer.Start(r.Context(), req.PS5IP, req.Port, game, dlcs, urlBuilder)
	} else {
		task = h.installer.Enqueue(req.PS5IP, game, dlcs)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status":    "started",
		"task_id":   task.ID,
		"mode":      task.Mode,
		"dlc_count": len(dlcs),
		"total":     task.Total,
	})
}

// handleInstallReport 主机端回报安装进度。
//
// 排队模式下服务端看不到主机在干什么，只能靠它自己说。
func (*ServerHandler) handleInstallReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		TaskID    string           `json:"task_id"`
		CommandID string           `json:"command_id"`
		Report    installer.Report `json:"report"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.TaskID == "" {
		http.Error(w, "Invalid payload", http.StatusBadRequest)
		return
	}

	installer.DefaultTasks.Apply(req.TaskID, req.Report)
	// 终态就把命令从队列里撤掉，别让它一直挂着。
	if req.Report.Phase == "done" || req.Report.Phase == "error" {
		installer.DefaultCommands.Remove(req.CommandID)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"status": "ok"})
}

// handleInstallStatus 返回某个安装任务的实时进度与逐项结果
func (*ServerHandler) handleInstallStatus(w http.ResponseWriter, r *http.Request) {
	taskID := r.URL.Query().Get("id")
	if taskID == "" {
		http.Error(w, "missing id", http.StatusBadRequest)
		return
	}
	task, ok := installer.DefaultTasks.Get(taskID)
	if !ok {
		http.Error(w, "task not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	json.NewEncoder(w).Encode(map[string]interface{}{"data": task})
}

func (h *ServerHandler) handleGameResource(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/games/")
	parts := strings.Split(path, "/")
	if len(parts) < 1 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}

	id, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	game, err := h.store.GetPackageByID(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	if len(parts) == 1 && r.Method == http.MethodDelete {
		_ = h.store.DeletePackage(id)
		w.WriteHeader(http.StatusOK)
		return
	}

	if len(parts) >= 2 {
		action := parts[1]
		switch action {
		case "icon":
			h.serveGameImage(w, r, game)
			return
		case "metadata":
			h.handleGameMetadata(w, r, id)
			return
		case "scrape":
			h.handleScrapeGame(w, r, id)
			return
		case "art":
			h.handleGameArt(w, r, id)
			return
		case "cover":
			if len(parts) == 3 && parts[2] == "fetch" {
				h.handleOnlineCoverFetch(w, r, game)
				return
			}
			if len(parts) == 3 && parts[2] == "sgdb" {
				h.handleCoverFromSGDB(w, r, id)
				return
			}
			h.handleCoverUploadOrDelete(w, r, game, id)
			return
		}
	}

	http.NotFound(w, r)
}

// serveGameImage 根据 ?mode= 返回不同形态的游戏图像：
//   - mode=cover（默认）：竖版完整封面（优先本地/在线官方 2:3 封面）
//   - mode=icon：方形游戏图标（优先 PKG 内置 icon0.png）
//
// 回退链：本地封面 → PKG 内置图标 → 在线抓取。命中在线结果后落地缓存。
func (h *ServerHandler) serveGameImage(w http.ResponseWriter, r *http.Request, game *store.Package) {
	mode := strings.ToLower(r.URL.Query().Get("mode"))
	if mode != "icon" && mode != "cover" {
		mode = "cover"
	}

	// ---- Nintendo Switch ----
	//
	// Switch 有三类图片，过去都塞进同一个 covers/<title_id>，导致 mode=cover 与
	// mode=icon 返回完全相同的内容。现在按用途分目录缓存：
	//
	//	covers/<tid>           用户上传的封面（两种模式都优先）
	//	covers/switch-icons/   官方方形图标
	//	covers/switch-banners/ 官方 16:9 横幅（作为「封面」展示）
	//
	// 历史上 icon 也写进过 covers/<tid>，这里用「是否接近 1:1」把方形图识别为图标，
	// 避免 cover 模式把方形图标当成封面返回。
	if strings.EqualFold(game.Platform, "SWITCH") {
		icons := h.covers.Sub("switch-icons")
		banners := h.covers.Sub("switch-banners")

		if mode == "icon" {
			// 图标：用户封面 → 专用图标缓存 → NSP 内置 → 在线官方图标
			if localCover := h.covers.Find(game.TitleID, game.ID); localCover != "" {
				serveLocalFile(w, r, localCover)
				return
			}
			if p := icons.Find(game.TitleID, game.ID); p != "" {
				serveLocalFile(w, r, p)
				return
			}
			if game.FilePath != "" {
				if imgData := sw.ExtractIcon(game.FilePath); len(imgData) > 0 {
					_ = icons.Save(game.TitleID, game.ID, imgData)
					_ = h.store.SetCoverStatus(game.ID, true)
					writeImage(w, imgData, "image/jpeg")
					return
				}
			}
			if imgData := sw.FetchOnlineIcon(game.TitleID); len(imgData) > 1024 {
				_ = icons.Save(game.TitleID, game.ID, imgData)
				_ = h.store.SetCoverStatus(game.ID, true)
				writeImage(w, imgData, "image/jpeg")
				return
			}
			http.NotFound(w, r)
			return
		}

		// 封面：用户上传的真封面 → 已缓存横幅 → SteamGridDB 竖版封面 → 官方横幅 → 图标
		if localCover := h.covers.Find(game.TitleID, game.ID); localCover != "" {
			if data, err := os.ReadFile(localCover); err == nil && !cover.IsSquareish(data) {
				serveLocalFile(w, r, localCover)
				return
			}
		}
		if p := banners.Find(game.TitleID, game.ID); p != "" {
			serveLocalFile(w, r, p)
			return
		}

		// 配了 SteamGridDB：优先取真正的 2:3 竖版封面
		if h.meta != nil && h.meta.SGDBEnabled() {
			name := firstNonEmpty(game.DisplayName, game.Title)
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			data, err := h.meta.FetchCoverBytes(ctx, name)
			cancel()
			if err == nil && len(data) > 1024 && !cover.IsSquareish(data) {
				_ = banners.Save(game.TitleID, game.ID, data)
				_ = h.store.SetCoverStatus(game.ID, true)
				writeImage(w, data, "image/jpeg")
				return
			}
		}

		// 免 Key 兜底：官方 16:9 横幅（命中率高，前端按竖版裁切展示）
		if imgData := sw.FetchOnlineBanner(game.TitleID); len(imgData) > 1024 {
			_ = banners.Save(game.TitleID, game.ID, imgData)
			_ = h.store.SetCoverStatus(game.ID, true)
			writeImage(w, imgData, "image/jpeg")
			return
		}

		// 最后回退到方形图标
		if p := icons.Find(game.TitleID, game.ID); p != "" {
			serveLocalFile(w, r, p)
			return
		}
		if imgData := sw.FetchOnlineIcon(game.TitleID); len(imgData) > 1024 {
			_ = icons.Save(game.TitleID, game.ID, imgData)
			writeImage(w, imgData, "image/jpeg")
			return
		}
		http.NotFound(w, r)
		return
	}

	// ---- PlayStation ----
	if mode == "icon" {
		// 图标模式：优先 PKG 内置方形图标
		if game.FilePath != "" {
			if imgData := pkg.ExtractIconFromPKG(game.FilePath); len(imgData) > 0 {
				writeImage(w, imgData, "image/png")
				return
			}
		}
		// 回退到本地封面（可能是竖版，前端会按方形裁剪）
		if localCover := h.covers.Find(game.TitleID, game.ID); localCover != "" {
			serveLocalFile(w, r, localCover)
			return
		}
		// 再回退在线
		h.serveOnlineThenCache(w, r, game)
		return
	}

	// 封面模式：优先本地竖版封面
	if localCover := h.covers.Find(game.TitleID, game.ID); localCover != "" {
		serveLocalFile(w, r, localCover)
		return
	}
	// 无本地封面时：尝试在线抓取 2:3 官方竖版封面
	if imgData := pkg.FetchOnlineCoverByGameID(game.TitleID, game.ContentID); len(imgData) > 1024 {
		if err := h.covers.Save(game.TitleID, game.ID, imgData); err == nil {
			_ = h.store.SetCoverStatus(game.ID, true)
		}
		writeImage(w, imgData, "image/jpeg")
		return
	}
	// 最后回退 PKG 内置图标（方形，前端按 2:3 裁剪展示，聊胜于无）
	if game.FilePath != "" {
		if imgData := pkg.ExtractIconFromPKG(game.FilePath); len(imgData) > 0 {
			writeImage(w, imgData, "image/png")
			return
		}
	}

	http.NotFound(w, r)
}

// serveOnlineThenCache 在线抓取封面（用于 icon 模式的末端回退）
func (h *ServerHandler) serveOnlineThenCache(w http.ResponseWriter, r *http.Request, game *store.Package) {
	if imgData := pkg.FetchOnlineCoverByGameID(game.TitleID, game.ContentID); len(imgData) > 1024 {
		if err := h.covers.Save(game.TitleID, game.ID, imgData); err == nil {
			_ = h.store.SetCoverStatus(game.ID, true)
		}
		writeImage(w, imgData, "image/jpeg")
		return
	}
	http.NotFound(w, r)
}

func writeImage(w http.ResponseWriter, data []byte, contentType string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Write(data)
}

func serveLocalFile(w http.ResponseWriter, r *http.Request, path string) {
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeFile(w, r, path)
}

func (h *ServerHandler) handleCoverUploadOrDelete(w http.ResponseWriter, r *http.Request, game *store.Package, id int64) {
	switch r.Method {
	case http.MethodPost:
		// 上传限制 8MB，避免 OOM
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			http.Error(w, "Bad file", http.StatusBadRequest)
			return
		}
		file, _, err := r.FormFile("cover")
		if err != nil {
			http.Error(w, "Bad file", http.StatusBadRequest)
			return
		}
		defer file.Close()

		data, err := io.ReadAll(io.LimitReader(file, 8<<20))
		if err != nil || len(data) == 0 {
			http.Error(w, "Read failed", http.StatusBadRequest)
			return
		}

		if err := h.covers.Save(game.TitleID, game.ID, data); err != nil {
			http.Error(w, "Save failed", http.StatusInternalServerError)
			return
		}
		_ = h.store.SetCoverStatus(id, true)
		w.WriteHeader(http.StatusOK)
		return

	case http.MethodDelete:
		h.covers.Remove(game.TitleID, game.ID)
		// Switch 的图标 / 横幅分目录缓存，删除封面时一并清掉，避免残留旧图
		h.covers.Sub("switch-icons").Remove(game.TitleID, game.ID)
		h.covers.Sub("switch-banners").Remove(game.TitleID, game.ID)
		_ = h.store.SetCoverStatus(id, false)
		w.WriteHeader(http.StatusOK)
		return
	}

	http.NotFound(w, r)
}

// handleOnlineCoverFetch 主动从 PS Store 官方源 + 镜像源抓取封面（异步调用，不阻塞 UI）
func (h *ServerHandler) handleOnlineCoverFetch(w http.ResponseWriter, r *http.Request, game *store.Package) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if game.TitleID == "" && game.ContentID == "" {
		http.Error(w, "missing title_id / content_id", http.StatusBadRequest)
		return
	}

	// 给抓取 20s 超时（页面抓取 + 多候选图逐个校验），避免卡住浏览器
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	imgDataCh := make(chan []byte, 1)
	go func() {
		imgDataCh <- pkg.FetchOnlineCoverByGameID(game.TitleID, game.ContentID)
	}()

	var imgData []byte
	select {
	case <-ctx.Done():
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{
			"status": "error",
			"error":  "fetch timeout (>12s)",
		})
		return
	case d := <-imgDataCh:
		imgData = d
	}

	if len(imgData) <= 1024 {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{
			"status": "error",
			"error":  "no cover found in any source",
		})
		return
	}

	if err := h.covers.Save(game.TitleID, game.ID, imgData); err != nil {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{
			"status": "error",
			"error":  "save failed: " + err.Error(),
		})
		return
	}
	_ = h.store.SetCoverStatus(game.ID, true)

	log.Printf("[Cover] 在线抓取封面成功: id=%d titleID=%s size=%d bytes", game.ID, game.TitleID, len(imgData))

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"status": "ok",
		"size":   strconv.Itoa(len(imgData)),
	})
}

func (h *ServerHandler) handleSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")

	if r.Method == http.MethodGet {
		ps5Dir, _ := h.store.GetSetting("ps5_dir")
		if ps5Dir == "" {
			ps5Dir = h.cfg.GamesDir
		}
		ps4Dir, _ := h.store.GetSetting("ps4_dir")
		switchDir, _ := h.store.GetSetting("switch_dir")
		customJSON, _ := h.store.GetSetting("custom_dirs")

		var customDirs []string
		if customJSON != "" {
			_ = json.Unmarshal([]byte(customJSON), &customDirs)
		}
		if customDirs == nil {
			customDirs = []string{}
		}

		json.NewEncoder(w).Encode(map[string]interface{}{
			"ps5_dir":     ps5Dir,
			"ps4_dir":     ps4Dir,
			"switch_dir":  switchDir,
			"custom_dirs": customDirs,
		})
		return
	}

	if r.Method == http.MethodPost {
		var req struct {
			Ps5Dir     string   `json:"ps5_dir"`
			Ps4Dir     string   `json:"ps4_dir"`
			SwitchDir  string   `json:"switch_dir"`
			CustomDirs []string `json:"custom_dirs"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "Invalid json", http.StatusBadRequest)
			return
		}

		_ = h.store.SetSetting("ps5_dir", req.Ps5Dir)
		_ = h.store.SetSetting("ps4_dir", req.Ps4Dir)
		_ = h.store.SetSetting("switch_dir", req.SwitchDir)
		customBytes, _ := json.Marshal(req.CustomDirs)
		_ = h.store.SetSetting("custom_dirs", string(customBytes))

		scanDirs := h.store.GetScanDirs(h.cfg.GamesDir)
		go func() {
			log.Printf("[Settings] 目录更新，后台触发重新扫描: %v", scanDirs)
			h.scanner.ScanDirectories(context.Background(), scanDirs)
		}()

		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"success"}`))
		return
	}

	http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
}

func (*ServerHandler) handleBrowse(w http.ResponseWriter, r *http.Request) {
	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))

	targetPath := rawPath
	if targetPath == "" {
		targetPath = "/"
	}

	if !filepath.IsAbs(targetPath) {
		if abs, err := filepath.Abs(targetPath); err == nil {
			targetPath = abs
		}
	}
	targetPath = filepath.Clean(targetPath)

	validDir := targetPath
	for {
		fi, err := fsprobe.Stat(validDir)
		if err == nil {
			if fi.IsDir() {
				break
			}
			validDir = filepath.Dir(validDir)
			continue
		}

		parent := filepath.Dir(validDir)
		if parent == validDir || parent == "" || parent == "." {
			if pkgFi, pkgErr := os.Stat("/packages"); pkgErr == nil && pkgFi.IsDir() {
				validDir = "/packages"
			} else if cwd, cwdErr := os.Getwd(); cwdErr == nil {
				validDir = cwd
			} else {
				validDir = "/"
			}
			break
		}
		validDir = parent
	}

	type dirItem struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}

	var dirs []dirItem
	entries, err := os.ReadDir(validDir)
	if err == nil {
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				dirs = append(dirs, dirItem{
					Name: e.Name(),
					Path: filepath.Join(validDir, e.Name()),
				})
			}
		}
	}

	sort.Slice(dirs, func(i, j int) bool {
		return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name)
	})

	parent := filepath.Dir(validDir)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"current": validDir,
		"parent":  parent,
		"dirs":    dirs,
	})
}

// handleProgress 返回正在安装的游戏，供卡片进度条轮询。
//
// 服务端拿不到传输字节数：下载与安装都在主机侧完成（推送模式只发一个包地址，
// 排队模式连连接都不存在）。因此进度只能按「已处理项 / 总项」折算，
// 不编造速度与剩余时间。
func (*ServerHandler) handleProgress(w http.ResponseWriter, _ *http.Request) {
	type gameProgress struct {
		GameID  int64   `json:"game_id"`
		Percent float64 `json:"percent"`
		Done    int     `json:"done"`
		Total   int     `json:"total"`
		State   string  `json:"state"`
		Mode    string  `json:"mode"`
	}

	out := make([]gameProgress, 0, 4)
	seen := make(map[int64]bool)
	// List 按开始时间倒序：同一款游戏重复安装时取最新那条。
	for _, t := range installer.DefaultTasks.List() {
		if t.State != installer.StatePending && t.State != installer.StateRunning {
			continue
		}
		if seen[t.GameID] {
			continue
		}
		seen[t.GameID] = true
		percent := 0.0
		if t.Total > 0 {
			percent = float64(t.Done+t.Failed) * 100 / float64(t.Total)
		}
		out = append(out, gameProgress{
			GameID:  t.GameID,
			Percent: percent,
			Done:    t.Done + t.Failed,
			Total:   t.Total,
			State:   string(t.State),
			Mode:    t.Mode,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	json.NewEncoder(w).Encode(map[string]any{"data": out})
}

// handleDownload 直连下载 PKG。
//
// 支持两种路径形态：
//
//	/download/{id}
//	/download/{id}/{filename}   ← Overdrive 用这种，URL 里带真实文件名
//
// 响应固定带 Accept-Ranges（断点续传 / 分片下载）与 Content-Disposition
// （PS5 守护进程与浏览器都能拿到正确的文件名）。
func (h *ServerHandler) handleDownload(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/download/")
	if rest == "" {
		http.NotFound(w, r)
		return
	}

	// 第一段是记录 ID，其余作为文件名（可为空）
	idPart, namePart, _ := strings.Cut(rest, "/")
	id, err := strconv.ParseInt(strings.TrimSpace(idPart), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	pkgItem, err := h.store.GetPackageByID(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	// 文件名优先级：URL 里的 > 磁盘上的。filepath.Base 防目录穿越（../）。
	name := filepath.Base(pkgItem.FilePath)
	if namePart != "" {
		if decoded, derr := url.PathUnescape(namePart); derr == nil && strings.TrimSpace(decoded) != "" {
			name = filepath.Base(decoded)
		}
	}
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = pkgItem.TitleID + ".pkg"
	}

	file, err := os.Open(pkgItem.FilePath)
	if err != nil {
		http.Error(w, "File unreadable", http.StatusInternalServerError)
		return
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil {
		http.Error(w, "Stat error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Disposition", contentDisposition(name))
	// ServeContent 会依据 Range 头输出 206 + Content-Range，并复用上面的头
	http.ServeContent(w, r, name, stat.ModTime(), file)
}

// contentDisposition 生成兼容中文文件名的 Content-Disposition。
//
// 老客户端只认 filename=，现代客户端优先 filename*=UTF-8”。
// 两者都给，且 filename= 里的非 ASCII 字符替换成下划线，避免头部出现裸字节。
func contentDisposition(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r > 0x7E || r == '"' || r == '\\' {
			b.WriteByte('_')
			continue
		}
		b.WriteRune(r)
	}
	ascii := b.String()
	if ascii == "" {
		ascii = "download.pkg"
	}
	return `attachment; filename="` + ascii + `"; filename*=UTF-8''` + url.PathEscape(name)
}

func (*ServerHandler) detectSubnetCIDR() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return "192.168.1.0/24"
	}
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok && !ipnet.IP.IsLoopback() && ipnet.IP.To4() != nil {
			ipStr := ipnet.IP.String()
			if !strings.HasPrefix(ipStr, "172.") && !strings.HasPrefix(ipStr, "127.") {
				mask := ipnet.Mask
				return fmt.Sprintf("%s/%d", ipnet.IP.Mask(mask).String(), 24)
			}
		}
	}
	return "192.168.1.0/24"
}

func (*ServerHandler) detectHostIP() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return "127.0.0.1"
	}
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok && !ipnet.IP.IsLoopback() && ipnet.IP.To4() != nil {
			ipStr := ipnet.IP.String()
			if !strings.HasPrefix(ipStr, "172.") && !strings.HasPrefix(ipStr, "127.") {
				return ipStr
			}
		}
	}
	return "127.0.0.1"
}
