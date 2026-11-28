package scanner

import (
	"os"
	"path/filepath"
	"testing"

	"ps5-manager/internal/store"
)

// TestIgnoredFile macOS 的 AppleDouble 伴随文件与原文件扩展名相同，
// 不跳过就会把同一个 PKG 扫成两条记录。
func TestIgnoredFile(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"/mnt/nas/PS5GAMES/Game [v01.000]/._[Game]-[PPSA01474]01.003.001.pkg", true},
		{"/mnt/nas/PS5GAMES/.DS_Store", true},
		{"/mnt/nas/PS5GAMES/Thumbs.db", true},
		{"/mnt/nas/PS5GAMES/Game [v01.000]/[Game]-[PPSA01474]01.003.001.pkg", false},
		{"/mnt/nas/PS5GAMES/Game.iso", false},
	}
	for _, c := range cases {
		if got := ignoredFile(c.path); got != c.want {
			t.Errorf("ignoredFile(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

// TestPruneMissingDropsIgnoredFile 已经入库的伴随文件记录要能被清理掉：
// 文件本身还在（所以不是「已删除」），但它不该占一条记录。
func TestPruneMissingDropsIgnoredFile(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewStore(filepath.Join(dir, "data.db"), filepath.Join(dir, "covers"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	root := filepath.Join(dir, "PS5GAMES")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}

	real := filepath.Join(root, "[Game]-[PPSA01474]01.003.001.pkg")
	companion := filepath.Join(root, "._[Game]-[PPSA01474]01.003.001.pkg")
	for _, p := range []string{real, companion} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i, p := range []string{real, companion} {
		if err := st.SavePackage(&store.Package{
			TitleID:  "PPSA01474",
			Title:    "Ratchet & Clank Rift Apart",
			Platform: "PS5",
			Category: "game",
			FilePath: p,
			Version:  "v01.003",
			Region:   []string{"欧版", "全球"}[i],
		}, nil); err != nil {
			t.Fatalf("写入记录失败: %v", err)
		}
	}

	NewScanner(st, nil).PruneMissing([]string{root})

	list, err := st.ListFilePaths()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("清理后应只剩 1 条记录，实际 %d 条", len(list))
	}
	if list[0].FilePath != real {
		t.Errorf("留下的是 %q，应保留真实 PKG", list[0].FilePath)
	}
}
