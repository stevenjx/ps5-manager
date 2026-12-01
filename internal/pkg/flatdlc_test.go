package pkg

import (
	"os"
	"path/filepath"
	"testing"
)

// flatFixture 建一个不含 "dlc" 字样的临时目录，并写入「本体 + 平铺追加内容」两个文件。
//
// 注意：目录名里不能出现 dlc——测试框架的临时目录名会带上测试函数名，
// 而 DetectCategory 会把路径段里的 "dlc" 当作追加内容标记，导致假阳性。
func flatFixture(t *testing.T) (basePath, addonPath string, peers map[string]int64) {
	t.Helper()
	// 用 os.MkdirTemp 显式指定不含 "dlc" 的父目录名：t.TempDir() 的路径里
	// 会带上测试函数名（含 "DLC"），而路径段中的 dlc 会被 DetectCategory 当成标记。
	dir, err := os.MkdirTemp("", "gt-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })

	baseName := "Granblue Fantasy Relink - PPSA08680 - v2.0.6.pkg"
	addonName := "HP0177-PPSA08680_00-GBRELINKCHARA001-A0100-V0100.pkg"

	// 本体 200KB、追加内容 1KB，模拟线上 82GB vs 700KB 的量级关系
	if err := os.WriteFile(filepath.Join(dir, baseName), make([]byte, 200*1024), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, addonName), make([]byte, 1024), 0o644); err != nil {
		t.Fatal(err)
	}

	peers = map[string]int64{baseName: 200 * 1024, addonName: 1024}
	return filepath.Join(dir, baseName), filepath.Join(dir, addonName), peers
}

// TestFlatAddonEndToEnd 用真实文件名跑一遍「追加内容与本体平铺」的判定链路，
// 确保 ParseFilenameOnlyInDir → DetectCategoryInDir 的结论正确。
func TestFlatAddonEndToEnd(t *testing.T) {
	basePath, addonPath, peers := flatFixture(t)

	got, err := ParseFilenameOnlyInDir(basePath, peers)
	if err != nil {
		t.Fatal(err)
	}
	if got.Category != "game" {
		t.Errorf("本体被判成 %q，期望 game", got.Category)
	}
	if got.TitleID != "PPSA08680" {
		t.Errorf("本体 TitleID = %q，期望 PPSA08680", got.TitleID)
	}

	gotAddon, err := ParseFilenameOnlyInDir(addonPath, peers)
	if err != nil {
		t.Fatal(err)
	}
	if gotAddon.Category != "dlc" {
		t.Errorf("平铺的追加内容被判成 %q，期望 dlc", gotAddon.Category)
	}
	if gotAddon.TitleID != "PPSA08680" {
		t.Errorf("追加内容 TitleID = %q，期望 PPSA08680（用于挂到本体下）", gotAddon.TitleID)
	}
}
