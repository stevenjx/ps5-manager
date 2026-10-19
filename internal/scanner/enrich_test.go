package scanner

import "testing"

func TestLooksLikeTitleID(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		// 真正的平台编号
		{"PPSA26397", true},
		{"CUSA00003", true},
		{"BLES00932", true},
		{"PPSA20397", true},
		{"01007EF00011E000", true},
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
