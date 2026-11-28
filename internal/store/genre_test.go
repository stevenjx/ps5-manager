package store

import (
	"encoding/json"
	"testing"
)

func TestNormalizeGenre(t *testing.T) {
	cases := map[string]string{
		"AAVG":         "Action Adventure",
		"ARPG":         "Action RPG",
		"act":          "Action",
		"RPG":          "Role-Playing Game",
		"ADV":          "Adventure",
		"TPS":          "Third-Person Shooter",
		"ACT (狩猎动作游戏)": "Action",
		"ACT 3D动作平台":   "Action",
		"Platformer":   "Platformer",
		"Action":       "Action",
		"オンラインカーライフシミュレーター": "オンラインカーライフシミュレーター",
		"   ": "",
		"":    "",
	}
	for in, want := range cases {
		if got := NormalizeGenre(in); got != want {
			t.Errorf("NormalizeGenre(%q) = %q，期望 %q", in, got, want)
		}
	}
}

func TestNormalizeGenres_DedupesAndKeepsOrder(t *testing.T) {
	got := NormalizeGenres([]string{"ACT", "Action", "ARPG", "", "RPG"})
	want := []string{"Action", "Action RPG", "Role-Playing Game"}
	if !SameGenres(got, want) {
		t.Errorf("NormalizeGenres = %v，期望 %v", got, want)
	}
}

// 历史库里的类型是缩写，启动迁移后应变成完整名称；再跑一次不应有变化。
func TestMigrateGenreNames(t *testing.T) {
	st, _ := newTestStore(t)

	seed := []struct {
		path   string
		genres string
	}{
		{"/games/a.pkg", `["AAVG"]`},
		{"/games/b.pkg", `["ACT (狩猎动作游戏)","TPS"]`},
		{"/games/c.pkg", `["Platformer"]`}, // 已经是完整名称，不该被改写
		{"/games/d.pkg", ``},               // 空值跳过
	}
	for _, s := range seed {
		if _, err := st.db.Exec(
			`INSERT INTO packages (title_id, content_id, title, file_path, file_size, genres)
			 VALUES ('PPSA00001', 'CID', 'T', ?, 1, ?)`, s.path, s.genres,
		); err != nil {
			t.Fatalf("插入种子数据失败: %v", err)
		}
	}

	if err := st.migrateGenreNames(); err != nil {
		t.Fatalf("迁移失败: %v", err)
	}

	read := func(path string) []string {
		t.Helper()
		var raw string
		if err := st.db.QueryRow(`SELECT coalesce(genres,'') FROM packages WHERE file_path = ?`, path).Scan(&raw); err != nil {
			t.Fatalf("读取 %s 失败: %v", path, err)
		}
		var list []string
		if raw != "" {
			if err := json.Unmarshal([]byte(raw), &list); err != nil {
				t.Fatalf("%s 的 genres 不是合法 JSON: %q", path, raw)
			}
		}
		return list
	}

	if got, want := read("/games/a.pkg"), []string{"Action Adventure"}; !SameGenres(got, want) {
		t.Errorf("a.pkg = %v，期望 %v", got, want)
	}
	if got, want := read("/games/b.pkg"), []string{"Action", "Third-Person Shooter"}; !SameGenres(got, want) {
		t.Errorf("b.pkg = %v，期望 %v", got, want)
	}
	if got, want := read("/games/c.pkg"), []string{"Platformer"}; !SameGenres(got, want) {
		t.Errorf("c.pkg = %v，期望 %v（不该被改写）", got, want)
	}
	if got := read("/games/d.pkg"); len(got) != 0 {
		t.Errorf("d.pkg = %v，期望空", got)
	}

	// 幂等：第二次不应再产生改动
	if err := st.migrateGenreNames(); err != nil {
		t.Fatalf("重复迁移失败: %v", err)
	}
	if got, want := read("/games/b.pkg"), []string{"Action", "Third-Person Shooter"}; !SameGenres(got, want) {
		t.Errorf("重复迁移后 b.pkg = %v，期望 %v", got, want)
	}
}
