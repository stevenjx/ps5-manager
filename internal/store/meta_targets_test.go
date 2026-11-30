package store

import (
	"testing"
)

// 插入一条记录，用于验证 ListMetaTargets 的「缺什么」判定。
func insertPkg(t *testing.T, st *Store, titleID, metaSource, summary, screenshots, updatedAt string) {
	t.Helper()
	var updated any
	if updatedAt != "" {
		updated = updatedAt
	}
	_, err := st.db.Exec(
		`INSERT INTO packages (title_id, content_id, title, display_name, platform, category,
		                       file_path, file_size, meta_source, summary, art_screenshots, meta_updated_at)
		 VALUES (?, ?, ?, ?, 'PS5', 'game', ?, 1024, ?, ?, ?, ?)`,
		titleID, titleID, titleID, titleID, "/tmp/"+titleID+".pkg",
		metaSource, summary, screenshots, updated,
	)
	if err != nil {
		t.Fatalf("插入 %s 失败: %v", titleID, err)
	}
}

func selectTitles(t *testing.T, st *Store, onlyMissing bool) map[string]bool {
	t.Helper()
	targets, err := st.ListMetaTargets(nil, onlyMissing, 0)
	if err != nil {
		t.Fatalf("ListMetaTargets 失败: %v", err)
	}
	got := map[string]bool{}
	for _, x := range targets {
		got[x.TitleID] = true
	}
	return got
}

// 只要还有关键字段是空的，就该被选中——哪怕 meta_source 已经有值。
//
// 真实场景：Bangumi 给了中文简介与封面，但没有截图，于是记录被当成「已完成」，
// 上线时 40 款里有 24 款一直没有游戏内截图。
func TestListMetaTargetsIncludesIncompleteRecords(t *testing.T) {
	st, _ := newTestStore(t)

	insertPkg(t, st, "PPSA00001", "bangumi", "已有中文简介", "null", "2020-01-01 00:00:00") // 缺截图（旧记录）
	insertPkg(t, st, "PPSA00002", "rawg", "简介", `["u1","u2"]`, "2020-01-01 00:00:00")    // 完整
	insertPkg(t, st, "PPSA00003", "", "", "", "")                                         // 从没刮过
	// 补过一次但确实没有截图：写成 '[]' 表示「试过了」，不该再被反复重试
	insertPkg(t, st, "PPSA00004", "rawg", "简介", `[]`, "2020-01-01 00:00:00")
	for _, tid := range []string{"PPSA00002", "PPSA00004"} {
		if _, err := st.db.Exec(`UPDATE packages SET art_cover = 'https://x/c.jpg' WHERE title_id = ?`, tid); err != nil {
			t.Fatalf("设置封面失败: %v", err)
		}
	}

	got := selectTitles(t, st, true)
	if !got["PPSA00001"] {
		t.Errorf("缺截图的记录应被选中")
	}
	if got["PPSA00002"] {
		t.Errorf("字段齐全的记录不该被选中")
	}
	if !got["PPSA00003"] {
		t.Errorf("从没刮过的记录应被选中")
	}
	if got["PPSA00004"] {
		t.Errorf("已确认没有截图的记录不该反复重试")
	}

	// force=true（全部重新刮削）时不受任何条件限制
	if all := selectTitles(t, st, false); len(all) != 4 {
		t.Errorf("全量应返回 4 条，得到 %d", len(all))
	}
}

// UpdateMetadata 必须把空素材写成 '[]'，否则「确实没有」与「还没刮过」分不开，
// ListMetaTargets 会把它们永远当待补。
func TestUpdateMetadataWritesEmptyArrays(t *testing.T) {
	st, _ := newTestStore(t)
	insertPkg(t, st, "PPSA00010", "", "", "", "")
	got := selectTitles(t, st, true)
	if !got["PPSA00010"] {
		t.Fatalf("新记录应被选中")
	}

	id := int64(1)
	if err := st.UpdateMetadata(id, &Meta{Source: "rawg", Summary: "x", Cover: "https://x/c.jpg"}); err != nil {
		t.Fatalf("UpdateMetadata 失败: %v", err)
	}

	var shots, videos string
	if err := st.db.QueryRow(`SELECT art_screenshots, art_videos FROM packages WHERE id = ?`, id).Scan(&shots, &videos); err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if shots != "[]" || videos != "[]" {
		t.Errorf("空素材应写成 '[]'，得到 shots=%q videos=%q", shots, videos)
	}
	if got := selectTitles(t, st, true); got["PPSA00010"] {
		t.Errorf("写过之后不该再被当成待补")
	}
}
