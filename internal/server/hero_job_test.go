package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ps5-manager/internal/meta"
)

// resetHeroJob 把全局补图任务状态恢复到空闲（测试之间互不影响）。
func resetHeroJob() {
	heroJob.mu.Lock()
	heroJob.running = false
	heroJob.total = 0
	heroJob.done = 0
	heroJob.matched = 0
	heroJob.failed = 0
	heroJob.skipped = 0
	heroJob.current = ""
	heroJob.errMsg = ""
	heroJob.mu.Unlock()
}

// TestTVFetchHeroesKeepsMutexUsable 回归：重置任务状态时不能把锁一起换掉。
//
// 曾经的写法是 heroJob = heroJobState{running: true}，这会把结构体内的
// sync.Mutex 替换成新的零值锁，紧接着的 Unlock 去解一把没锁过的锁，
// 触发 fatal error: sync: unlock of unlocked mutex —— 整个进程崩溃，
// 连 recover 都拦不住（fatal error 走的是 throw，不是 panic）。
//
// 旧实现在本测试的第一次调用就会让测试进程直接退出。
func TestTVFetchHeroesKeepsMutexUsable(t *testing.T) {
	h, _ := newOverdriveTestServer(t)
	resetHeroJob()
	t.Cleanup(resetHeroJob)

	// 该接口要求已配置 SteamGridDB，否则在进入任务重置逻辑之前就会 400。
	// 给一个假 Key 即可——空库下待补图的目标为 0，不会真的发请求。
	cfg := meta.DefaultConfig()
	cfg.SteamGridDBKey = "test-key"
	h.meta = meta.NewPipeline(cfg, t.TempDir())

	// 第一次：running=false，会重置进度并启动后台任务（空库，立刻结束）
	rec := httptest.NewRecorder()
	h.handleTVFetchHeroes(rec, httptest.NewRequest(http.MethodPost, "/api/tv/artwork/heroes", strings.NewReader("{}")))
	if rec.Code != http.StatusOK {
		t.Fatalf("首次调用 status = %d, body=%s", rec.Code, rec.Body.String())
	}

	// 状态接口还能正常加锁（说明 mutex 没被换掉）
	rec = httptest.NewRecorder()
	h.handleTVHeroStatus(rec, httptest.NewRequest(http.MethodGet, "/api/tv/artwork/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态接口 status = %d", rec.Code)
	}

	// 再点一次：可能 409（仍在跑）也可能 200（已结束），但绝不能崩
	rec = httptest.NewRecorder()
	h.handleTVFetchHeroes(rec, httptest.NewRequest(http.MethodPost, "/api/tv/artwork/heroes", strings.NewReader("{}")))
	if rec.Code != http.StatusOK && rec.Code != http.StatusConflict {
		t.Fatalf("第二次调用 status = %d", rec.Code)
	}

	// 等后台任务收尾，避免泄漏到其它用例
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		heroJob.mu.Lock()
		running := heroJob.running
		heroJob.mu.Unlock()
		if !running {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Log("后台补图任务在 3 秒内未结束（空库下通常立即完成）")
}
