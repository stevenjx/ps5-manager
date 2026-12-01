package fsprobe

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// reset 把熔断状态清掉，避免一个用例影响下一个。
func reset() {
	downUntil.Store(0)
}

func TestExistsReportsRealFiles(t *testing.T) {
	reset()
	dir := t.TempDir()
	file := filepath.Join(dir, "a.pkg")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	if !Exists(file) {
		t.Errorf("Exists(%q) = false, want true", file)
	}
	if Exists(filepath.Join(dir, "missing.pkg")) {
		t.Errorf("Exists on a missing file = true, want false")
	}
	if !Exists(dir) {
		t.Errorf("Exists on a directory = false, want true")
	}
}

// 熔断期间必须直接判定不可用，不再发起系统调用：这正是避免「每个路径一个
// 卡住的 goroutine」的关键。
func TestDownShortCircuitsWithoutTouchingTheFilesystem(t *testing.T) {
	reset()
	dir := t.TempDir()
	file := filepath.Join(dir, "a.pkg")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	markDown()
	if !Down() {
		t.Fatal("Down() = false after markDown")
	}
	if Exists(file) {
		t.Errorf("Exists(%q) = true while the storage is down, want false", file)
	}
	if _, err := Stat(file); err != ErrUnavailable {
		t.Errorf("Stat while down returned %v, want ErrUnavailable", err)
	}

	reset()
	if Down() {
		t.Error("Down() = true after reset")
	}
	if !Exists(file) {
		t.Errorf("Exists(%q) = false after the cooldown expired", file)
	}
}

func TestDownExpires(t *testing.T) {
	reset()
	// 把截止时间设成过去，等价于冷却结束。
	downUntil.Store(time.Now().Add(-time.Second).UnixNano())
	if Down() {
		t.Error("Down() = true after the deadline passed")
	}
}

// resetCache 清空存在性缓存，避免一个用例影响下一个。
func resetCache() {
	existsCache.Lock()
	existsCache.m = nil
	existsCache.Unlock()
}

// 存在性缓存的意义：同一屏多端并发刷新时，不能对同一个 NAS 文件反复 stat。
// 这里用「删掉文件后缓存仍然报存在」来证明命中，用「清缓存后立刻报不存在」证明之前是缓存。
func TestExistsCachedReusesResultWithinTTL(t *testing.T) {
	reset()
	resetCache()
	dir := t.TempDir()
	file := filepath.Join(dir, "a.pkg")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	if !ExistsCached(file) {
		t.Fatalf("ExistsCached(%q) = false, want true", file)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	// TTL 内应沿用上次结论（true），不对已消失的路径重新探测
	if !ExistsCached(file) {
		t.Error("TTL 内应命中缓存返回 true")
	}
	resetCache()
	if ExistsCached(file) {
		t.Error("清掉缓存后应重新探测并返回 false")
	}
}

// 熔断期间的结果不能被缓存，否则挂载恢复后还要再等一个 TTL 才能看到文件。
func TestExistsCachedDoesNotCacheWhileDown(t *testing.T) {
	reset()
	resetCache()
	dir := t.TempDir()
	file := filepath.Join(dir, "a.pkg")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	markDown()
	if ExistsCached(file) {
		t.Error("熔断期间应返回 false")
	}
	reset()
	if !ExistsCached(file) {
		t.Error("熔断恢复后应立即能探测到文件，说明熔断期间的结果没被缓存")
	}
}

// StatCached 在缓存命中「存在」时仍要给出可用的 FileInfo。
func TestStatCachedReturnsInfoOnHit(t *testing.T) {
	reset()
	resetCache()
	dir := t.TempDir()
	file := filepath.Join(dir, "a.pkg")
	if err := os.WriteFile(file, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 3; i++ {
		fi, err := StatCached(file)
		if err != nil {
			t.Fatalf("第 %d 次 StatCached 返回错误: %v", i, err)
		}
		if fi.Size() != 5 {
			t.Fatalf("第 %d 次 Size() = %d, want 5", i, fi.Size())
		}
	}
}
