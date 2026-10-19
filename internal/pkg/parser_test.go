package pkg

import "testing"

func TestDetectCategoryPatch(t *testing.T) {
	cases := []struct {
		name      string
		filePath  string
		title     string
		contentID string
		want      string
	}{
		{
			name:     "文件名 -patch 后缀",
			filePath: "/games/UP0001-CUSA00001_00-ABC-patch.pkg",
			title:    "Some Game",
			want:     "patch",
		},
		{
			name:     "文件名带 update",
			filePath: "/games/CUSA00001_update.pkg",
			title:    "Some Game",
			want:     "patch",
		},
		{
			name:     "中文补丁标记",
			filePath: "/games/游戏名 补丁.pkg",
			title:    "游戏名",
			want:     "patch",
		},
		{
			name:      "ContentID 标签含 PATCH",
			filePath:  "/games/whatever.pkg",
			title:     "Some Game",
			contentID: "UP0001-CUSA00001_00-PATCH0000000001",
			want:      "patch",
		},
		{
			// 关键回归用例：游戏名里带 Patch 不应被误判
			name:     "游戏名含 Patch 但不是补丁",
			filePath: "/games/Patch Quest.pkg",
			title:    "Patch Quest",
			want:     "game",
		},
		{
			name:     "本体普通文件",
			filePath: "/games/UP0001-CUSA00001_00-ABCDEFGHIJKLMNOP.pkg",
			title:    "Some Game",
			want:     "game",
		},
		{
			// DLC 判定优先于补丁
			name:     "DLC 优先",
			filePath: "/games/Some Game DLC1-patch.pkg",
			title:    "Some Game DLC1",
			want:     "dlc",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := DetectCategory(c.filePath, c.title, c.contentID); got != c.want {
				t.Errorf("DetectCategory(%q, %q, %q) = %q, 期望 %q",
					c.filePath, c.title, c.contentID, got, c.want)
			}
		})
	}
}
