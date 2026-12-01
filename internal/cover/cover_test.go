package cover

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveAndFind(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(dir)

	if got := st.Find("PPSA00001", 1); got != "" {
		t.Fatalf("空目录不应找到文件，实际 %s", got)
	}
	if err := st.Save("PPSA00001", 1, jpegHeader(600, 900)); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	p := st.Find("PPSA00001", 1)
	if p == "" {
		t.Fatal("保存后应能找到封面")
	}
	if filepath.Ext(p) != ".jpg" {
		t.Errorf("扩展名 = %s, 期望 .jpg", filepath.Ext(p))
	}
	if _, err := os.Stat(p); err != nil {
		t.Errorf("文件不存在: %v", err)
	}

	// 按数字 ID（TitleID 为空时）也能找到
	st2 := NewStore(t.TempDir())
	if err := st2.Save("", 42, jpegHeader(600, 900)); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	if st2.Find("", 42) == "" {
		t.Error("TitleID 为空时应按 ID 查找")
	}

	// 覆盖保存不产生重复文件
	if err := st.Save("PPSA00001", 1, jpegHeader(600, 900)); err != nil {
		t.Fatalf("覆盖保存失败: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("同名应覆盖，目录里有 %d 个文件", len(entries))
	}
}

// jpegHeader 生成一个带 SOF0 尺寸信息的 JPEG 头，用于扩展名判断。
func jpegHeader(w, h int) []byte {
	return []byte{
		0xFF, 0xD8,
		0xFF, 0xC0, 0x00, 0x11, 0x08,
		byte(h >> 8), byte(h), byte(w >> 8), byte(w),
		0x03, 0x01, 0x22, 0x00, 0x02, 0x11, 0x01, 0x03, 0x11, 0x01,
		0xFF, 0xD9,
	}
}
