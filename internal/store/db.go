package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

type Package struct {
	ID          int64     `json:"id"`
	TitleID     string    `json:"title_id"`
	ContentID   string    `json:"content_id"`
	Title       string    `json:"title"`
	DisplayName string    `json:"display_name"` // 友好展示名（param.json 真实名 / 美化名）
	IsPS5       bool      `json:"is_ps5"`
	Platform    string    `json:"platform"`
	Version     string    `json:"version"`
	Region      string    `json:"region"`
	FilePath    string    `json:"file_path"`
	FileSize    int64     `json:"file_size"`
	HasCover    bool      `json:"has_cover"`
	Category    string    `json:"category"` // "game", "dlc", "patch"
	DLCCount    int       `json:"dlc_count"`
	UpdatedAt   time.Time `json:"updated_at"`

	// CategoryAuthoritative 表示 category 来自 PKG 内 param.json 的权威字段，
	// 不允许被启发式重分类覆盖（防止外接盘离线时被错误改回）。
	CategoryAuthoritative bool `json:"-"`

	// VersionFromParam 表示 version 已从 PKG 内 param.json 的 contentVersion 读到，
	// 无需重复读取大包。
	VersionFromParam bool `json:"-"`

	// ParamEpoch 表示这条记录是被哪一版解析逻辑读出来的（scanner.parserEpoch）。
	// 解析逻辑升级后会比当前值小，扫描器据此重读一次包内 param.json。
	ParamEpoch int `json:"-"`

	// Meta 刮削到的元数据（仅列表/详情接口按需填充，见 store.Meta）
	Meta *Meta `json:"meta,omitempty"`
}

type Store struct {
	db       *sql.DB
	coverDir string
}

func NewStore(dbPath, coverDir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(coverDir, 0755); err != nil {
		return nil, err
	}

	// _synchronous=NORMAL：WAL 下的推荐值。FULL 会在每次提交时 fsync，
	// 而本库的写入只是「扫描到的游戏记录」，掉电最多丢最后一次扫描结果，
	// 不值得为它把每条 UPDATE 都变成一次磁盘同步（NAS 上尤其明显）。
	db, err := sql.Open("sqlite3", dbPath+"?_journal_mode=WAL&_busy_timeout=5000&_synchronous=NORMAL")
	if err != nil {
		return nil, err
	}

	// 限制连接数。WAL 允许多读单写，连接放开不管会带来两个问题：
	//   1. 扫描器批量写入时，一堆连接争同一把写锁，busy_timeout 到了就报 database is locked；
	//   2. 每个连接都有自己的页缓存，几十个连接能把内存吃光（iStoreOS 那点内存很紧）。
	// 4 个连接足够跑满「列表查询 + 元数据查询 + 扫描写入」的并发。
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	// 连接复用超过 30 分钟就回收，避免长期运行后残留旧页缓存。
	db.SetConnMaxLifetime(30 * time.Minute)

	s := &Store{
		db:       db,
		coverDir: coverDir,
	}

	if err := s.initSchema(); err != nil {
		db.Close()
		return nil, err
	}

	return s, nil
}

func (s *Store) initSchema() error {
	createPackagesSQL := `
	CREATE TABLE IF NOT EXISTS packages (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		title_id TEXT NOT NULL,
		content_id TEXT NOT NULL,
		title TEXT NOT NULL,
		is_ps5 INTEGER NOT NULL DEFAULT 1,
		platform TEXT DEFAULT '',
		version TEXT DEFAULT '',
		region TEXT DEFAULT '',
		file_path TEXT NOT NULL UNIQUE,
		file_size INTEGER NOT NULL,
		has_cover INTEGER NOT NULL DEFAULT 0,
		category TEXT DEFAULT 'game',
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	CREATE INDEX IF NOT EXISTS idx_packages_title_id ON packages(title_id);
	`
	if _, err := s.db.Exec(createPackagesSQL); err != nil {
		return err
	}

	createSettingsSQL := `
	CREATE TABLE IF NOT EXISTS settings (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);
	`
	if _, err := s.db.Exec(createSettingsSQL); err != nil {
		return err
	}

	// category 字段兼容
	var colExists int
	checkColSQL := `SELECT COUNT(1) FROM pragma_table_info('packages') WHERE name='category'`
	if err := s.db.QueryRow(checkColSQL).Scan(&colExists); err == nil && colExists == 0 {
		if _, err := s.db.Exec(`ALTER TABLE packages ADD COLUMN category TEXT DEFAULT 'game'`); err != nil {
			return err
		}
	}

	// display_name 字段兼容（友好展示名）
	var dnExists int
	checkDnSQL := `SELECT COUNT(1) FROM pragma_table_info('packages') WHERE name='display_name'`
	if err := s.db.QueryRow(checkDnSQL).Scan(&dnExists); err == nil && dnExists == 0 {
		if _, err := s.db.Exec(`ALTER TABLE packages ADD COLUMN display_name TEXT DEFAULT ''`); err != nil {
			return err
		}
	}

	// category_authoritative 字段兼容（分类是否来自 param.json 权威判定）
	var caExists int
	checkCaSQL := `SELECT COUNT(1) FROM pragma_table_info('packages') WHERE name='category_authoritative'`
	if err := s.db.QueryRow(checkCaSQL).Scan(&caExists); err == nil && caExists == 0 {
		if _, err := s.db.Exec(`ALTER TABLE packages ADD COLUMN category_authoritative INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}

	// version_from_param：该记录的版本号是否已从 PKG 内 param.json 读到过。
	//
	// 存在的意义是避免每次扫描都去读几十 GB 的大包。param.json 只有几 KB，
	// 但定位它要读 PKG 尾部头信息，在 NAS 上是几百毫秒级；标记为 1 之后
	// 增量扫描直接跳过。file_size 变化（换了包）时由 scanner 重置该位。
	var vfpExists int
	checkVfpSQL := `SELECT COUNT(1) FROM pragma_table_info('packages') WHERE name='version_from_param'`
	if err := s.db.QueryRow(checkVfpSQL).Scan(&vfpExists); err == nil && vfpExists == 0 {
		if _, err := s.db.Exec(`ALTER TABLE packages ADD COLUMN version_from_param INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}

	// param_epoch：这条记录的版本号是被哪一版解析逻辑读出来的。
	//
	// version_from_param 只说明「读过」，说不出「用哪版逻辑读的」。解析逻辑修了
	// 之后（例如版本号三段式），文件大小没变过的记录会永远停在旧值上。
	// 记下 epoch 就可以让扫描器主动重读一次。
	var peExists int
	checkPeSQL := `SELECT COUNT(1) FROM pragma_table_info('packages') WHERE name='param_epoch'`
	if err := s.db.QueryRow(checkPeSQL).Scan(&peExists); err == nil && peExists == 0 {
		if _, err := s.db.Exec(`ALTER TABLE packages ADD COLUMN param_epoch INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}

	// category 索引，加速按类型过滤
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_packages_category ON packages(category);`); err != nil {
		return err
	}

	// 修复历史库遗留的 content_id UNIQUE 约束（必须在补列之后执行）
	if err := s.migrateContentIDUnique(); err != nil {
		return err
	}

	// 元数据刮削相关列（必须放在表重建之后，否则重建会丢掉这些列）
	if err := s.migrateMetaColumns(); err != nil {
		return err
	}

	// 存量记录的 Bangumi 类型缩写换成完整名称（幂等，跑几次都一样）
	if err := s.migrateGenreNames(); err != nil {
		return err
	}

	return nil
}

// migrateGenreNames 把库里已存的类型缩写（AAVG / ARPG / ADV ...）换成完整名称。
//
// 早期版本直接把 Bangumi 的「游戏类型」原文入库，桌面端的类型标签、TV 端的
// 分类因此显示一串看不懂的字母。新刮削的记录已经在 bangumi.go 里归一化，
// 这里只补历史数据；没有可替换项时不写库，所以每次启动都跑一遍也不会变慢。
func (s *Store) migrateGenreNames() error {
	rows, err := s.db.Query(`SELECT id, coalesce(genres, '') FROM packages WHERE coalesce(genres, '') NOT IN ('', 'null')`)
	if err != nil {
		return err
	}
	type pending struct {
		id     int64
		genres string
	}
	var updates []pending
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return err
		}
		var list []string
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			continue // 不是 JSON 数组的旧值不动
		}
		normalized := NormalizeGenres(list)
		if SameGenres(list, normalized) {
			continue
		}
		encoded, err := json.Marshal(normalized)
		if err != nil {
			continue
		}
		updates = append(updates, pending{id: id, genres: string(encoded)})
	}
	rows.Close() // 必须先关掉游标再写库，否则 SQLite 会锁表
	if err := rows.Err(); err != nil {
		return err
	}

	for _, item := range updates {
		if _, err := s.db.Exec(`UPDATE packages SET genres = ? WHERE id = ?`, item.genres, item.id); err != nil {
			return err
		}
	}
	if len(updates) > 0 {
		log.Printf("[Store] 已把 %d 条记录的类型缩写换成完整名称", len(updates))
	}
	return nil
}

// metaColumns 元数据刮削所需的列（列名 -> 建表片段）。
// 全部带默认值，保证旧库升级后既有记录仍可正常读写。
var metaColumns = []struct{ name, ddl string }{
	{"rawg_id", "INTEGER NOT NULL DEFAULT 0"},
	{"name_cn", "TEXT DEFAULT ''"},
	{"summary", "TEXT DEFAULT ''"},
	{"release_date", "TEXT DEFAULT ''"},
	{"developer", "TEXT DEFAULT ''"},
	{"publisher", "TEXT DEFAULT ''"},
	{"genres", "TEXT DEFAULT ''"},
	{"rating", "REAL NOT NULL DEFAULT 0"},
	{"meta_source", "TEXT DEFAULT ''"},
	{"meta_sources", "TEXT DEFAULT ''"},
	{"art_cover", "TEXT DEFAULT ''"},
	{"art_hero", "TEXT DEFAULT ''"},
	{"art_logo", "TEXT DEFAULT ''"},
	{"art_banner", "TEXT DEFAULT ''"},
	{"art_screenshots", "TEXT DEFAULT ''"},
	{"art_videos", "TEXT DEFAULT ''"},
	{"meta_updated_at", "DATETIME"},
}

// migrateMetaColumns 幂等地补齐元数据列
func (s *Store) migrateMetaColumns() error {
	for _, col := range metaColumns {
		var exists int
		err := s.db.QueryRow(
			`SELECT COUNT(1) FROM pragma_table_info('packages') WHERE name = ?`, col.name,
		).Scan(&exists)
		if err != nil {
			return err
		}
		if exists > 0 {
			continue
		}
		if _, err := s.db.Exec(
			`ALTER TABLE packages ADD COLUMN ` + col.name + ` ` + col.ddl,
		); err != nil {
			return fmt.Errorf("新增元数据列 %s 失败: %w", col.name, err)
		}
		log.Printf("[Store] packages 表新增元数据列: %s", col.name)
	}

	// 便于按「是否已刮削」筛选
	if _, err := s.db.Exec(
		`CREATE INDEX IF NOT EXISTS idx_packages_rawg_id ON packages(rawg_id);`,
	); err != nil {
		return err
	}
	if _, err := s.db.Exec(
		`CREATE INDEX IF NOT EXISTS idx_packages_meta_source ON packages(meta_source);`,
	); err != nil {
		return err
	}

	// 元数据源已从 IGDB 切换为 RAWG，清掉废弃的 igdb_id 列
	if err := s.migrateDropIGDBColumn(); err != nil {
		return err
	}
	return nil
}

// migrateDropIGDBColumn 删除历史遗留的 igdb_id 列及其索引。
//
// SQLite 3.35+ 才支持 ALTER TABLE ... DROP COLUMN。删除失败只记日志、不阻断启动：
// 该列已不再被任何代码读写，留着也无害。
func (s *Store) migrateDropIGDBColumn() error {
	var exists int
	if err := s.db.QueryRow(
		`SELECT COUNT(1) FROM pragma_table_info('packages') WHERE name = 'igdb_id'`,
	).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return nil
	}
	if _, err := s.db.Exec(`DROP INDEX IF EXISTS idx_packages_igdb_id`); err != nil {
		return err
	}
	if _, err := s.db.Exec(`ALTER TABLE packages DROP COLUMN igdb_id`); err != nil {
		log.Printf("[Store] 删除废弃列 igdb_id 失败（不影响运行）: %v", err)
		return nil
	}
	log.Printf("[Store] packages 表已删除废弃列 igdb_id")
	return nil
}

// migrateContentIDUnique 修复早期版本遗留的 `content_id UNIQUE` 约束。
//
// 早期建表语句把 content_id 设为 UNIQUE，导致同一游戏更换路径后（例如外接盘
// 盘符变化、文件搬迁）再次入库时报 “UNIQUE constraint failed: packages.content_id”，
// 扫描整体失败。SQLite 无法直接删除列约束，这里通过「重建表 + 迁移数据」修复，
// 只保留 file_path 一个唯一约束。
func (s *Store) migrateContentIDUnique() error {
	var cnt int
	err := s.db.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master
		 WHERE type='index' AND tbl_name='packages' AND name LIKE 'sqlite_autoindex_packages_%'`,
	).Scan(&cnt)
	if err != nil {
		return nil // 表不存在等情况，跳过
	}
	if cnt < 2 {
		return nil // 仅有 file_path 一个唯一约束，无需迁移
	}

	log.Printf("[Store] 检测到历史库的 content_id UNIQUE 约束，正在重建 packages 表以修复...")

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmts := []string{
		`CREATE TABLE packages_migrated (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title_id TEXT NOT NULL,
			content_id TEXT NOT NULL,
			title TEXT NOT NULL,
			display_name TEXT DEFAULT '',
			is_ps5 INTEGER NOT NULL DEFAULT 1,
			platform TEXT DEFAULT '',
			version TEXT DEFAULT '',
			region TEXT DEFAULT '',
			file_path TEXT NOT NULL UNIQUE,
			file_size INTEGER NOT NULL,
			has_cover INTEGER NOT NULL DEFAULT 0,
			category TEXT DEFAULT 'game',
			category_authoritative INTEGER NOT NULL DEFAULT 0,
			version_from_param INTEGER NOT NULL DEFAULT 0,
			param_epoch INTEGER NOT NULL DEFAULT 0,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`INSERT INTO packages_migrated
			(id, title_id, content_id, title, display_name, is_ps5, platform, version, region,
			 file_path, file_size, has_cover, category, category_authoritative,
			 version_from_param, param_epoch, updated_at)
		 SELECT id, title_id, content_id, title, COALESCE(display_name,''), is_ps5,
		        COALESCE(platform,''), COALESCE(version,''), COALESCE(region,''),
		        file_path, file_size, has_cover, COALESCE(category,'game'),
		        COALESCE(category_authoritative,0), COALESCE(version_from_param,0),
		        COALESCE(param_epoch,0), updated_at
		 FROM packages`,
		`DROP TABLE packages`,
		`ALTER TABLE packages_migrated RENAME TO packages`,
		`CREATE INDEX IF NOT EXISTS idx_packages_title_id ON packages(title_id)`,
		`CREATE INDEX IF NOT EXISTS idx_packages_category ON packages(category)`,
	}
	for _, q := range stmts {
		if _, err := tx.Exec(q); err != nil {
			return fmt.Errorf("重建 packages 表失败: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	log.Printf("[Store] packages 表重建完成：content_id 唯一约束已移除")
	return nil
}

// DeleteByFilePath 按文件路径删除记录（用于实时监测到文件被删除时同步清理）
func (s *Store) DeleteByFilePath(filePath string) error {
	_, err := s.db.Exec(`DELETE FROM packages WHERE file_path = ?`, filePath)
	return err
}

// GetSetting 获取配置
func (s *Store) GetSetting(key string) (string, error) {
	var val string
	err := s.db.QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&val)
	if err != nil {
		return "", err
	}
	return val, nil
}

// SetSetting 保存配置
func (s *Store) SetSetting(key, val string) error {
	_, err := s.db.Exec(`
		INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value;
	`, key, val)
	return err
}

// platformDirSettings 平台目录的 settings 键 → 环境变量名。
//
// 环境变量优先于数据库设置：容器化 / 多盘部署时，改 compose 的 env 即可
// 切换目录，不需要再进界面改一遍（也避免两份配置不一致）。
var platformDirSettings = []struct {
	Setting string
	Env     string
}{
	{"ps5_dir", "PS5_DIR"},
	{"ps4_dir", "PS4_DIR"},
}

// GetScanDirs 获取所有配置的扫描目录（去重）。
//
// 优先级：环境变量（PS5_DIR / PS4_DIR）> settings 表 > defaultDir。
// 某个平台设了环境变量后就不再读取该平台的 settings，避免新旧路径同时被扫描。
func (s *Store) GetScanDirs(defaultDir string) []string {
	dirSet := make(map[string]bool)
	for _, item := range platformDirSettings {
		if v := strings.TrimSpace(os.Getenv(item.Env)); v != "" {
			dirSet[v] = true
			continue
		}
		val, err := s.GetSetting(item.Setting)
		if err == nil && strings.TrimSpace(val) != "" {
			dirSet[strings.TrimSpace(val)] = true
		}
	}

	// 读取自定义目录列表
	customJSON, err := s.GetSetting("custom_dirs")
	if err == nil && customJSON != "" {
		var customs []string
		if err := json.Unmarshal([]byte(customJSON), &customs); err == nil {
			for _, c := range customs {
				if strings.TrimSpace(c) != "" {
					dirSet[strings.TrimSpace(c)] = true
				}
			}
		}
	}

	var result []string
	for d := range dirSet {
		result = append(result, d)
	}

	if len(result) == 0 && defaultDir != "" {
		result = append(result, defaultDir)
	}

	return result
}

func (s *Store) SavePackage(p *Package, coverData []byte) error {
	// 若传入了有效的封面二进制（来自 PKG 内置 icon0），则 hasCover=1
	hasCover := 0
	if len(coverData) > 0 {
		hasCover = 1
	}

	p.Category = strings.ToLower(strings.TrimSpace(p.Category))
	if p.Category == "" {
		p.Category = "game"
	}

	// 身份字段的保护标记：本次的身份字段是否来自包内 param.json。
	//
	// 走快路径（不读包）时 TitleID / ContentID / 真实名称都只是从文件名猜的，
	// 而大量包的文件名里既没有 TitleID 也没有 ContentID，猜出来就是空串。
	// 早期这里无条件覆盖，结果一次快路径扫描把库里正确的身份字段全洗掉了
	// （线上实测 31 条 title_id、44 条 content_id 变空，OCTOPATH 的真实名字
	// 退化成 "[OCTOPATH TRAVELER II]-[PPSA09809]"）。
	//
	// 用参数 ?15 传给 SQL，下面的 CASE 里用 ?15 判断。
	trusted := 0
	if p.CategoryAuthoritative {
		trusted = 1
	}

	query := `
	INSERT INTO packages (
		title_id, content_id, title, display_name, is_ps5, platform, version, region,
		file_path, file_size, has_cover, category, category_authoritative, version_from_param,
		param_epoch, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
	ON CONFLICT(file_path) DO UPDATE SET
		title_id = CASE
			WHEN ?16 = 1 THEN excluded.title_id
			WHEN excluded.title_id <> '' THEN excluded.title_id
			ELSE packages.title_id END,
		content_id = CASE
			WHEN ?16 = 1 THEN excluded.content_id
			WHEN excluded.content_id <> '' THEN excluded.content_id
			ELSE packages.content_id END,
		title = CASE
			WHEN ?16 = 1 THEN excluded.title
			WHEN excluded.title <> '' AND packages.title = '' THEN excluded.title
			ELSE packages.title END,
		display_name = CASE
			WHEN ?15 = 1 AND excluded.display_name <> '' THEN excluded.display_name
			WHEN excluded.display_name <> '' AND packages.display_name = '' THEN excluded.display_name
			ELSE packages.display_name END,
		is_ps5 = excluded.is_ps5,
		platform = excluded.platform,
		-- 版本号：优先用本次从 param.json 读到的权威值；否则沿用库里已有的 PARAM 版本，
		-- 避免一次没读到就把 "v2.0.6" 降级回文件名推测的 "v2.0"。
		version = CASE
			WHEN excluded.version_from_param = 1 THEN excluded.version
			WHEN packages.version_from_param = 1 AND packages.file_size = excluded.file_size THEN packages.version
			ELSE excluded.version END,
		version_from_param = CASE
			WHEN excluded.version_from_param = 1 THEN 1
			WHEN packages.file_size = excluded.file_size THEN packages.version_from_param
			ELSE 0 END,
		region = excluded.region,
		file_size = excluded.file_size,
		has_cover = CASE WHEN excluded.has_cover = 1 THEN 1 ELSE packages.has_cover END,
		category = excluded.category,
		category_authoritative = excluded.category_authoritative,
		-- epoch 与 version 同进退：只有这次真的读到 param.json 才把它刷新成当前值，
		-- 否则保留旧值，别把「旧逻辑读过」谎报成「新逻辑读过」。
		param_epoch = CASE
			WHEN excluded.version_from_param = 1 THEN excluded.param_epoch
			WHEN packages.file_size = excluded.file_size THEN packages.param_epoch
			ELSE 0 END,
		updated_at = CURRENT_TIMESTAMP;
	`

	isPS5Int := 0
	if p.IsPS5 {
		isPS5Int = 1
	}
	authInt := 0
	if p.CategoryAuthoritative {
		authInt = 1
	}
	vfpInt := 0
	if p.VersionFromParam {
		vfpInt = 1
	}

	_, err := s.db.Exec(query,
		p.TitleID, p.ContentID, p.Title, p.DisplayName, isPS5Int, p.Platform, p.Version, p.Region,
		p.FilePath, p.FileSize, hasCover, p.Category, authInt, vfpInt,
		p.ParamEpoch, trusted,
	)
	return err
}

func (s *Store) GetGames(search string) ([]Package, error) {
	query := `
	SELECT p.id, p.title_id, p.content_id, p.title, coalesce(p.display_name,''), p.is_ps5,
	       coalesce(p.platform, ''),
	       COALESCE((SELECT p2.version FROM packages p2
	                 WHERE p2.title_id = p.title_id AND p2.category = 'patch' AND p2.version <> ''
	                 LIMIT 1), coalesce(p.version, '')),
	       coalesce(p.region, ''),
	       p.file_path, p.file_size, p.has_cover, coalesce(p.category, 'game'), p.updated_at,
	       (SELECT COUNT(1) FROM packages d WHERE d.title_id = p.title_id AND d.category = 'dlc') as dlc_count
	FROM packages p
	WHERE p.category = 'game'
	`
	var args []interface{}
	if search != "" {
		query += ` AND (p.title LIKE ? OR p.display_name LIKE ? OR p.title_id LIKE ? OR p.region LIKE ?)`
		term := "%" + search + "%"
		args = append(args, term, term, term, term)
	}
	query += ` ORDER BY p.id DESC`

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Package
	for rows.Next() {
		var p Package
		var isPS5, hasCover int
		if err := rows.Scan(
			&p.ID, &p.TitleID, &p.ContentID, &p.Title, &p.DisplayName, &isPS5,
			&p.Platform, &p.Version, &p.Region,
			&p.FilePath, &p.FileSize, &hasCover, &p.Category, &p.UpdatedAt,
			&p.DLCCount,
		); err != nil {
			return nil, err
		}
		p.IsPS5 = (isPS5 == 1)
		p.HasCover = (hasCover == 1)
		if (p.Region == "" || p.Region == "全球") && len(p.ContentID) >= 2 {
			switch strings.ToUpper(p.ContentID[:2]) {
			case "HP":
				p.Region = "港版"
			case "JP":
				p.Region = "日版"
			case "UP":
				p.Region = "美版"
			case "EP":
				p.Region = "欧版"
			case "KP":
				p.Region = "韩版"
			}
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

// GetPathByContentID 查出与给定 ContentID 相同、且已入库的另一条记录的路径。
//
// 用途：同一个包被复制到不同目录（例如 DLC 先放进 dlc/ 又平铺一份）时，
// file_path 不同但 content_id 完全一致——它们是同一件内容，不该算两条。
// 返回 "" 表示没有别的记录占用这个 ContentID；查库出错时也返回 ""（宁可重复也不误删）。
func (s *Store) GetPathByContentID(contentID, excludePath string) string {
	if strings.TrimSpace(contentID) == "" {
		return ""
	}
	var path string
	err := s.db.QueryRow(
		`SELECT file_path FROM packages WHERE content_id = ? AND file_path <> ? ORDER BY id ASC LIMIT 1`,
		contentID, excludePath,
	).Scan(&path)
	if err != nil {
		return ""
	}
	return path
}

// GetDLCsByTitleID 返回某个 TitleID 下的全部 DLC，供安装流程使用。
// 同一 ContentID 只保留一条：库里可能残留同包的多份拷贝记录。
func (s *Store) GetDLCsByTitleID(titleID string) ([]Package, error) {
	query := `
	SELECT id, title_id, content_id, title, coalesce(display_name,''), is_ps5,
	       coalesce(platform, ''), coalesce(version, ''), coalesce(region, ''),
	       file_path, file_size, has_cover, coalesce(category, 'dlc'), updated_at, 0 as dlc_count
	FROM packages
	WHERE title_id = ? AND category = 'dlc'
	ORDER BY id ASC
	`
	rows, err := s.db.Query(query, titleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Package
	seenContentID := make(map[string]bool)
	for rows.Next() {
		var p Package
		var isPS5, hasCover int
		if err := rows.Scan(
			&p.ID, &p.TitleID, &p.ContentID, &p.Title, &p.DisplayName, &isPS5,
			&p.Platform, &p.Version, &p.Region,
			&p.FilePath, &p.FileSize, &hasCover, &p.Category, &p.UpdatedAt,
			&p.DLCCount,
		); err != nil {
			return nil, err
		}
		p.IsPS5 = (isPS5 == 1)
		p.HasCover = (hasCover == 1)
		if p.ContentID != "" {
			if seenContentID[p.ContentID] {
				continue
			}
			seenContentID[p.ContentID] = true
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

// GetPackagesByTitleID 返回某个 TitleID 下的全部包（本体 / 补丁 / DLC），
// 供 TV 端详情页列出可安装项。
func (s *Store) GetPackagesByTitleID(titleID string) ([]Package, error) {
	query := `
	SELECT id, title_id, content_id, title, coalesce(display_name,''), is_ps5,
	       coalesce(platform, ''), coalesce(version, ''), coalesce(region, ''),
	       file_path, file_size, has_cover, coalesce(category, 'game'), updated_at, 0 as dlc_count
	FROM packages
	WHERE title_id = ?
	ORDER BY
	  CASE coalesce(category, 'game') WHEN 'game' THEN 0 WHEN 'patch' THEN 1 ELSE 2 END,
	  id ASC
	`
	rows, err := s.db.Query(query, titleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Package
	for rows.Next() {
		var p Package
		var isPS5, hasCover int
		if err := rows.Scan(
			&p.ID, &p.TitleID, &p.ContentID, &p.Title, &p.DisplayName, &isPS5,
			&p.Platform, &p.Version, &p.Region,
			&p.FilePath, &p.FileSize, &hasCover, &p.Category, &p.UpdatedAt,
			&p.DLCCount,
		); err != nil {
			return nil, err
		}
		p.IsPS5 = (isPS5 == 1)
		p.HasCover = (hasCover == 1)
		list = append(list, p)
	}
	return list, rows.Err()
}

func (s *Store) GetPackageByID(id int64) (*Package, error) {
	query := `
	SELECT id, title_id, content_id, title, coalesce(display_name,''), is_ps5,
	       coalesce(platform, ''), coalesce(version, ''), coalesce(region, ''),
	       file_path, file_size, has_cover, coalesce(category, 'game'), updated_at,
	       (SELECT COUNT(1) FROM packages d WHERE d.title_id = packages.title_id AND d.category = 'dlc') as dlc_count
	FROM packages
	WHERE id = ?
	`
	var p Package
	var isPS5, hasCover int
	err := s.db.QueryRow(query, id).Scan(
		&p.ID, &p.TitleID, &p.ContentID, &p.Title, &p.DisplayName, &isPS5,
		&p.Platform, &p.Version, &p.Region,
		&p.FilePath, &p.FileSize, &hasCover, &p.Category, &p.UpdatedAt,
		&p.DLCCount,
	)
	if err != nil {
		return nil, err
	}
	p.IsPS5 = (isPS5 == 1)
	p.HasCover = (hasCover == 1)
	return &p, nil
}

func (s *Store) DeletePackage(id int64) error {
	_, err := s.db.Exec("DELETE FROM packages WHERE id = ?", id)
	return err
}

// ListPackagesForRefine 返回用于「重新分类 + 名称美化」的最小字段集
func (s *Store) ListPackagesForRefine() ([]Package, error) {
	rows, err := s.db.Query(`
		SELECT id, title_id, content_id, title, coalesce(display_name,''),
		       coalesce(category,'game'), file_path, file_size, coalesce(platform,''),
		       coalesce(category_authoritative, 0)
		FROM packages
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Package
	for rows.Next() {
		var p Package
		var auth int
		if err := rows.Scan(&p.ID, &p.TitleID, &p.ContentID, &p.Title, &p.DisplayName,
			&p.Category, &p.FilePath, &p.FileSize, &p.Platform, &auth); err != nil {
			return nil, err
		}
		p.CategoryAuthoritative = (auth == 1)
		list = append(list, p)
	}
	return list, rows.Err()
}

// UpdateMeta 更新分类与展示名（不改变 authoritative 标记）
func (s *Store) UpdateMeta(id int64, category, displayName string) error {
	_, err := s.db.Exec(`UPDATE packages SET category = ?, display_name = ? WHERE id = ?`,
		category, displayName, id)
	return err
}

// ParamVersionIndex 返回「已从 PKG 内读到版本号」的记录，供扫描器跳过重复读取。
// key 为 file_path，值为记录的 file_size。
//
// minEpoch 用来表达「读它的那次解析逻辑是否已经过时」：低于该 epoch 的记录
// 不放进索引，扫描器因此会重读一次包内 param.json。参数解析逻辑升级时
// （比如版本号从两段改成三段），调用方把 epoch 提高即可让旧记录自动刷新，
// 否则文件大小没变过的记录会永远停在旧值上。
func (s *Store) ParamVersionIndex(minEpoch int) (map[string]int64, error) {
	rows, err := s.db.Query(
		`SELECT file_path, coalesce(file_size,0) FROM packages
		 WHERE version_from_param = 1 AND coalesce(param_epoch,0) >= ?`, minEpoch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]int64)
	for rows.Next() {
		var p string
		var sz int64
		if err := rows.Scan(&p, &sz); err != nil {
			return nil, err
		}
		out[p] = sz
	}
	return out, rows.Err()
}

// ListFilePaths 返回所有记录的 id / title_id / category / 文件路径，
// 供「失效清理」与「实时可用性过滤」使用
func (s *Store) ListFilePaths() ([]Package, error) {
	rows, err := s.db.Query(`SELECT id, coalesce(title_id,''), coalesce(category,'game'), file_path FROM packages`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Package
	for rows.Next() {
		var p Package
		if err := rows.Scan(&p.ID, &p.TitleID, &p.Category, &p.FilePath); err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

// ListPackageRows 返回聚合「一个 TitleID 到底有哪些包」所需的最小字段集。
//
// 与 ListFilePaths 的区别：这里额外带 file_size / platform / version，
// 让 Overdrive 的 manifest 能在一次查询里算出总容量、补丁与 DLC 标记，
// 不必为每款游戏再查一次库（避免 N+1）。
func (s *Store) ListPackageRows() ([]Package, error) {
	rows, err := s.db.Query(`
		SELECT id, coalesce(title_id,''), coalesce(category,'game'),
		       coalesce(platform,''), coalesce(version,''), file_path, coalesce(file_size,0)
		FROM packages
		ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Package
	for rows.Next() {
		var p Package
		if err := rows.Scan(&p.ID, &p.TitleID, &p.Category, &p.Platform, &p.Version, &p.FilePath, &p.FileSize); err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func (s *Store) SetCoverStatus(id int64, hasCover bool) error {
	val := 0
	if hasCover {
		val = 1
	}
	_, err := s.db.Exec("UPDATE packages SET has_cover = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?", val, id)
	return err
}

func (s *Store) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}
