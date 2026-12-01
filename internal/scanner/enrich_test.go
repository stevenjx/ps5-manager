package scanner

import (
	"testing"

	"ps5-manager/internal/store"
)

func TestLooksLikeTitleID(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		// 真正的平台编号
		{"PPSA26397", true},
		{"CUSA00003", true},
		{"PPSA20397", true},
		{"PCAS00003", true},
		{"ppsa26397", true}, // 大小写不敏感
		{" PPSA26397 ", true},

		// 真实游戏名不能被当成编号（否则名称检索会被清空）
		{"GTA5", false},
		{"WRC9", false},
		{"FIFA 24", false},
		{"Assassin's Creed Shadows", false},
		{"Marvel's Spider-Man 2", false},
		{"P5R", false},
		{"", false},
		// 已不再支持的平台编号不该被识别
		{"BLES00932", false},
		{"01007EF00011E000", false},

		// 前缀对但长度不对
		{"PPSA2639", false},
		{"PPSA263970", false},
		{"XXXX26397", false},
	}
	for _, c := range cases {
		if got := looksLikeTitleID(c.in); got != c.want {
			t.Errorf("looksLikeTitleID(%q) = %v, 期望 %v", c.in, got, c.want)
		}
	}
}

// 真实踩到的三种文件名，解析不出可检索的名字时要退到 PKG 里的标题。
// 这三种情况都会让 RAWG / Bangumi 整条落空，表现为「没有简介、没有截图」。
func TestBuildTargetFallsBackToDisplayName(t *testing.T) {
	roots := []string{"/mnt/nas/PS5GAMES"}
	cases := []struct {
		path string
		want string
	}{
		// 直接放在库根目录：解析结果会是根目录名 PS5GAMES
		{"/mnt/nas/PS5GAMES/PRAGMATA  [v1.200.0].pkg", "PRAGMATA"},
		{"/mnt/nas/PS5GAMES/Gran Turismo® 7 - v1.710.0.pkg", "Gran Turismo® 7"},
		// 展开目录：[名字]-[PPSA11386]01.018.000 去掉方括号只剩编号
		{"/mnt/nas/PS5GAMES/[007 First Light]-[PPSA11386]01.018.000/007 First Light - v1.18.0.pkg", "007 First Light"},
		{"[Beast of Reincarnation]-[PPSA29343]01.000.000/Beast of Reincarnation - v1.0.0.pkg", "Beast of Reincarnation"},
	}
	for _, c := range cases {
		tgt := buildTarget(store.MetaTarget{
			TitleID: "PPSA00000", DisplayName: c.want, Platform: "PS5", FilePath: c.path,
		}, roots)
		if tgt.GameName != c.want {
			t.Errorf("%s\n  GameName = %q，期望 %q", c.path, tgt.GameName, c.want)
		}
	}
}
