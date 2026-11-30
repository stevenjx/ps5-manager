package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"ps5-manager/internal/installer"
	"ps5-manager/internal/store"
)

// progressItem 对应 /api/v1/progress 输出的一项。
type progressItem struct {
	GameID  int64   `json:"game_id"`
	Percent float64 `json:"percent"`
	Done    int     `json:"done"`
	Total   int     `json:"total"`
	State   string  `json:"state"`
	Mode    string  `json:"mode"`
}

func readProgress(t *testing.T, h *ServerHandler) []progressItem {
	t.Helper()
	rec := httptest.NewRecorder()
	h.handleProgress(rec, httptest.NewRequest(http.MethodGet, "/api/v1/progress", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Data []progressItem `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("响应不是合法 JSON: %v (%s)", err, rec.Body.String())
	}
	return payload.Data
}

// 卡片进度条依赖这个接口：它过去恒返回空数组，前端每秒轮询一次却永远没有数据。
func TestProgressReportsActiveInstall(t *testing.T) {
	h, _ := newOverdriveTestServer(t)

	game := &store.Package{ID: 7001, TitleID: "PPSA70001", Title: "Demo"}
	task := installer.NewClient().Enqueue("127.0.0.1", game, nil)
	t.Cleanup(func() { installer.DefaultCommands.Remove(task.ID) })

	items := readProgress(t, h)
	if len(items) != 1 {
		t.Fatalf("进行中的任务应输出 1 项，得到 %d 项: %+v", len(items), items)
	}
	got := items[0]
	if got.GameID != game.ID || got.Total != 1 || got.State != "pending" || got.Mode != "queue" {
		t.Fatalf("任务字段不符: %+v", got)
	}

	// 主机回报「装完」之后不该再出现在卡片进度里
	installer.DefaultTasks.Apply(task.ID, installer.Report{Step: 1, Phase: "done"})
	if items := readProgress(t, h); len(items) != 0 {
		t.Fatalf("已完成的任务不该继续上报，得到 %+v", items)
	}
}
