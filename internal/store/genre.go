package store

import "strings"

// genreAbbreviations 把 Bangumi 的类型缩写换成完整名称。
//
// Bangumi 的「游戏类型」infobox 是自由文本，主流写法就是缩写（AAVG / ACT / ARPG），
// 桌面端的类型标签、TV 端的分类、NASdrive 的卡片都会直接显示它。
// 表里只收 Bangumi 上真实出现过的写法；没有条目的自由描述（如「3D动作平台」
// 「オンラインカーライフシミュレーター」）原样保留，不丢信息。
var genreAbbreviations = map[string]string{
	"AAVG": "Action Adventure",
	"ACT":  "Action",
	"ARPG": "Action RPG",
	"RPG":  "Role-Playing Game",
	"ADV":  "Adventure",
	"TPS":  "Third-Person Shooter",
	"FPS":  "First-Person Shooter",
	"STG":  "Shooter",
	"SLG":  "Strategy",
	"SIM":  "Simulation",
	"RAC":  "Racing",
	"SPG":  "Sports",
	"FTG":  "Fighting",
	"PUZ":  "Puzzle",
	"MUG":  "Music/Rhythm",
	"TAB":  "Board Game",
}

// NormalizeGenre 把单个类型名换成完整名称。
//
// 只取开头的那个词再查表，所以「ACT (狩猎动作游戏)」与「ACT 3D动作平台」
// 都会变成 Action；查不到就原样返回。
func NormalizeGenre(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	head := text
	if i := strings.IndexAny(head, " \t\n\r(（"); i >= 0 {
		head = head[:i]
	}
	if name, ok := genreAbbreviations[strings.ToUpper(head)]; ok {
		return name
	}
	return text
}

// NormalizeGenres 逐个归一化，去掉空项与重复项，保留原始顺序。
func NormalizeGenres(list []string) []string {
	if len(list) == 0 {
		return list
	}
	out := make([]string, 0, len(list))
	for _, raw := range list {
		name := NormalizeGenre(raw)
		if name == "" || containsString(out, name) {
			continue
		}
		out = append(out, name)
	}
	return out
}

// SameGenres 判断两个类型列表是否完全一致（迁移时用来跳过无需改写的行）。
func SameGenres(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}
