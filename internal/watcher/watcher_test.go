package watcher

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newTestWatcher(t *testing.T, dirs ...string) *Watcher {
	t.Helper()
	return New(nil, func() []string { return dirs }, time.Second)
}

// 根目录没变时不该重新遍历；新增一个游戏目录后必须重新遍历。
func TestRootsUnchanged(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.pkg"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	w := newTestWatcher(t, root)
	if _, roots := w.scan(); len(roots) != 1 {
		t.Fatalf("基线应记录 1 个根目录，得到 %v", roots)
	}
	if !w.rootsUnchanged() {
		t.Error("没有任何改动，应判定为未变化")
	}

	// 直接子项增删会改根目录 mtime —— 这正是要抓的变化。
	time.Sleep(10 * time.Millisecond) // 有些文件系统 mtime 精度是秒
	if err := os.WriteFile(filepath.Join(root, "b.pkg"), []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	if w.rootsUnchanged() {
		t.Error("根目录里新增了文件，应判定为已变化")
	}
}

// 目录不可用（例如挂载掉线）不该被当成变化，否则每次轮询都会触发一次全量遍历。
func TestRootsUnchanged_MissingRoot(t *testing.T) {
	root := t.TempDir()
	w := newTestWatcher(t, root)
	w.scan()

	if !w.rootsUnchanged() {
		t.Error("根目录仍在，应判定为未变化")
	}

	gone := filepath.Join(root, "nope")
	w2 := newTestWatcher(t, gone)
	w2.scan()
	if !w2.rootsUnchanged() {
		t.Error("根目录不可用时两边都是空的，应判定为未变化")
	}
}

// 目录列表变化（用户在设置里换了游戏目录）必须触发一次重新遍历。
func TestRootsUnchanged_RootListChanged(t *testing.T) {
	first := t.TempDir()
	second := t.TempDir()

	dirs := []string{first}
	w := New(nil, func() []string { return dirs }, time.Second)
	w.scan()

	dirs = append(dirs, second)
	if w.rootsUnchanged() {
		t.Error("根目录数量变了，应判定为已变化")
	}
}

// 快照必须覆盖 scanner 支持的全部后缀，否则该格式的新增 / 删除永远抓不到。
func TestScanTracksAllSupportedExtensions(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a.pkg", "b.pkg", "ignore.txt", "skip.iso", "skip.xci"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	w := newTestWatcher(t, root)
	snap, _ := w.scan()

	for _, name := range []string{"a.pkg", "b.pkg"} {
		if _, ok := snap[filepath.Join(root, name)]; !ok {
			t.Errorf("%s 应被纳入快照", name)
		}
	}
	for _, name := range []string{"ignore.txt", "skip.iso", "skip.xci"} {
		if _, ok := snap[filepath.Join(root, name)]; ok {
			t.Errorf("%s 不该纳入快照", name)
		}
	}
}
