package scanner

import (
	"os"
	"path/filepath"
	"testing"

	"ps5-manager/internal/store"
)

// TestPruneMissingSkipsEmptyRoot 掉线的挂载点会退化成空目录。
// 此时扫描会「成功」但读不到任何文件，不能据此把该目录下的记录全部删掉。
func TestPruneMissingSkipsEmptyRoot(t *testing.T) {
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
	// 只写记录、不落真实文件：模拟 NAS 掉线后文件读不到
	if err := st.SavePackage(&store.Package{
		TitleID:  "PPSA00001",
		Title:    "测试游戏",
		Platform: "PS5",
		Category: "game",
		FilePath: filepath.Join(root, "game.pkg"),
	}, nil); err != nil {
		t.Fatalf("写入记录失败: %v", err)
	}

	sc := NewScanner(st, nil)

	// 根目录为空 → 视为存储不可用，跳过清理
	sc.PruneMissing([]string{root})
	if list, err := st.ListFilePaths(); err != nil {
		t.Fatal(err)
	} else if len(list) != 1 {
		t.Fatalf("空根目录不应清理记录，期望保留 1 条，实际 %d 条", len(list))
	}

	// 根目录里有了文件 → 挂载正常，缺失的记录才应该被清掉
	if err := os.WriteFile(filepath.Join(root, "other.pkg"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	sc.PruneMissing([]string{root})
	if list, err := st.ListFilePaths(); err != nil {
		t.Fatal(err)
	} else if len(list) != 0 {
		t.Fatalf("根目录可用时应清理失效记录，期望 0 条，实际 %d 条", len(list))
	}
}
