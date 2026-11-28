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
