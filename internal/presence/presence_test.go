package presence

import (
	"testing"
	"time"
)

func TestObserveAndList(t *testing.T) {
	r := New(time.Minute)
	r.Observe("10.10.10.42", "PS5React/0.1", "http")

	list := r.List()
	if len(list) != 1 {
		t.Fatalf("期望 1 台主机，实际 %d", len(list))
	}
	if list[0].IP != "10.10.10.42" {
		t.Fatalf("IP = %q", list[0].IP)
	}
	// ps5-react 的 UA 应该换算成一个能直接展示的名字。
	if list[0].Name != "PS5" {
		t.Fatalf("Name = %q，期望 PS5", list[0].Name)
	}
	if list[0].Source != "http" {
		t.Fatalf("Source = %q", list[0].Source)
	}
}

func TestObserveRejectsUnusableIPs(t *testing.T) {
	r := New(time.Minute)
	r.Observe("", "PS5React/0.1", "http")          // 空
	r.Observe("127.0.0.1", "PS5React/0.1", "http") // 回环：容器里的转发或本机
	r.Observe("not-an-ip", "PS5React/0.1", "http") // 垃圾

	if got := r.List(); len(got) != 0 {
		t.Fatalf("不该记录任何主机，实际 %v", got)
	}
}

func TestListDropsExpired(t *testing.T) {
	r := New(time.Minute)
	base := time.Now()
	r.now = func() time.Time { return base }
	r.Observe("10.10.10.42", "PS5React/0.1", "beacon")

	// 还没过期
	r.now = func() time.Time { return base.Add(30 * time.Second) }
	if got := r.List(); len(got) != 1 {
		t.Fatalf("30 秒后应仍在线，实际 %d", len(got))
	}

	// 过期后自动清掉
	r.now = func() time.Time { return base.Add(2 * time.Minute) }
	if got := r.List(); len(got) != 0 {
		t.Fatalf("2 分钟后应已过期，实际 %d", len(got))
	}
	if _, ok := r.Get("10.10.10.42"); ok {
		t.Fatal("过期条目不该还能取到")
	}
}

func TestObserveUpdatesLastSeenAndKeepsName(t *testing.T) {
	r := New(time.Minute)
	base := time.Now()
	r.now = func() time.Time { return base }
	r.Observe("10.10.10.42", "PS5React/0.1", "beacon")

	r.now = func() time.Time { return base.Add(10 * time.Second) }
	// 后来的请求没带 UA（例如 beacon 探测），不能把已知信息清空。
	r.Observe("10.10.10.42", "", "http")

	entry, ok := r.Get("10.10.10.42")
	if !ok {
		t.Fatal("主机应该还在表里")
	}
	if entry.Name != "PS5" {
		t.Fatalf("Name 被清空了: %q", entry.Name)
	}
	if entry.UserAgent != "PS5React/0.1" {
		t.Fatalf("UserAgent 被清空了: %q", entry.UserAgent)
	}
	if entry.Source != "http" {
		t.Fatalf("Source 应更新为 http，实际 %q", entry.Source)
	}
	if !entry.LastSeen.Equal(base.Add(10 * time.Second)) {
		t.Fatalf("LastSeen 没有更新: %v", entry.LastSeen)
	}
}
