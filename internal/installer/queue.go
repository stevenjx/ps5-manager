package installer

import (
	"strconv"
	"sync"
	"time"

	"ps5-manager/internal/store"
)

// 为什么需要队列：破解后的 PS5 不在局域网监听端口（payload loader 绑在 127.0.0.1:9021），
// 服务端没有任何办法「推」进去。能做的只有把命令挂在服务端，等主机上的 NASdrive
// 下次来问时取走，由主机自己完成「下载 → 安装」。
//
// 所以安装有两条路：
//   - 目标地址上确实跑着 DPI 之类会监听 9090 的安装器 → 直接 POST 推过去（老路，最省事）
//   - 否则 → 排队，主机来取（新路，零额外 payload）
type Command struct {
	ID        string    `json:"id"`
	TaskID    string    `json:"task_id"`
	IP        string    `json:"ip"`
	GameID    int64     `json:"game_id"`
	TitleID   string    `json:"title_id"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"created_at"`
	TakenAt   time.Time `json:"taken_at"`
}

// CommandQueue 待主机领取的安装命令。只在内存里，重启即丢：
// 队列里的任务本来就是「等主机来取」的瞬时状态，重启后用户重按一次即可。
type CommandQueue struct {
	mu    sync.Mutex
	items []*Command
	seq   int64
}

// DefaultCommands 全局队列，与 DefaultTasks 一样由 handler 直接使用。
var DefaultCommands = &CommandQueue{}

func (q *CommandQueue) newID() string {
	q.seq++
	return "c" + strconv.FormatInt(time.Now().UnixNano(), 36) + "-" + strconv.FormatInt(q.seq, 36)
}

// Add 为某台主机排一条安装命令。
func (q *CommandQueue) Add(ip, taskID string, pkg *store.Package) *Command {
	q.mu.Lock()
	defer q.mu.Unlock()
	cmd := &Command{
		ID:        q.newID(),
		TaskID:    taskID,
		IP:        ip,
		GameID:    pkg.ID,
		TitleID:   pkg.TitleID,
		Title:     displayName(pkg),
		CreatedAt: time.Now(),
	}
	q.items = append(q.items, cmd)
	cp := *cmd
	return &cp
}

// Take 取走某台主机最早的一条待领取命令，并标记领取时间。
//
// 同一台主机可能连着问好几次（轮询），标记后就不会重复领取同一条。
func (q *CommandQueue) Take(ip string) *Command {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, cmd := range q.items {
		if cmd.IP != ip || !cmd.TakenAt.IsZero() {
			continue
		}
		cmd.TakenAt = time.Now()
		cp := *cmd
		return &cp
	}
	return nil
}

// Remove 删除一条命令（主机回报结束后调用）。
func (q *CommandQueue) Remove(id string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	kept := q.items[:0]
	for _, cmd := range q.items {
		if cmd.ID != id {
			kept = append(kept, cmd)
		}
	}
	q.items = kept
}

// List 当前队列快照，调试用。
func (q *CommandQueue) List() []Command {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]Command, 0, len(q.items))
	for _, cmd := range q.items {
		out = append(out, *cmd)
	}
	return out
}
