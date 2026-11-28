package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ps5-manager/internal/store"
)

// newOverdriveTestServer 构造一个只带 store 的 handler（足够覆盖 Overdrive 只读接口）。
func newOverdriveTestServer(t *testing.T) (*ServerHandler, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.NewStore(filepath.Join(dir, "data.db"), filepath.Join(dir, "covers"))
	if err != nil {
		t.Fatalf("NewStore 失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	h := &ServerHandler{
		cfg:   Config{Port: 8280, ExternalIP: "192.168.1.10"},
		store: st,
	}
	return h, st
}

// seedPkg 插入一条包记录，并创建对应的假文件。
func seedPkg(t *testing.T, st *store.Store, dir string, p store.Package) store.Package {
	t.Helper()
	if p.FilePath == "" {
		p.FilePath = filepath.Join(dir, p.TitleID+"-"+p.Category+".pkg")
		if err := os.WriteFile(p.FilePath, []byte(strings.Repeat("x", 1024)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if p.FileSize == 0 {
		p.FileSize = 1024
	}
	if err := st.SavePackage(&p, nil); err != nil {
		t.Fatalf("SavePackage 失败: %v", err)
	}
	return p
}

func TestOverdrivePing(t *testing.T) {
	h, _ := newOverdriveTestServer(t)
	rec := httptest.NewRecorder()
	h.handleOverdrivePing(rec, httptest.NewRequest(http.MethodGet, "/api/overdrive/ping", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是 JSON: %v", err)
	}
	if body["ok"] != true {
		t.Errorf("ok = %v", body["ok"])
	}
	if body["service"] != overdriveServiceName {
		t.Errorf("service = %v", body["service"])
	}
}

func TestOverdriveManifestOnlyPS5AndPS4(t *testing.T) {
	h, st := newOverdriveTestServer(t)
	dir := t.TempDir()

	seedPkg(t, st, dir, store.Package{TitleID: "PPSA00001", Title: "PS5 Game", Platform: "PS5", Category: "game"})
	seedPkg(t, st, dir, store.Package{TitleID: "CUSA00002", Title: "PS4 Game", Platform: "PS4", Category: "game"})
	seedPkg(t, st, dir, store.Package{TitleID: "BLES00003", Title: "PS3 Game", Platform: "PS3", Category: "game"})
	seedPkg(t, st, dir, store.Package{TitleID: "0100000000000001", Title: "Switch Game", Platform: "SWITCH", Category: "game"})
	// DLC 不应出现在 manifest（manifest 只列本体）
	seedPkg(t, st, dir, store.Package{TitleID: "PPSA00001", Title: "PS5 DLC", Platform: "PS5", Category: "dlc"})
	// 补丁同理
	seedPkg(t, st, dir, store.Package{TitleID: "PPSA00001", Title: "PS5 Patch", Platform: "PS5", Category: "patch", Version: "01.001.000"})

	rec := httptest.NewRecorder()
	h.handleOverdriveManifest(rec, httptest.NewRequest(http.MethodGet, "/api/overdrive/manifest", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}

	var mf odManifest
	if err := json.Unmarshal(rec.Body.Bytes(), &mf); err != nil {
		t.Fatalf("解析失败: %v", err)
	}

	if mf.Count != 2 || len(mf.Games) != 2 {
		t.Fatalf("manifest 数量 = %d/%d, 期望 2（只含 PS5+PS4 本体）: %+v",
			mf.Count, len(mf.Games), mf.Games)
	}
	for _, g := range mf.Games {
		if g.Platform != "PS5" && g.Platform != "PS4" {
			t.Errorf("出现了不该暴露的平台: %s (%s)", g.Platform, g.ID)
		}
		if g.ID == "BLES00003" || strings.HasPrefix(g.ID, "0100") {
			t.Errorf("PS3 / Switch 不应出现在 manifest: %s", g.ID)
		}
	}

	// PS5 那条应带上补丁与 DLC 标记
	for _, g := range mf.Games {
		if g.ID == "PPSA00001" {
			if !g.HasPatch || !g.HasDLC {
				t.Errorf("PPSA00001 应标记 has_patch/has_dlc，实际 %+v", g)
			}
			if g.PackageCount != 3 {
				t.Errorf("PackageCount = %d, 期望 3（本体+补丁+DLC）", g.PackageCount)
			}
		}
	}
}

func TestOverdriveReleasesOrderAndPlatform(t *testing.T) {
	h, st := newOverdriveTestServer(t)
	dir := t.TempDir()

	// 故意乱序插入，验证输出顺序由查询保证：本体 → 补丁 → DLC
	seedPkg(t, st, dir, store.Package{TitleID: "PPSA00010", Title: "DLC A", Platform: "PS5", Category: "dlc"})
	seedPkg(t, st, dir, store.Package{TitleID: "PPSA00010", Title: "Game", Platform: "PS5", Category: "game", Version: "01.000.000"})
	seedPkg(t, st, dir, store.Package{TitleID: "PPSA00010", Title: "Patch", Platform: "PS5", Category: "patch", Version: "01.002.000"})

	rec := httptest.NewRecorder()
	h.handleOverdriveReleases(rec, httptest.NewRequest(http.MethodGet, "/api/overdrive/releases/PPSA00010", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}

	var body struct {
		TitleID  string      `json:"title_id"`
		Count    int         `json:"count"`
		Releases []odRelease `json:"releases"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if body.Count != 3 || len(body.Releases) != 3 {
		t.Fatalf("releases 数量 = %d", body.Count)
	}
	wantKinds := []string{"base", "patch", "dlc"}
	for i, want := range wantKinds {
		if body.Releases[i].Kind != want {
			t.Errorf("第 %d 项 kind = %q, 期望 %q", i, body.Releases[i].Kind, want)
		}
	}

	// URL 必须是绝对地址、带端口、带文件名
	u := body.Releases[0].URL
	if !strings.HasPrefix(u, "http://192.168.1.10:8280/download/") {
		t.Errorf("URL = %q", u)
	}
	if !strings.Contains(u, body.Releases[0].Filename) {
		t.Errorf("URL 未包含文件名: %q", u)
	}
}

func TestOverdriveReleasesRejectsNonPS(t *testing.T) {
	h, st := newOverdriveTestServer(t)
	dir := t.TempDir()
	seedPkg(t, st, dir, store.Package{TitleID: "BLES00003", Title: "PS3 Game", Platform: "PS3", Category: "game"})

	rec := httptest.NewRecorder()
	h.handleOverdriveReleases(rec, httptest.NewRequest(http.MethodGet, "/api/overdrive/releases/BLES00003", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("PS3 应返回 404，实际 %d", rec.Code)
	}

	// 不存在的 TitleID
	rec = httptest.NewRecorder()
	h.handleOverdriveReleases(rec, httptest.NewRequest(http.MethodGet, "/api/overdrive/releases/NOPE00000", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("未知 TitleID 应返回 404，实际 %d", rec.Code)
	}
}

func TestOverdriveManifestCarriesStoreFields(t *testing.T) {
	h, st := newOverdriveTestServer(t)
	dir := t.TempDir()

	base := seedPkg(t, st, dir, store.Package{
		TitleID: "PPSA00100", Title: "Chinese Title", DisplayName: "中文名",
		Platform: "PS5", Category: "game", Version: "01.000.000",
	})
	seedPkg(t, st, dir, store.Package{TitleID: "PPSA00100", Title: "Patch", Platform: "PS5", Category: "patch", FileSize: 2048})
	seedPkg(t, st, dir, store.Package{TitleID: "PPSA00100", Title: "DLC", Platform: "PS5", Category: "dlc", FileSize: 512})

	// SavePackage 不回填主键，从库里取回真实 ID 再写元数据。
	games, gerr := st.GetGames("")
	if gerr != nil || len(games) == 0 {
		t.Fatalf("找不到刚插入的本体: %v", gerr)
	}
	base = games[0]

	if err := st.UpdateMetadata(base.ID, &store.Meta{
		Summary:     "第一段简介，足够长以便被识别为正文。\n\n第二段简介，同样有内容。",
		ReleaseDate: "2024-03-15",
		Developer:   "Studio",
		Publisher:   "Publisher",
		Genres:      []string{"Action", "RPG"},
		Rating:      87,
		Hero:        "https://cdn.example/hero.jpg",
		Logo:        "https://cdn.example/logo.png",
		Screenshots: []string{"https://cdn.example/1.jpg", "https://cdn.example/2.jpg"},
	}); err != nil {
		t.Fatalf("UpdateMetadata: %v", err)
	}

	rec := httptest.NewRecorder()
	h.handleOverdriveManifest(rec, httptest.NewRequest(http.MethodGet, "/api/overdrive/manifest", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var mf odManifest
	if err := json.Unmarshal(rec.Body.Bytes(), &mf); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if mf.API != overdriveAPIVersion {
		t.Errorf("api = %d", mf.API)
	}
	if len(mf.Games) != 1 {
		t.Fatalf("games = %d", len(mf.Games))
	}
	g := mf.Games[0]
	if g.ID != "PPSA00100" || g.GameID != base.ID {
		t.Errorf("id/game_id = %q/%d", g.ID, g.GameID)
	}
	if g.Title != "中文名" {
		t.Errorf("title = %q", g.Title)
	}
	if g.CoverURL != "/api/overdrive/cover/"+itoa(base.ID) {
		t.Errorf("cover_url = %q", g.CoverURL)
	}
	if g.HeroURL == "" || g.LogoURL == "" {
		t.Errorf("hero/logo 未代理: %+v", g)
	}
	// 清单只带首段简介与 hero/logo；截图与完整段落走详情接口。
	if len(g.Screenshots) != 0 {
		t.Errorf("manifest 不应携带截图: %v", g.Screenshots)
	}
	if g.Rating != 87 || g.Year != 2024 {
		t.Errorf("rating/year = %d/%d", g.Rating, g.Year)
	}
	if g.Summary == "" || len(g.About) != 0 {
		t.Errorf("summary/about = %q / %v", g.Summary, g.About)
	}
	if g.SizeBytes != 1024+2048+512 {
		t.Errorf("size_bytes = %d, 期望三包合计", g.SizeBytes)
	}
	if !g.HasPatch || !g.HasDLC || g.PackageCount != 3 {
		t.Errorf("patch/dlc/count = %v/%v/%d", g.HasPatch, g.HasDLC, g.PackageCount)
	}
	if len(g.Genres) != 2 || g.Developer != "Studio" || g.Publisher != "Publisher" {
		t.Errorf("元数据字段缺失: %+v", g)
	}

	// ping 现在能秒回库统计
	if got := h.odGames.Load(); got != 1 {
		t.Errorf("ping games = %d", got)
	}
}

func TestOverdriveManifestSkipsMissingFiles(t *testing.T) {
	h, st := newOverdriveTestServer(t)
	dir := t.TempDir()

	kept := seedPkg(t, st, dir, store.Package{TitleID: "PPSA00200", Title: "Here", Platform: "PS5", Category: "game"})
	gone := seedPkg(t, st, dir, store.Package{TitleID: "PPSA00201", Title: "Gone", Platform: "PS5", Category: "game"})
	if err := os.Remove(gone.FilePath); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.handleOverdriveManifest(rec, httptest.NewRequest(http.MethodGet, "/api/overdrive/manifest", nil))
	var mf odManifest
	if err := json.Unmarshal(rec.Body.Bytes(), &mf); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(mf.Games) != 1 || mf.Games[0].ID != kept.TitleID {
		t.Fatalf("应只保留文件仍存在的游戏: %+v", mf.Games)
	}
}

func TestOverdriveGameDetail(t *testing.T) {
	h, st := newOverdriveTestServer(t)
	dir := t.TempDir()
	seedPkg(t, st, dir, store.Package{TitleID: "PPSA00300", Title: "Detail", Platform: "PS5", Category: "game"})
	seedPkg(t, st, dir, store.Package{TitleID: "PPSA00300", Title: "Patch", Platform: "PS5", Category: "patch"})
	games, gerr := st.GetGames("")
	if gerr != nil || len(games) == 0 {
		t.Fatalf("找不到刚插入的本体: %v", gerr)
	}
	if err := st.UpdateMetadata(games[0].ID, &store.Meta{
		Summary:     "第一段。\n\n第二段。",
		Screenshots: []string{"https://cdn.example/1.jpg", "https://cdn.example/2.jpg"},
	}); err != nil {
		t.Fatalf("UpdateMetadata: %v", err)
	}

	rec := httptest.NewRecorder()
	h.handleOverdriveGame(rec, httptest.NewRequest(http.MethodGet, "/api/overdrive/games/ppsa00300", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Game     odGame      `json:"game"`
		Releases []odRelease `json:"releases"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if body.Game.ID != "PPSA00300" || body.Game.PackageCount != 2 || !body.Game.HasPatch {
		t.Errorf("game = %+v", body.Game)
	}
	if len(body.Releases) != 2 || body.Releases[0].Kind != "base" || body.Releases[1].Kind != "patch" {
		t.Errorf("releases = %+v", body.Releases)
	}
	if len(body.Game.About) != 2 || len(body.Game.Screenshots) != 2 {
		t.Errorf("详情应带完整段落与截图: about=%v shots=%v", body.Game.About, body.Game.Screenshots)
	}

	// 非白名单平台 / 未知 ID
	for _, path := range []string{"/api/overdrive/games/BLES00003", "/api/overdrive/games/NOPE00000"} {
		rec = httptest.NewRecorder()
		h.handleOverdriveGame(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d", path, rec.Code)
		}
	}
}

func TestOverdriveDownloadURLUsesRequestHost(t *testing.T) {
	h, st := newOverdriveTestServer(t)
	h.cfg.ExternalIP = "" // 模拟未配置 EXTERNAL_IP 的 Docker 部署
	dir := t.TempDir()
	seedPkg(t, st, dir, store.Package{TitleID: "PPSA00400", Title: "Host", Platform: "PS5", Category: "game"})

	req := httptest.NewRequest(http.MethodGet, "/api/overdrive/releases/PPSA00400", nil)
	req.Host = "192.168.1.50:8280"
	rec := httptest.NewRecorder()
	h.handleOverdriveReleases(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body struct {
		Releases []odRelease `json:"releases"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if !strings.HasPrefix(body.Releases[0].URL, "http://192.168.1.50:8280/download/") {
		t.Errorf("URL = %q，应回退到请求 Host", body.Releases[0].URL)
	}
}

func TestCORSMiddleware(t *testing.T) {
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	h := CORS(next)

	// 预检请求：直接 204，不进入下游
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodOptions, "/api/overdrive/ping", nil))
	if rec.Code != http.StatusNoContent {
		t.Errorf("OPTIONS status = %d", rec.Code)
	}
	if called {
		t.Error("OPTIONS 不应进入下游 handler")
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Allow-Origin = %q", got)
	}

	// 普通请求：透传并带上 CORS 头
	called = false
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/overdrive/ping", nil))
	if !called || rec.Code != http.StatusOK {
		t.Error("GET 应透传到下游")
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Allow-Origin = %q", got)
	}
	if !strings.Contains(rec.Header().Get("Access-Control-Expose-Headers"), "Content-Range") {
		t.Error("应暴露 Content-Range，否则浏览器端读不到分片信息")
	}
}

func TestDownloadHeadersAndRange(t *testing.T) {
	h, st := newOverdriveTestServer(t)
	dir := t.TempDir()

	p := seedPkg(t, st, dir, store.Package{
		TitleID: "PPSA00020", Title: "Game", Platform: "PS5", Category: "game",
		FilePath: filepath.Join(dir, "CUSA 中文 名.pkg"),
	})
	if err := os.WriteFile(p.FilePath, []byte(strings.Repeat("y", 4096)), 0o644); err != nil {
		t.Fatal(err)
	}

	// 带文件名段
	rec := httptest.NewRecorder()
	h.handleDownload(rec, httptest.NewRequest(http.MethodGet, "/download/1/My%20Game.pkg", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Accept-Ranges"); got != "bytes" {
		t.Errorf("Accept-Ranges = %q", got)
	}
	cd := rec.Header().Get("Content-Disposition")
	if !strings.Contains(cd, "attachment;") || !strings.Contains(cd, "filename*=UTF-8''") {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if !strings.Contains(cd, "My%20Game.pkg") {
		t.Errorf("应使用 URL 里的文件名: %q", cd)
	}

	// Range 请求应返回 206
	req := httptest.NewRequest(http.MethodGet, "/download/1/My%20Game.pkg", nil)
	req.Header.Set("Range", "bytes=0-99")
	rec = httptest.NewRecorder()
	h.handleDownload(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Errorf("Range 请求 status = %d, 期望 206", rec.Code)
	}
	if cr := rec.Header().Get("Content-Range"); cr == "" {
		t.Error("缺少 Content-Range")
	}
}

func TestContentDispositionAsciiFallback(t *testing.T) {
	cd := contentDisposition("塞尔达 传说.pkg")
	// ASCII 部分不能含裸中文，但要保留扩展名
	if strings.Contains(cd, "塞尔达") {
		t.Errorf("filename= 部分不应出现中文: %q", cd)
	}
	if !strings.Contains(cd, ".pkg") {
		t.Errorf("应保留扩展名: %q", cd)
	}
	if !strings.Contains(cd, "filename*=UTF-8''") {
		t.Errorf("缺少 RFC 5987 形式: %q", cd)
	}
}

// TestOverdriveOfflinePageFallback 未跑过刮削时，接口也要能给出 Overdrive 的简介与截图。
func TestOverdriveOfflinePageFallback(t *testing.T) {
	h, st := newOverdriveTestServer(t)

	// 离线介绍：只有「欧美版」编号 PPSA20397，用户手上是港版 PPSA26397。
	cfgDir := t.TempDir()
	h.cfg.ConfigDir = cfgDir
	pageDir := filepath.Join(cfgDir, "overdrive_games")
	if err := os.MkdirAll(pageDir, 0o755); err != nil {
		t.Fatal(err)
	}
	page := `{
	  "id":"PPSA20397","title":"Alpha Game","platform":"ps5",
	  "developer":"Studio X","publisher":"Pub Y","release_date":"2024-05-01","metacritic":88,
	  "genres":["Action"],
	  "cover":"https://img.example.com/cover.jpg",
	  "hero":"https://img.example.com/hero.jpg",
	  "summary":"第一段简介",
	  "about":["第一段简介","第二段简介"],
	  "shots":[{"url":"https://img.example.com/s1.jpg"},{"url":"https://img.example.com/s2.jpg"}]
	}`
	if err := os.WriteFile(filepath.Join(pageDir, "PPSA20397.json"), []byte(page), 0o644); err != nil {
		t.Fatal(err)
	}

	// 只有编号、没有 TITLE 的文件：靠展示名兜底匹配。
	betaPage := `{"id":"PPSA88888","title":"Beta Game","platform":"ps5","summary":"beta summary","about":["beta summary"]}`
	if err := os.WriteFile(filepath.Join(pageDir, "PPSA88888.json"), []byte(betaPage), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	seedPkg(t, st, dir, store.Package{
		TitleID: "PPSA26397", Title: "Alpha Game", Platform: "PS5", Category: "game",
	})
	seedPkg(t, st, dir, store.Package{
		TitleID: "PPSA77777", Title: "PPSA77777", DisplayName: "Beta Game", Platform: "PS5", Category: "game",
	})
	// SavePackage 不回填主键，取回真实记录再断言素材地址。
	pkgs, err := st.GetPackagesByTitleID("PPSA26397")
	if err != nil || len(pkgs) == 0 {
		t.Fatalf("找不到刚插入的本体: %v", err)
	}
	base := pkgs[0]

	// ---- manifest：首段简介 + 类型 / 开发商，但不带截图 ----
	rec := httptest.NewRecorder()
	h.handleOverdriveManifest(rec, httptest.NewRequest(http.MethodGet, "/api/overdrive/manifest", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("manifest status = %d", rec.Code)
	}
	var manifest struct {
		Games []struct {
			ID          string   `json:"id"`
			Summary     string   `json:"summary"`
			Developer   string   `json:"developer"`
			Genres      []string `json:"genres"`
			Screenshots []string `json:"screenshots"`
			HeroURL     string   `json:"hero_url"`
		} `json:"games"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &manifest); err != nil {
		t.Fatalf("manifest 不是 JSON: %v", err)
	}
	if len(manifest.Games) != 2 {
		t.Fatalf("manifest games = %d", len(manifest.Games))
	}
	g := manifest.Games[0]
	if g.ID != "PPSA26397" {
		t.Fatalf("首条应是按标题匹配的 Alpha，实际 %s", g.ID)
	}
	if g.Summary != "第一段简介" || g.Developer != "Studio X" || len(g.Genres) != 1 {
		t.Errorf("manifest 未套用离线介绍: %+v", g)
	}
	if len(g.Screenshots) != 0 {
		t.Errorf("manifest 不应携带截图: %v", g.Screenshots)
	}
	if g.HeroURL == "" {
		t.Error("有 hero 时应给出 hero_url")
	}
	// 标题就是编号时，用展示名匹配到 Beta 的介绍。
	beta := manifest.Games[1]
	if beta.ID != "PPSA77777" || beta.Summary != "beta summary" {
		t.Errorf("展示名兜底未生效: %+v", beta)
	}

	// ---- detail：完整段落 + 截图（都走素材代理）----
	rec = httptest.NewRecorder()
	h.handleOverdriveGame(rec, httptest.NewRequest(http.MethodGet, "/api/overdrive/games/PPSA26397", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("detail status = %d: %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Game odGame `json:"game"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("detail 不是 JSON: %v", err)
	}
	if len(detail.Game.About) != 2 {
		t.Errorf("about = %v", detail.Game.About)
	}
	if len(detail.Game.Screenshots) != 2 {
		t.Fatalf("screenshots = %v", detail.Game.Screenshots)
	}
	want := "/api/overdrive/art/" + itoa(base.ID) + "?kind=screenshot&i=1"
	if detail.Game.Screenshots[1] != want {
		t.Errorf("screenshot[1] = %q, want %q", detail.Game.Screenshots[1], want)
	}

	// ---- 素材候选：离线介绍里的地址要排在前面 ----
	game, err := st.GetPackageByID(base.ID)
	if err != nil || game == nil {
		t.Fatalf("GetPackageByID: %v", err)
	}
	cands := h.odArtCandidates(game, "screenshot", 1)
	if len(cands) == 0 || cands[0] != "https://img.example.com/s2.jpg" {
		t.Errorf("截图候选 = %v", cands)
	}
	if cover := h.odArtCandidates(game, "cover", -1); len(cover) == 0 || cover[0] != "https://img.example.com/cover.jpg" {
		t.Errorf("封面候选 = %v", cover)
	}
}

// TestOverdriveManifestETag 清单校验值只随内容变化。
//
// 两次请求之间只有 generated_at 不同，ETag 必须一致，否则客户端永远拿不到 304，
// 每次都白白重下几 MB。
func TestOverdriveManifestETag(t *testing.T) {
	h, st := newOverdriveTestServer(t)
	dir := t.TempDir()
	seedPkg(t, st, dir, store.Package{TitleID: "PPSA00200", Title: "Game A", Platform: "PS5", Category: "game"})
	seedPkg(t, st, dir, store.Package{TitleID: "CUSA00201", Title: "Game B", Platform: "PS4", Category: "game"})

	get := func(ifNoneMatch string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/overdrive/manifest", nil)
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		rec := httptest.NewRecorder()
		h.handleOverdriveManifest(rec, req)
		return rec
	}

	first := get("")
	if first.Code != http.StatusOK {
		t.Fatalf("首次 status = %d", first.Code)
	}
	etag := first.Header().Get("ETag")
	if !strings.HasPrefix(etag, `W/"`) || !strings.HasSuffix(etag, `"`) {
		t.Fatalf("ETag 格式不对: %q", etag)
	}

	// 内容没变：同一 ETag，且带上它之后是 304 且无响应体。
	second := get("")
	if second.Header().Get("ETag") != etag {
		t.Fatalf("内容未变但 ETag 变了: %q -> %q", etag, second.Header().Get("ETag"))
	}
	hit := get(etag)
	if hit.Code != http.StatusNotModified {
		t.Fatalf("命中 If-None-Match 时 status = %d, 期望 304", hit.Code)
	}
	if hit.Body.Len() != 0 {
		t.Errorf("304 不应带响应体，实际 %d 字节", hit.Body.Len())
	}
	if hit.Header().Get("ETag") != etag {
		t.Errorf("304 应回带 ETag，实际 %q", hit.Header().Get("ETag"))
	}

	// 多值与 * 都要认；弱前缀可省略。
	for _, header := range []string{
		`"other", ` + etag,
		strings.TrimPrefix(etag, "W/"),
		"*",
	} {
		if rec := get(header); rec.Code != http.StatusNotModified {
			t.Errorf("If-None-Match: %q 应命中，实际 %d", header, rec.Code)
		}
	}
	for _, header := range []string{`W/"deadbeef"`, `"deadbeef"`} {
		if rec := get(header); rec.Code != http.StatusOK {
			t.Errorf("If-None-Match: %q 不应命中，实际 %d", header, rec.Code)
		}
	}

	// 新增一款游戏后 ETag 必须变化，否则客户端会一直显示旧库。
	seedPkg(t, st, dir, store.Package{TitleID: "PPSA00202", Title: "Game C", Platform: "PS5", Category: "game"})
	after := get(etag)
	if after.Code != http.StatusOK {
		t.Fatalf("库变化后仍返回 %d，客户端会拿到过期清单", after.Code)
	}
	if after.Header().Get("ETag") == etag {
		t.Errorf("库变化后 ETag 未变: %q", etag)
	}
}

// TestOverdriveManifestETagIgnoresFilterOrder 平台筛选参与摘要：不同筛选结果是不同表示。
func TestOverdriveManifestETagPerPlatform(t *testing.T) {
	h, st := newOverdriveTestServer(t)
	dir := t.TempDir()
	seedPkg(t, st, dir, store.Package{TitleID: "PPSA00300", Title: "PS5 Only", Platform: "PS5", Category: "game"})
	seedPkg(t, st, dir, store.Package{TitleID: "CUSA00301", Title: "PS4 Only", Platform: "PS4", Category: "game"})

	etagFor := func(platform string) string {
		rec := httptest.NewRecorder()
		h.handleOverdriveManifest(rec, httptest.NewRequest(http.MethodGet, "/api/overdrive/manifest?platform="+platform, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("platform=%s status = %d", platform, rec.Code)
		}
		return rec.Header().Get("ETag")
	}

	all, ps5, ps4 := etagFor(""), etagFor("PS5"), etagFor("PS4")
	if all == ps5 || all == ps4 || ps5 == ps4 {
		t.Errorf("不同筛选应得到不同 ETag: all=%q ps5=%q ps4=%q", all, ps5, ps4)
	}
}

// TestOdEtagMatches 直接覆盖匹配函数的边界。
func TestOdEtagMatches(t *testing.T) {
	const etag = `W/"abc123"`
	cases := []struct {
		header string
		want   bool
	}{
		{"", false},
		{etag, true},
		{`"abc123"`, true},
		{`  W/"abc123"  `, true},
		{`"nope", W/"abc123"`, true},
		{"*", true},
		{`"abc12"`, false},
		{`W/"abc1234"`, false},
	}
	for _, c := range cases {
		if got := odEtagMatches(c.header, etag); got != c.want {
			t.Errorf("odEtagMatches(%q) = %v, want %v", c.header, got, c.want)
		}
	}
	if odEtagMatches(etag, "") {
		t.Error("空 ETag 不应匹配")
	}
}
