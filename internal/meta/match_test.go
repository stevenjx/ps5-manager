package meta

import "testing"

// 名称对不上时必须放弃匹配：宁可没有元数据，也不能把别的游戏贴上来。
func TestNameMatches(t *testing.T) {
	cases := []struct {
		want, got string
		ok        bool
		why       string
	}{
		{"Hades", "Hades", true, "完全相同"},
		{"Hades", "Hades II", true, "前缀包含"},
		{"The Last of Us Part II", "The Last of Us Part II Remastered", true, "前缀包含"},
		{"Control", "Control Ultimate Edition", true, "前缀包含"},
		{"007 First Light", "007 First Light", true, "含数字"},
		{"Beast of Reincarnation", "DARKBASE 01", false, "完全无关"},
		{"Beast of Reincarnation", "Reincarnation", false, "短名只是长名里的一个词"},
		{"Spider-Man Remastered", "Marvel's Spider-Man Remastered", true, "词元重叠"},
		{"剑星", "Stellar Blade", false, "中文名无法比对，必须放弃"},
		{"剑星", "", false, "候选名为空"},
		{"", "Hades", false, "目标名为空"},
	}
	for _, c := range cases {
		if got := nameMatches(c.want, c.got); got != c.ok {
			t.Errorf("nameMatches(%q, %q) = %v，期望 %v（%s）", c.want, c.got, got, c.ok, c.why)
		}
	}
}

// 旧实现会取「分最高的候选」，即使所有候选都无关也会命中第一条。
func TestPickBestRAWGRejectsUnrelated(t *testing.T) {
	list := []rawgGame{
		{ID: 1, Name: "DARKBASE 01", BackgroundImage: "https://x/bg.jpg", DescriptionRaw: "x",
			Platforms: []rawgPlatform{{ID: 187, Name: "PlayStation 5"}}},
		{ID: 2, Name: "Reincarnation", Platforms: []rawgPlatform{{ID: 187}}},
	}
	if got := pickBestRAWG(list, "Beast of Reincarnation", "ps5"); got != nil {
		t.Fatalf("不该匹配到无关条目，得到 %q", got.Name)
	}

	// 真正对得上的候选仍要能选中
	list = append(list, rawgGame{ID: 3, Name: "Beast of Reincarnation"})
	if got := pickBestRAWG(list, "Beast of Reincarnation", "ps5"); got == nil || got.ID != 3 {
		t.Fatalf("应选中 ID=3 的条目，得到 %+v", got)
	}
}

func TestPickBestSGDBRejectsUnrelated(t *testing.T) {
	games := []sgdbGame{
		{ID: 10, Name: "DARKBASE 01", Verified: true},
		{ID: 11, Name: "Ninja Gaiden 4"},
	}
	if got := pickBestSGDB(games, "Beast of Reincarnation"); got != nil {
		t.Fatalf("不该匹配到无关条目，得到 %q", got.Name)
	}
	if got := pickBestSGDB(games, "Ninja Gaiden 4"); got == nil || got.ID != 11 {
		t.Fatalf("应选中 ID=11 的条目，得到 %+v", got)
	}
}

// 中文标题拿去做英文源检索只会得到无关结果，必须回退到文件名里的原名。
func TestSearchNamePrefersLatinTitle(t *testing.T) {
	out := newResult()
	out.Title = "剑星"
	target := Target{GameName: "Stellar Blade"}
	if got := searchName(out, target); got != "Stellar Blade" {
		t.Fatalf("应回退到文件名里的原名，得到 %q", got)
	}

	out.Title = "Stellar Blade"
	if got := searchName(out, target); got != "Stellar Blade" {
		t.Fatalf("应优先使用刮削到的官方名，得到 %q", got)
	}

	if got := searchName(newResult(), Target{GameName: "剑星"}); got != "" {
		t.Fatalf("全是中文名时应返回空串，得到 %q", got)
	}
}
