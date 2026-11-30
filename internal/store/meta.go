package store

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

// Meta 一条记录的刮削元数据。
// 字段与 meta.Result 对应，来源信息保留在 Sources 里便于界面标注出处。
type Meta struct {
	RAWGID      int64             `json:"rawg_id"`
	NameCN      string            `json:"name_cn"`
	Summary     string            `json:"summary"`
	ReleaseDate string            `json:"release_date"`
	Developer   string            `json:"developer"`
	Publisher   string            `json:"publisher"`
	Genres      []string          `json:"genres"`
	Rating      float64           `json:"rating"`
	Source      string            `json:"source"`
	Sources     map[string]string `json:"sources"`
	Cover       string            `json:"art_cover"`
	Hero        string            `json:"art_hero"`
	Logo        string            `json:"art_logo"`
	Banner      string            `json:"art_banner"`
	Screenshots []string          `json:"art_screenshots"`
	Videos      []string          `json:"art_videos"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

// IsEmpty 是否没有任何有效元数据
func (m *Meta) IsEmpty() bool {
	if m == nil {
		return true
	}
	return m.Summary == "" && m.NameCN == "" && m.RAWGID == 0 &&
		m.Cover == "" && m.ReleaseDate == ""
}

// ReleaseYear 从 release_date（YYYY-MM-DD）提取年份；无则返回 0
func (m *Meta) ReleaseYear() int {
	if m == nil || len(m.ReleaseDate) < 4 {
		return 0
	}
	y := 0
	for i := 0; i < 4; i++ {
		c := m.ReleaseDate[i]
		if c < '0' || c > '9' {
			return 0
		}
		y = y*10 + int(c-'0')
	}
	return y
}

// MetaTarget 刮削流水线需要的记录字段
type MetaTarget struct {
	ID          int64
	TitleID     string
	ContentID   string
	Title       string
	DisplayName string
	Platform    string
	Category    string
	FilePath    string
	FileSize    int64
}

// SetMetaHero 只更新横版背景图字段（供「批量补 Hero 图」使用，
// 不覆盖其他已刮削字段）。
func (s *Store) SetMetaHero(id int64, url string) error {
	_, err := s.db.Exec(
		`UPDATE packages SET art_hero = ?, meta_updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		url, id,
	)
	return err
}

// nonNil 把 nil 切片换成空切片，让 json.Marshal 输出 '[]' 而不是 'null'。
func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// UpdateMetadata 写入刮削结果
func (s *Store) UpdateMetadata(id int64, m *Meta) error {	if m == nil {
		return nil
	}
	genres, _ := json.Marshal(m.Genres)
	sources, _ := json.Marshal(m.Sources)
	// 空数组统一写成 '[]' 而不是 JSON 的 'null'：'null' 与「这列还没写过」分不开，
	// 于是「确实没有截图」的记录会被 ListMetaTargets 一直当成待补，每次启动都白跑一遍。
	shots, _ := json.Marshal(nonNil(m.Screenshots))
	videos, _ := json.Marshal(nonNil(m.Videos))

	_, err := s.db.Exec(`
		UPDATE packages SET
			rawg_id = ?, name_cn = ?, summary = ?, release_date = ?,
			developer = ?, publisher = ?, genres = ?, rating = ?,
			meta_source = ?, meta_sources = ?,
			art_cover = ?, art_hero = ?, art_logo = ?, art_banner = ?, art_screenshots = ?, art_videos = ?,
			meta_updated_at = CURRENT_TIMESTAMP
		WHERE id = ?`,
		m.RAWGID, m.NameCN, m.Summary, m.ReleaseDate,
		m.Developer, m.Publisher, string(genres), m.Rating,
		m.Source, string(sources),
		m.Cover, m.Hero, m.Logo, m.Banner, string(shots), string(videos),
		id,
	)
	return err
}

// ClearMetadata 清空某条记录的元数据（用于重新刮削）
func (s *Store) ClearMetadata(id int64) error {
	_, err := s.db.Exec(`
		UPDATE packages SET
			rawg_id = 0, name_cn = '', summary = '', release_date = '',
			developer = '', publisher = '', genres = '', rating = 0,
			meta_source = '', meta_sources = '',
			art_cover = '', art_hero = '', art_logo = '', art_banner = '', art_screenshots = '', art_videos = '',
			meta_updated_at = NULL
		WHERE id = ?`, id)
	return err
}

const metaSelectColumns = `coalesce(rawg_id,0), coalesce(name_cn,''), coalesce(summary,''),
	coalesce(release_date,''), coalesce(developer,''), coalesce(publisher,''),
	coalesce(genres,''), coalesce(rating,0), coalesce(meta_source,''),
	coalesce(meta_sources,''), coalesce(art_cover,''), coalesce(art_hero,''),
	coalesce(art_logo,''), coalesce(art_banner,''), coalesce(art_screenshots,''),
	coalesce(art_videos,''), meta_updated_at`

func scanMeta(scan func(...any) error) (*Meta, error) {
	var m Meta
	var genres, sources, shots, videos string
	var updated sql.NullTime
	if err := scan(
		&m.RAWGID, &m.NameCN, &m.Summary, &m.ReleaseDate, &m.Developer, &m.Publisher,
		&genres, &m.Rating, &m.Source, &sources,
		&m.Cover, &m.Hero, &m.Logo, &m.Banner, &shots, &videos, &updated,
	); err != nil {
		return nil, err
	}
	m.Genres = decodeStringList(genres)
	m.Screenshots = decodeStringList(shots)
	m.Videos = decodeStringList(videos)
	if sources != "" {
		_ = json.Unmarshal([]byte(sources), &m.Sources)
	}
	if m.Sources == nil {
		m.Sources = map[string]string{}
	}
	if updated.Valid {
		m.UpdatedAt = updated.Time
	}
	return &m, nil
}

func decodeStringList(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

// metaChunk 单次 IN 查询的 ID 数。
//
// SQLite 的变量上限在旧版本里是 999；上千款游戏的清单必须分批，
// 否则整条查询会失败，界面就只剩没有简介的卡片。
const metaChunk = 400

// GetMetaForIDs 批量读取元数据（仅返回存在的记录）
func (s *Store) GetMetaForIDs(ids []int64) (map[int64]*Meta, error) {
	out := map[int64]*Meta{}
	if len(ids) == 0 {
		return out, nil
	}

	for start := 0; start < len(ids); start += metaChunk {
		end := start + metaChunk
		if end > len(ids) {
			end = len(ids)
		}
		if err := s.getMetaChunk(ids[start:end], out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) getMetaChunk(ids []int64, out map[int64]*Meta) error {
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}

	query := `SELECT id, ` + metaSelectColumns + ` FROM packages WHERE id IN (` +
		strings.Join(placeholders, ",") + `)`

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var id int64
		m, err := scanMeta(func(dest ...any) error {
			all := append([]any{&id}, dest...)
			return rows.Scan(all...)
		})
		if err != nil {
			return err
		}
		out[id] = m
	}
	return rows.Err()
}

// GetMeta 读取单条记录的元数据
func (s *Store) GetMeta(id int64) (*Meta, error) {
	query := `SELECT ` + metaSelectColumns + ` FROM packages WHERE id = ?`
	row := s.db.QueryRow(query, id)
	m, err := scanMeta(row.Scan)
	if err != nil {
		return nil, err
	}
	return m, nil
}

// ListMetaTargets 返回可用于刮削的记录（仅本体），供后台任务与手动刮削使用。
//
// platforms 为空表示不限平台。onlyMissing=true 时只返回尚未刮削过的记录。
func (s *Store) ListMetaTargets(platforms []string, onlyMissing bool, limit int) ([]MetaTarget, error) {
	query := `SELECT id, coalesce(title_id,''), coalesce(content_id,''), coalesce(title,''),
	                 coalesce(display_name,''), coalesce(platform,''), coalesce(category,'game'),
	                 file_path, coalesce(file_size,0)
	          FROM packages
	          WHERE coalesce(category,'game') = 'game'`
	var args []any

	if len(platforms) > 0 {
		ph := make([]string, len(platforms))
		for i, p := range platforms {
			ph[i] = "?"
			args = append(args, strings.ToUpper(strings.TrimSpace(p)))
		}
		query += ` AND UPPER(coalesce(platform,'')) IN (` + strings.Join(ph, ",") + `)`
	}
	if onlyMissing {
		// 「缺」不只是「从没刮过」：很多记录只从 Bangumi 拿到了中文简介与封面，
		// 一张截图都没有，却因为 meta_source 有值被当成已完成，从此再也不补图。
		// 所以把「关键字段还空着」也算进来。
		//
		// 空素材写成 '[]'（见 UpdateMetadata），表示「试过了、确实没有」，
		// 因此这里只把 ''（从没写过）和旧数据的 'null' 当作「还没试过」：
		// 补一次就收敛，不会每次启动都重打一遍 API。
		query += ` AND (
			coalesce(meta_source,'') = ''
			OR meta_updated_at IS NULL
			OR length(trim(coalesce(summary,''))) = 0
			OR coalesce(art_cover,'') = ''
			OR coalesce(art_screenshots,'') IN ('','null')
		)`
	}
	query += ` ORDER BY id ASC`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []MetaTarget
	for rows.Next() {
		var t MetaTarget
		if err := rows.Scan(&t.ID, &t.TitleID, &t.ContentID, &t.Title, &t.DisplayName,
			&t.Platform, &t.Category, &t.FilePath, &t.FileSize); err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

// GetMetaTarget 读取单条记录的刮削目标信息；不存在返回 (nil, nil)
func (s *Store) GetMetaTarget(id int64) (*MetaTarget, error) {
	row := s.db.QueryRow(`
		SELECT id, coalesce(title_id,''), coalesce(content_id,''), coalesce(title,''),
		       coalesce(display_name,''), coalesce(platform,''), coalesce(category,'game'),
		       file_path, coalesce(file_size,0)
		FROM packages WHERE id = ?`, id)

	var t MetaTarget
	if err := row.Scan(&t.ID, &t.TitleID, &t.ContentID, &t.Title, &t.DisplayName,
		&t.Platform, &t.Category, &t.FilePath, &t.FileSize); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &t, nil
}

// MetaStats 元数据覆盖率统计
type MetaStats struct {
	Total       int `json:"total"`
	Scraped     int `json:"scraped"`
	WithSummary int `json:"with_summary"`
	WithRAWGID  int `json:"with_rawg_id"`
	WithArtwork int `json:"with_artwork"`
}

// CountMeta 统计刮削进度
func (s *Store) CountMeta() (MetaStats, error) {
	var st MetaStats
	err := s.db.QueryRow(`
		SELECT
			COUNT(1),
			SUM(CASE WHEN coalesce(meta_source,'') <> '' THEN 1 ELSE 0 END),
			SUM(CASE WHEN coalesce(summary,'') <> '' THEN 1 ELSE 0 END),
			SUM(CASE WHEN coalesce(rawg_id,0) > 0 THEN 1 ELSE 0 END),
			SUM(CASE WHEN coalesce(art_cover,'') <> '' OR coalesce(art_hero,'') <> '' THEN 1 ELSE 0 END)
		FROM packages
		WHERE coalesce(category,'game') = 'game'
	`).Scan(&st.Total, &st.Scraped, &st.WithSummary, &st.WithRAWGID, &st.WithArtwork)
	return st, err
}
