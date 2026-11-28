// Package presence 记录「谁在跟本服务说话」，用来在网页上认出局域网里的 PS5。
//
// 为什么不能靠扫端口：破解后的 PS5 不在局域网监听任何端口——payload loader 绑在
// 127.0.0.1:9021，只对主机自己可见。所以对 9090 / 12800 做主动探测永远打不中，
// 除非用户额外装了 DPI 之类的监听器。
//
// 唯一可靠的信号是主机自己连过来的连接：
//   - NASdrive 启动时向 48620 发 UDP 广播，beacon 收到后源地址就是主机
//   - 之后它对 /api/overdrive/* 与 /download/* 的每个 HTTP 请求都带着来源 IP
//
// 这里只做内存记账，不落盘：主机关机后条目自然过期，不需要清理逻辑。
package presence

import (
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

// DefaultTTL 多久没说话就不再算「在线」。
//
// 5 分钟足够覆盖一次商店浏览的停顿（清单 / 封面 / 下载都是零散请求），
// 又不会让关掉的主机在列表里赖太久。
const DefaultTTL = 5 * time.Minute

// Console 一台连过本服务的主机。
type Console struct {
	IP        string    `json:"ip"`
	Name      string    `json:"name"`
	UserAgent string    `json:"user_agent"`
	Source    string    `json:"source"` // beacon | http
	LastSeen  time.Time `json:"last_seen"`
}

// Registry 在线主机表。零值不可用，请用 New。
type Registry struct {
	mu   sync.RWMutex
	byIP map[string]*Console
	ttl  time.Duration
	// now 可注入，测试里用来把时间推快。
	now func() time.Time
}

// New 创建注册表。ttl <= 0 时用 DefaultTTL。
func New(ttl time.Duration) *Registry {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	return &Registry{
		byIP: make(map[string]*Console),
		ttl:  ttl,
		now:  time.Now,
	}
}

// Observe 记录一次「这台主机刚刚连过来」。
//
// ip 为空或不是合法地址时直接忽略：调用方可能从 RemoteAddr 解析失败，
// 不能因此把垃圾写进表里。
func (r *Registry) Observe(ip, userAgent, source string) {
	ip = strings.TrimSpace(ip)
	if ip == "" || net.ParseIP(ip) == nil {
		return
	}
	// 回环地址是本机自己（容器里也可能是 Docker 网关转发），不是主机。
	if parsed := net.ParseIP(ip); parsed.IsLoopback() {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.byIP[ip]
	if !ok {
		entry = &Console{IP: ip}
		r.byIP[ip] = entry
	}
	entry.LastSeen = r.now()
	if source != "" {
		entry.Source = source
	}
	if userAgent != "" {
		entry.UserAgent = userAgent
	}
	if entry.Name == "" {
		entry.Name = nameFor(userAgent)
	}
}

// List 返回仍然在线的主机，最近说话的排前面。
func (r *Registry) List() []Console {
	r.mu.Lock()
	defer r.mu.Unlock()

	cutoff := r.now().Add(-r.ttl)
	out := make([]Console, 0, len(r.byIP))
	for ip, entry := range r.byIP {
		if entry.LastSeen.Before(cutoff) {
			// 顺手清掉过期条目，省得表无限增长。
			delete(r.byIP, ip)
			continue
		}
		out = append(out, *entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen.After(out[j].LastSeen) })
	return out
}

// Get 取单个主机，不在线时 ok 为 false。
func (r *Registry) Get(ip string) (Console, bool) {
	ip = strings.TrimSpace(ip)
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.byIP[ip]
	if !ok {
		return Console{}, false
	}
	if entry.LastSeen.Before(r.now().Add(-r.ttl)) {
		delete(r.byIP, ip)
		return Console{}, false
	}
	return *entry, true
}

// nameFor 从 User-Agent 猜一个展示名。
//
// NASdrive 走 ps5-react 的 HTTP 客户端，UA 固定是 PS5React/x.y；主机名拿不到，
// 用固定名比空着好看，也便于前端直接显示「PS5」。
func nameFor(userAgent string) string {
	if strings.HasPrefix(strings.ToLower(userAgent), "ps5react/") {
		return "PS5"
	}
	return ""
}
