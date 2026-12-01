package installer

import (
	"context"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"

	"ps5-manager/internal/store"
)

// ItemState 单个安装项的状态
type ItemState string

const (
	StatePending ItemState = "pending" // 排队中
	StateRunning ItemState = "running" // 传输/安装中
	StateSuccess ItemState = "success" // 成功
	StateFailed  ItemState = "failed"  // 失败
)

// InstallItem 安装任务中的一个包（本体或某个 DLC）
type InstallItem struct {
	PackageID int64     `json:"package_id"`
	Kind      string    `json:"kind"` // "base" | "dlc"
	Title     string    `json:"title"`
	TitleID   string    `json:"title_id"`
	State     ItemState `json:"state"`
	Error     string    `json:"error,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// InstallTask 一次「传送到 PS5」的完整任务：本体 + 若干 DLC，顺序执行
type InstallTask struct {
	ID        string        `json:"id"`
	PS5IP     string        `json:"ps5_ip"`
	GameID    int64         `json:"game_id"`
	GameTitle string        `json:"game_title"`
	State     ItemState     `json:"state"` // 整体状态：pending/running/success/failed
	Items     []InstallItem `json:"items"`
	Total     int           `json:"total"`
	Done      int           `json:"done"`
	Failed    int           `json:"failed"`
	Message   string        `json:"message"`
	// Mode 安装走的是哪条路：push（直接推给主机上的监听器）或 queue（等主机来取）。
	Mode      string    `json:"mode"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
}

// TaskManager 内存中的安装任务表
type TaskManager struct {
	mu    sync.RWMutex
	tasks map[string]*InstallTask
	seq   int64
}

var DefaultTasks = &TaskManager{tasks: make(map[string]*InstallTask)}

func (tm *TaskManager) newID() string {
	tm.seq++
	return fmt.Sprintf("t%d-%d", time.Now().UnixNano(), tm.seq)
}

// maxRetainedTasks 任务表保留上限。
//
// 这张表只增不删，长期运行（一个 NAS 上一个进程跑几个月）会把每次安装的
// 完整任务连同逐条 Items 一起留在内存里，最终吃光 iStoreOS 的几百 MB。
// 保留最近 200 条足够 TV 端回看进度，更早的已经没有界面入口。
const maxRetainedTasks = 200

func (tm *TaskManager) put(t *InstallTask) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	tm.tasks[t.ID] = t
	if len(tm.tasks) > maxRetainedTasks {
		tm.evictOldestLocked(len(tm.tasks) - maxRetainedTasks)
	}
}

// evictOldestLocked 淘汰最早的任务。调用方必须持有写锁。
//
// 优先淘汰已结束的（State 不是 running）：正在安装的任务被删掉的话，
// 主机回报进度时会找不到任务，界面上那条进度就永远停在中间。
func (tm *TaskManager) evictOldestLocked(n int) {
	type cand struct {
		id string
		at time.Time
	}
	all := make([]cand, 0, len(tm.tasks))
	for id, t := range tm.tasks {
		all = append(all, cand{id: id, at: t.StartedAt})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at.Before(all[j].at) })

	removed := 0
	for _, c := range all {
		if removed >= n {
			return
		}
		if t, ok := tm.tasks[c.id]; ok && t.State == StateRunning {
			continue // 跳过进行中的任务
		}
		delete(tm.tasks, c.id)
		removed++
	}
	// 全是进行中的极端情况：仍然要腾出空间，只能按时间硬删最早的。
	for _, c := range all {
		if removed >= n {
			return
		}
		if _, ok := tm.tasks[c.id]; ok {
			delete(tm.tasks, c.id)
			removed++
		}
	}
}

// Get 返回任务快照（深拷贝，避免并发读写）
func (tm *TaskManager) Get(id string) (*InstallTask, bool) {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	t, ok := tm.tasks[id]
	if !ok {
		return nil, false
	}
	cp := *t
	cp.Items = append([]InstallItem(nil), t.Items...)
	return &cp, true
}

// List 返回当前所有安装任务快照（按开始时间倒序），供 TV 端卡片进度条轮询。
func (tm *TaskManager) List() []*InstallTask {
	tm.mu.RLock()
	out := make([]*InstallTask, 0, len(tm.tasks))
	for _, t := range tm.tasks {
		cp := *t
		cp.Items = append([]InstallItem(nil), t.Items...)
		out = append(out, &cp)
	}
	tm.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out
}

// updateItem 安全更新某项状态，并重算汇总字段
func (tm *TaskManager) updateItem(taskID string, idx int, state ItemState, errMsg string) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	t, ok := tm.tasks[taskID]
	if !ok {
		return
	}
	if idx < 0 || idx >= len(t.Items) {
		return
	}
	t.Items[idx].State = state
	t.Items[idx].Error = errMsg
	t.Items[idx].UpdatedAt = time.Now()

	done, failed := countItems(t.Items)
	t.Done = done
	t.Failed = failed
	if done+failed == len(t.Items) {
		if failed == 0 {
			t.State = StateSuccess
		} else if done == 0 {
			t.State = StateFailed
		} else {
			// 部分成功仍视为 failed（前端会展示明细）
			t.State = StateFailed
		}
		t.EndedAt = time.Now()
	}
}

func (tm *TaskManager) setRunning(taskID string) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if t, ok := tm.tasks[taskID]; ok {
		t.State = StateRunning
	}
}

// Start 创建并后台执行一个顺序安装任务，立即返回任务 ID 与初始快照
func (c *Client) Start(ctx context.Context, ps5IP string, port int, game *store.Package, dlcs []store.Package, urlBuilder func(int64) string) *InstallTask {
	task := DefaultTasks.newTask(ps5IP, game, dlcs)
	task.Mode = "push"
	DefaultTasks.put(task)

	// 安装任务在后台顺序执行，不能随发起它的 HTTP 请求结束而中断
	// （用户关掉页面时 PS5 仍在装）。WithoutCancel 保留链路信息但剥离取消信号。
	go c.runTask(context.WithoutCancel(ctx), task.ID, ps5IP, port, urlBuilder)
	return task
}

// Enqueue 把安装排进队列，等主机上的 NASdrive 自己来取。
//
// 用于目标地址上没有监听端口的普通主机（也就是只跑 NASdrive 的破解 PS5）：
// 服务端推不进去，只能等它轮询时把命令领走。
func (c *Client) Enqueue(ps5IP string, game *store.Package, dlcs []store.Package) *InstallTask {
	task := DefaultTasks.newTask(ps5IP, game, dlcs)
	task.Mode = "queue"
	task.Message = "已排队：等待 PS5 上的 NASdrive 领取任务"
	DefaultTasks.put(task)
	DefaultCommands.Add(ps5IP, task.ID, game)
	return task
}

// newTask 构造一个待执行的安装任务：本体在前，DLC 按传入顺序在后。
func (tm *TaskManager) newTask(ps5IP string, game *store.Package, dlcs []store.Package) *InstallTask {
	task := &InstallTask{
		ID:        tm.newID(),
		PS5IP:     ps5IP,
		GameID:    game.ID,
		GameTitle: displayName(game),
		State:     StatePending,
		StartedAt: time.Now(),
	}

	task.Items = append(task.Items, InstallItem{
		PackageID: game.ID,
		Kind:      "base",
		Title:     displayName(game),
		TitleID:   game.TitleID,
		State:     StatePending,
	})
	for _, d := range dlcs {
		task.Items = append(task.Items, InstallItem{
			PackageID: d.ID,
			Kind:      "dlc",
			Title:     displayName(&d),
			TitleID:   d.TitleID,
			State:     StatePending,
		})
	}
	task.Total = len(task.Items)
	return task
}

// Report 主机端回报的进度。字段刻意做得很少：主机只需要说自己走到第几步、成功还是失败。
type Report struct {
	// Step 当前正在处理第几个包（从 1 开始），0 表示还没开始。
	Step int `json:"step"`
	// Phase downloading | installing | done | error
	Phase string `json:"phase"`
	Error string `json:"error,omitempty"`
}

// Apply 把一次回报折算进任务状态。
//
// 主机端的步骤顺序与服务端一致（本体、补丁、DLC 依次下载安装），
// 所以「第 N 步」可以直接映射到第 N 个条目：之前的都算成功，当前算进行中。
func (tm *TaskManager) Apply(taskID string, rep Report) {
	switch rep.Phase {
	case "downloading", "installing":
		tm.markProgress(taskID, rep.Step)
	case "done":
		tm.finishAll(taskID, true, "")
	case "error":
		tm.failFrom(taskID, rep.Step, rep.Error)
	}
}

// markProgress 把前 step-1 项标成功、第 step 项标进行中。
func (tm *TaskManager) markProgress(taskID string, step int) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	t, ok := tm.tasks[taskID]
	if !ok {
		return
	}
	t.State = StateRunning
	for i := range t.Items {
		switch {
		case i+1 < step:
			if t.Items[i].State != StateSuccess {
				t.Items[i].State = StateSuccess
				t.Items[i].UpdatedAt = time.Now()
			}
		case i+1 == step:
			t.Items[i].State = StateRunning
			t.Items[i].UpdatedAt = time.Now()
		}
	}
	t.Done, t.Failed = countItems(t.Items)
}

// finishAll 主机说全部装完。
func (tm *TaskManager) finishAll(taskID string, ok bool, errMsg string) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	t, exists := tm.tasks[taskID]
	if !exists {
		return
	}
	for i := range t.Items {
		if ok {
			t.Items[i].State = StateSuccess
			t.Items[i].Error = ""
		} else {
			t.Items[i].State = StateFailed
			if errMsg != "" {
				t.Items[i].Error = errMsg
			}
		}
		t.Items[i].UpdatedAt = time.Now()
	}
	t.Done, t.Failed = countItems(t.Items)
	if ok {
		t.State = StateSuccess
		t.Message = "安装完成"
	} else {
		t.State = StateFailed
		t.Message = "安装失败：" + errMsg
	}
	t.EndedAt = time.Now()
}

// failFrom 从第 step 项起全部判失败（主机在中途报错，后面的包也不会再装了）。
func (tm *TaskManager) failFrom(taskID string, step int, errMsg string) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	t, ok := tm.tasks[taskID]
	if !ok {
		return
	}
	if step <= 0 {
		step = 1
	}
	for i := range t.Items {
		if i+1 < step {
			t.Items[i].State = StateSuccess
		} else if i+1 == step {
			t.Items[i].State = StateFailed
			t.Items[i].Error = errMsg
		} else {
			t.Items[i].State = StateFailed
			t.Items[i].Error = "已中止"
		}
		t.Items[i].UpdatedAt = time.Now()
	}
	t.Done, t.Failed = countItems(t.Items)
	t.State = StateFailed
	t.Message = "安装失败：" + errMsg
	t.EndedAt = time.Now()
}

// countItems 汇总成功/失败条目数。
func countItems(items []InstallItem) (done, failed int) {
	for _, it := range items {
		switch it.State {
		case StateSuccess:
			done++
		case StateFailed:
			failed++
		}
	}
	return done, failed
}

// runTask 严格顺序执行：先本体，再逐个 DLC，实时记录每一项成败
func (c *Client) runTask(ctx context.Context, taskID, ps5IP string, port int, urlBuilder func(int64) string) {
	DefaultTasks.setRunning(taskID)
	snap, ok := DefaultTasks.Get(taskID)
	if !ok {
		return
	}

	for idx := range snap.Items {
		item := snap.Items[idx]
		DefaultTasks.updateItem(taskID, idx, StateRunning, "")

		pkgURL := urlBuilder(item.PackageID)
		log.Printf("[Installer] 任务 %s 安装 (%d/%d) %s [%s] -> %s",
			taskID, idx+1, len(snap.Items), item.Title, item.Kind, pkgURL)

		// 每个包给 30 分钟超时（大体积本体可能耗时较久）
		itemCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		err := c.SendInstall(itemCtx, ps5IP, port, pkgURL)
		cancel()

		if err != nil {
			log.Printf("[Installer] 任务 %s 第 %d 项失败: %v", taskID, idx+1, err)
			DefaultTasks.updateItem(taskID, idx, StateFailed, err.Error())
			// 本体失败则终止后续（DLC 依附本体）；DLC 失败则继续尝试其余 DLC
			if item.Kind == "base" {
				for j := idx + 1; j < len(snap.Items); j++ {
					DefaultTasks.updateItem(taskID, j, StateFailed, "本体安装失败，已跳过")
				}
				break
			}
			continue
		}

		DefaultTasks.updateItem(taskID, idx, StateSuccess, "")
		// 顺序安装时给 PS5 守护进程一点缓冲，避免并发写冲突
		if idx < len(snap.Items)-1 {
			time.Sleep(2 * time.Second)
		}
	}

	// 汇总整体信息
	if t, ok := DefaultTasks.Get(taskID); ok {
		switch {
		case t.Failed == 0 && t.Done == t.Total:
			t.Message = fmt.Sprintf("全部安装成功：本体 + %d 个 DLC", t.Total-1)
		case t.Done == 0:
			t.Message = fmt.Sprintf("安装失败：%d 项全部未成功", t.Failed)
		default:
			t.Message = fmt.Sprintf("部分成功：%d 项成功，%d 项失败", t.Done, t.Failed)
		}
		t.EndedAt = time.Now()
		DefaultTasks.mu.Lock()
		if stored, ok := DefaultTasks.tasks[taskID]; ok {
			stored.Message = t.Message
			stored.EndedAt = t.EndedAt
		}
		DefaultTasks.mu.Unlock()
	}
}

// displayName 优先返回友好展示名，回退到 Title
func displayName(p *store.Package) string {
	if p == nil {
		return ""
	}
	if p.DisplayName != "" {
		return p.DisplayName
	}
	return p.Title
}
