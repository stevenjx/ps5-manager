package naming

import (
	"reflect"
	"testing"
)

// ---------- 文件名标签 ----------

func TestParseFileName_RegionTags(t *testing.T) {
	// 游戏名 + (地区) + (语言列表) + [TitleID]
	// 注意 (En,Fr,De,Es,It) 里 Fr/De/It 同时是语言码与地区码（法国/德国/意大利），
	// 按 RomM parse_tags 的裁定：首字母大写的两字母码走「精确语言码表」→ 判为语言。
	p := ParseFileName("Demon's Souls (Europe) (En,Fr,De,Es,It) [PPSA01234].pkg")

	if p.Name != "Demon's Souls" {
		t.Errorf("Name = %q, 期望 %q", p.Name, "Demon's Souls")
	}
	if !reflect.DeepEqual(p.Regions, []string{"eu"}) {
		t.Errorf("Regions = %v, 期望 [eu]", p.Regions)
	}
	if !reflect.DeepEqual(p.Languages, []string{"en", "fr", "de", "es", "it"}) {
		t.Errorf("Languages = %v, 期望 [en fr de es it]", p.Languages)
	}
}

func TestParseFileName_RegionVsLanguageCase(t *testing.T) {
	// RomM 用「大小写」区分同形码：全大写走地区码表，首字母大写走语言码表。
	// 参考 roms_handler.parse_tags 注释："some language shortcodes differ
	// from a region code only by case (Nl/NL, No/NO)"。
	cases := []struct {
		in      string
		wantReg string
		wantLan string
	}{
		{"Game (U).pkg", "us", ""},  // 全大写 U = USA（地区）
		{"Game (J).pkg", "jp", ""},  // 全大写 J = Japan（地区）
		{"Game (E).pkg", "eu", ""},  // 全大写 E = Europe（地区）
		{"Game (NL).pkg", "nl", ""}, // 全大写 NL = Netherlands（地区）
		{"Game (Nl).pkg", "", "nl"}, // 首字母大写 Nl = Dutch（语言）
		{"Game (De).pkg", "", "de"}, // De = German（语言，不是德国）
		{"Game (Fr).pkg", "", "fr"}, // Fr = French
		{"Game (It).pkg", "", "it"}, // It = Italian
		{"Game (En).pkg", "", "en"}, // En = English
		{"Game (Ja).pkg", "", "ja"}, // Ja = Japanese
		{"Game (Zh).pkg", "", "zh"}, // Zh = Chinese
	}
	for _, c := range cases {
		p := ParseFileName(c.in)
		gotReg, gotLan := "", ""
		if len(p.Regions) > 0 {
			gotReg = p.Regions[0]
		}
		if len(p.Languages) > 0 {
			gotLan = p.Languages[0]
		}
		if gotReg != c.wantReg || gotLan != c.wantLan {
			t.Errorf("%q -> region=%q language=%q, 期望 region=%q language=%q",
				c.in, gotReg, gotLan, c.wantReg, c.wantLan)
		}
	}
}

func TestParseFileName_LowercaseNlNoStayRegion(t *testing.T) {
	// RomM 特例：nl / no 在 GoodTools 地区码表中本就存在，
	// 因此小写写法仍按地区处理（与 de/fr/it 不同）。
	p := ParseFileName("Game (nl).pkg")
	if !reflect.DeepEqual(p.Regions, []string{"nl"}) {
		t.Errorf("(nl) 应为地区 Netherlands，得到 Regions=%v Languages=%v", p.Regions, p.Languages)
	}
	p = ParseFileName("Game (no).pkg")
	if !reflect.DeepEqual(p.Regions, []string{"no"}) {
		t.Errorf("(no) 应为地区 Norway，得到 Regions=%v Languages=%v", p.Regions, p.Languages)
	}
}

func TestParseFileName_RegionFullNames(t *testing.T) {
	cases := map[string]string{
		"Game (USA).pkg":           "us",
		"Game (Japan).pkg":         "jp",
		"Game (World).pkg":         "wor",
		"Game (Hong Kong).pkg":     "hk",
		"Game (China).pkg":         "cn",
		"Game (Korea).pkg":         "kr",
		"Game (Taiwan).pkg":        "tw",
		"Game (Europe).pkg":        "eu",
		"Game (Germany).pkg":       "de",
		"Game (United States).pkg": "", // 非 RomM 枚举值，不应被识别为地区
	}
	for in, want := range cases {
		p := ParseFileName(in)
		got := ""
		if len(p.Regions) > 0 {
			got = p.Regions[0]
		}
		if got != want {
			t.Errorf("ParseFileName(%q).Regions[0] = %q, 期望 %q", in, got, want)
		}
	}
}

func TestParseFileName_LanguageFullNames(t *testing.T) {
	p := ParseFileName("Game (Japanese).pkg")
	if !reflect.DeepEqual(p.Languages, []string{"ja"}) {
		t.Errorf("(Japanese) 应为语言 ja，得到 %v", p.Languages)
	}
}

func TestParseFileName_InlineProviderTag(t *testing.T) {
	p := ParseFileName("Metal Gear Solid 4 (USA) (rawg-1064).pkg")
	if p.ProviderTag != "rawg" || p.ProviderID != "1064" {
		t.Errorf("ProviderTag/ID = %q/%q, 期望 rawg/1064", p.ProviderTag, p.ProviderID)
	}
	if p.ProviderRef() != "rawg:1064" {
		t.Errorf("ProviderRef = %q", p.ProviderRef())
	}
	if p.Name != "Metal Gear Solid 4" {
		t.Errorf("Name = %q", p.Name)
	}
	if !reflect.DeepEqual(p.Regions, []string{"us"}) {
		t.Errorf("Regions = %v, 期望 [us]", p.Regions)
	}
}

func TestParseFileName_RevisionAndVersion(t *testing.T) {
	p := ParseFileName("Game (USA) (rev v1).pkg")
	if p.Revision != "v1" {
		t.Errorf("Revision = %q, 期望 v1", p.Revision)
	}
	p = ParseFileName("Game (USA) (v1.2).pkg")
	if p.Version != "1.2" {
		t.Errorf("Version = %q, 期望 1.2", p.Version)
	}
}

func TestParseFileName_TranslationTag(t *testing.T) {
	// GoodTools 汉化标签：[T+Chi]
	p := ParseFileName("Game (Japan) [T+Chi].pkg")
	if !reflect.DeepEqual(p.Languages, []string{"zh"}) {
		t.Errorf("[T+Chi] 应识别出语言 zh，得到 %v", p.Languages)
	}
	// TOSEC 风格：[tr fr]
	p = ParseFileName("Game (Europe) [tr fr].pkg")
	if !reflect.DeepEqual(p.Languages, []string{"fr"}) {
		t.Errorf("[tr fr] 应识别出语言 fr，得到 %v", p.Languages)
	}
}

func TestParseFileName_NonProviderTagIgnored(t *testing.T) {
	// launchbox 是合法 provider 标签；mobygames 不是（RomM 用 moby）
	p := ParseFileName("Game (mobygames-42).pkg")
	if p.ProviderRef() != "" {
		t.Errorf("非枚举 provider 标签不应被识别，得到 %q", p.ProviderRef())
	}
	p = ParseFileName("Game (launchbox-42).pkg")
	if p.ProviderRef() != "launchbox:42" {
		t.Errorf("launchbox 标签应被识别，得到 %q", p.ProviderRef())
	}
}

func TestParseFileName_CustomRegion(t *testing.T) {
	p := ParseFileName("Game (reg MyOwnLang).pkg")
	if !reflect.DeepEqual(p.Regions, []string{"myownlang"}) {
		t.Errorf("(reg X) 应保留为地区，得到 %v", p.Regions)
	}
}

// ---------- 路径解析 ----------

func TestParsePath_UpdateFileUsesGameFolderName(t *testing.T) {
	// 更新补丁文件的游戏名应取自游戏文件夹，而不是 "patch"
	p := ParsePath("/library/ps5/God of War (2018) (USA) [CUSA07408]/update/patch.pkg")
	if p.Name != "God of War" {
		t.Errorf("Name = %q, 期望 %q（应取游戏文件夹名）", p.Name, "God of War")
	}
	if !reflect.DeepEqual(p.Regions, []string{"us"}) {
		t.Errorf("Regions = %v, 期望 [us]", p.Regions)
	}
}

// ---------- 平台 / 分类 ----------

func TestDetectPlatform(t *testing.T) {
	cases := map[string]string{
		"ps4": "ps4", "PS4": "ps4", "PlayStation 4": "ps4",
		"ps5": "ps5", "PS5": "ps5", "PlayStation 5": "ps5",
		"xbox": "", "unknown": "", "switch": "", "ps3": "",
	}
	for in, want := range cases {
		if got := DetectPlatform(in); got != want {
			t.Errorf("DetectPlatform(%q) = %q, 期望 %q", in, got, want)
		}
	}
}

func TestCategoryFromDir(t *testing.T) {
	cases := map[string]string{
		"update": CategoryUpdate, "Updates": CategoryUpdate,
		"dlc": CategoryDLC, "DLCs": CategoryDLC,
		"patch": CategoryPatch, "hack": CategoryHack, "mod": CategoryMod,
		"translation": CategoryTranslation, "manual": CategoryManual,
		"Game Name": "", "roms": "",
	}
	for in, want := range cases {
		if got := CategoryFromDir(in); got != want {
			t.Errorf("CategoryFromDir(%q) = %q, 期望 %q", in, got, want)
		}
	}
}

func TestCleanName(t *testing.T) {
	cases := map[string]string{
		"Game Name (USA) (En)": "Game Name",
		"Game  [v1.0]  Name":   "Game Name",
		"  spaced   out  ":     "spaced out",
	}
	for in, want := range cases {
		if got := CleanName(in); got != want {
			t.Errorf("CleanName(%q) = %q, 期望 %q", in, got, want)
		}
	}
}

func TestParseFileName_PSSerial(t *testing.T) {
	p := ParseFileName("Demon's Souls (Europe) (En,Fr,De) [PPSA01234].pkg")
	if p.PSSerial != "PPSA01234" {
		t.Errorf("PSSerial = %q, 期望 PPSA01234", p.PSSerial)
	}
	if p.Name != "Demon's Souls" {
		t.Errorf("Name = %q", p.Name)
	}
	// PS4 的 CUSA 前缀
	p = ParseFileName("The Last of Us Part II (USA) [CUSA10249].pkg")
	if p.PSSerial != "CUSA10249" {
		t.Errorf("PSSerial = %q", p.PSSerial)
	}
	// 目录名里的序列号也应被继承
	p = ParsePath("/library/ps5/Game (Japan) [PPSA01234]/disc1.pkg")
	if p.PSSerial != "PPSA01234" {
		t.Errorf("ParsePath PSSerial = %q", p.PSSerial)
	}
}

func TestParsePath_SingleFileDirectlyInPlatformDir(t *testing.T) {
	// 单文件游戏直接放在平台目录：游戏名必须来自文件名，
	// 不能被库根目录名（如 "gmtest"）污染。
	p := ParsePath("/tmp/gmtest/games/ps5/Demon's Souls (Europe) (En,Fr,De,Es,It) [PPSA01234].pkg")
	if p.Name != "Demon's Souls" {
		t.Errorf("Name = %q, 期望 Demon's Souls", p.Name)
	}
	if p.PSSerial != "PPSA01234" {
		t.Errorf("PSSerial = %q", p.PSSerial)
	}
	if !reflect.DeepEqual(p.Regions, []string{"eu"}) {
		t.Errorf("Regions = %v, 期望 [eu]", p.Regions)
	}
	if len(p.Languages) != 5 {
		t.Errorf("Languages = %v, 期望 5 项", p.Languages)
	}
}

func TestParsePath_LibraryRootNamesNotTreatedAsGame(t *testing.T) {
	// roms/{platform}/{game} 结构：平台目录之上的一切都不应成为游戏名
	for _, in := range []string{
		"/library/roms/ps5/Game (USA).pkg",
		"/volume1/roms/ps4/Game (USA).pkg",
		"/data/games/ps5/Game (USA).pkg",
	} {
		if got := ParsePath(in).Name; got != "Game" {
			t.Errorf("ParsePath(%q).Name = %q, 期望 Game", in, got)
		}
	}
}

// 版本号写在名字末尾（不带括号）时要清掉，否则在线检索会整条落空。
func TestCleanName_StripsTrailingVersion(t *testing.T) {
	cases := map[string]string{
		"007 First Light - v1.18.0":       "007 First Light",
		"Gran Turismo® 7 - v1.710.0":      "Gran Turismo® 7",
		"Beast of Reincarnation - v1.0.0": "Beast of Reincarnation",
		"PRAGMATA  [v1.200.0]":            "PRAGMATA",
		// 不带 v 的副标题不该被当成版本号
		"WipEout - 2048": "WipEout - 2048",
	}
	for in, want := range cases {
		if got := CleanName(in); got != want {
			t.Errorf("CleanName(%q) = %q，期望 %q", in, got, want)
		}
	}
}

// 文件名里带 PS 编号时要清掉，否则会被当成游戏名送去检索。
func TestCleanName_StripsTrailingSerial(t *testing.T) {
	cases := map[string]string{
		"碧蓝幻想 - PPSA08680":           "碧蓝幻想",
		"Tales of Arise - PPSA02794": "Tales of Arise",
		"鬼武者：劍之道 - CUSA12345":        "鬼武者：劍之道",
		"WRC9":                       "WRC9",
	}
	for in, want := range cases {
		if got := CleanName(in); got != want {
			t.Errorf("CleanName(%q) = %q，期望 %q", in, got, want)
		}
	}
}
