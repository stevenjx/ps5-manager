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
