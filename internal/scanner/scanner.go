package scanner

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ps5-manager/internal/cover"
	"ps5-manager/internal/meta"
	"ps5-manager/internal/pkg"
	"ps5-manager/internal/store"
)

// errNoPipeline 未启用元数据刮削
var errNoPipeline = errors.New("元数据刮削未启用")

type Scanner struct {
	store *store.Store
	cover *cover.Store

	// ---- 元数据刮削（见 enrich.go）----
	enrichMu      sync.Mutex
	meta          *meta.Pipeline
	rootsProvider func() []string
	progress      EnrichProgress

	// knownParam 记录「已经从 PKG 内读到版本号」的文件 → 文件大小，
	// 用于跳过重复的尾部读取（见 shouldReadParam）。
	knownMu    sync.Mutex
	knownParam map[string]int64
	knownErr   bool
}

func NewScanner(s *store.Store, cs *cover.Store) *Scanner {
	return &Scanner{store: s, cover: cs}
}

// ScanDirectories 扫描给定的多个目录列表（支持 NAS 挂载路径与本地相对/绝对路径）。
// 流程：逐个目录扫描 → 清理失效记录 → 为缺失封面的游戏补齐封面。
func (s *Scanner) ScanDirectories(ctx context.Context, dirPaths []string) {
	var scannedRoots []string
	for _, dir := range dirPaths {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			abs = dir
		}
		if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
			log.Printf("[Scanner] 目录不存在或无访问权限，跳过: %s", abs)
			continue
		}
		if err := s.ScanDirectory(ctx, abs); err != nil {
			log.Printf("[Scanner] 目录扫描结束或跳过 %s: %v", abs, err)
			continue
		}
		scannedRoots = append(scannedRoots, abs)
	}

	// 清理「本次成功扫描到的根目录下、但文件已不存在」的失效记录
	s.PruneMissing(scannedRoots)

	// 为缺失封面的游戏补齐竖版封面
	s.FetchMissingCovers(ctx)
}

func (s *Scanner) ScanDirectory(ctx context.Context, dirPath string) error {
	absPath, err := filepath.Abs(dirPath)
	if err != nil {
		absPath = dirPath
	}

	info, err := os.Stat(absPath)
	if err != nil {
		log.Printf("[Scanner] 目标目录不存在或无访问权限，跳过: %s", absPath)
		return nil
	}
	if !info.IsDir() {
		return nil
	}

	log.Printf("[Scanner] 开始扫描目录: %s", absPath)
	// 逐目录处理，而不是逐文件：DLC 与本体平铺在同一文件夹时，只能靠
	// 「同 TitleID 下谁最大 = 本体」来分辨，这要求处理某个文件时能看到同目录
	// 的其它包，而 filepath.Walk 的遍历顺序不可依赖。
	return filepath.Walk(absPath, func(path string, fileInfo os.FileInfo, err error) error {
		if err != nil {
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		if fileInfo.IsDir() {
			return s.scanDirGroup(ctx, path)
		}
		return nil
	})
}

// scanDirGroup 处理一个目录下的全部 PKG：先建 peers 清单，再逐个解析入库。
func (s *Scanner) scanDirGroup(ctx context.Context, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	peers := make(map[string]int64, len(entries))
	var paths []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if ignoredFile(name) || strings.ToLower(filepath.Ext(name)) != ".pkg" {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		peers[name] = info.Size()
		paths = append(paths, filepath.Join(dir, name))
	}

	for _, p := range paths {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		s.handlePKGSafely(p, peers)
	}
	return nil
}

// handlePKGSafely 在解析单个包时兜住 panic。
//
// 一个截断的 PKG、容量对不上的稀疏文件、或者将来某处漏掉的边界检查，
// 只要 panic 一次，整条扫描（进而是启动流程、目录监测）就断了，
// 用户看到的是「库里少了一半游戏」。宁可跳过这一个包并留下日志。
func (s *Scanner) handlePKGSafely(path string, peers map[string]int64) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("[Scanner] 解析异常已拦截，跳过该包: %s: %v", path, rec)
		}
	}()
	s.handlePKGWithPeers(path, peers)
}

// ScanFile 解析并入库单个游戏文件（供实时监测增量调用）
func (s *Scanner) ScanFile(path string) {
	if ignoredFile(path) {
		return
	}
	if strings.ToLower(filepath.Ext(path)) == ".pkg" {
		s.handlePKG(path)
	}
}

// ScanFiles 批量解析并入库指定文件（增量扫描）
func (s *Scanner) ScanFiles(ctx context.Context, paths []string) {
	for _, p := range paths {
		select {
		case <-ctx.Done():
			return
		default:
		}
		s.ScanFile(p)
	}
}

// RemoveFiles 移除指定文件对应的记录（文件被删除时同步清理）
func (s *Scanner) RemoveFiles(paths []string) {
	for _, p := range paths {
		if err := s.store.DeleteByFilePath(p); err != nil {
			log.Printf("[Scanner] 移除记录失败 %s: %v", p, err)
			continue
		}
		log.Printf("[Scanner] 已移除记录（文件不存在）: %s", p)
	}
}

// handlePKG 解析并入库 PlayStation PKG
//
// 性能关键：param.json 里有权威的 contentVersion 与分类，但定位它需要读 PKG
// 尾部头信息。NAS 上几十 GB 的包做一次额外 IO 要数百毫秒，全库扫描时会累加。
// 因此这里分两级：
//
//  1. 快路径——文件名解析 + 一条记录级 stat。版本号用文件名里的值
//     （现在已支持三段式 v1.6.38），足够展示。
//  2. 慢路径——仅当记录「从未读过 PKG」或「文件大小变了（换了包）」时，
//     才打开 PKG 读 param.json，拿到权威 contentVersion 与真实名称。
//
// 这样首屏不再为每个大包付出一次尾部寻道，而新包的版本号依然是精确的。
func (s *Scanner) handlePKG(path string) {
	s.handlePKGSafely(path, nil)
}

// handlePKGWithPeers 解析并入库单个 PKG。peers 为「同目录全部 PKG 的文件名 → 字节数」，
// 用于在 DLC/本体平铺时按体积关系分类；为 nil 时退回纯文件名启发式。
func (s *Scanner) handlePKGWithPeers(path string, peers map[string]int64) {
	fi, statErr := os.Stat(path)
	if statErr != nil {
		log.Printf("[Scanner] 无法读取文件信息，跳过: %s: %v", path, statErr)
		return
	}

	parsed, err := pkg.ParseFilenameOnlyInDir(path, peers)
	if err != nil {
		log.Printf("[Scanner] 解析 PKG 失败跳过: %s: %v", path, err)
		return
	}
	parsed.FileSize = fi.Size()

	// 是否需要读包内 param.json
	if s.shouldReadParam(path, fi.Size()) {
		if info, perr := pkg.ParseInDir(path, peers); perr == nil {
			// 包内信息优先，但用文件名解析的结果托底（有些包 param.json 不可读）
			parsed = info
			parsed.FileSize = fi.Size()
		}
	}

	// 展示名：优先 PKG 内 param.json 真实名称；DLC 无真实名时才做标签美化
	displayName := pkg.DisplayNameFor(parsed.Title, parsed.ContentID, parsed.Category, parsed.HasRealTitle)

	rec := &store.Package{
		TitleID:               parsed.TitleID,
		ContentID:             parsed.ContentID,
		Title:                 parsed.Title,
		DisplayName:           displayName,
		IsPS5:                 parsed.IsPS5,
		Platform:              parsed.Platform,
		Version:               parsed.Version,
		Region:                parsed.Region,
		Category:              parsed.Category,
		FilePath:              path,
		FileSize:              parsed.FileSize,
		CategoryAuthoritative: parsed.CategoryFromParam,
		VersionFromParam:      parsed.VersionFromParam,
	}
	// 只有真的读到了包内 param.json 才记 epoch，否则下次仍然要重读。
	if parsed.VersionFromParam {
		rec.ParamEpoch = parserEpoch
	}

	// 同一个包被复制到别的目录（典型：DLC 在 dlc/ 里放一份、又在游戏根目录平铺一份）
	// 时，file_path 不同但 content_id 完全相同。库里已有同一件内容就不再重复收录，
	// 否则界面上会出现两个一模一样的 DLC，安装时也会重复下发。
	if prev := s.store.GetPathByContentID(parsed.ContentID, path); prev != "" {
		log.Printf("[Scanner] 跳过重复内容 %s (%s)，已收录于 %s", displayName, parsed.ContentID, prev)
		return
	}

	if err := s.store.SavePackage(rec, parsed.CoverImage); err != nil {
		log.Printf("[Scanner] 保存入库失败: %s: %v", path, err)
		return
	}
	log.Printf("[Scanner] 已收录 %s [%s] (%s): %s %s", parsed.Platform, parsed.Category, parsed.TitleID, displayName, parsed.Version)
}

// shouldReadParam 判断是否值得为这个文件打开 PKG 读 param.json。
//
// 需要读的情况：
//  1. 库里没有这条记录（新包）；
//  2. 文件大小与记录不同（换包了）；
//  3. 记录是旧版解析逻辑读出来的（parserEpoch 已升级）。
//
// 其余情况沿数据库里已经读到的结果，避免每次启动都去寻道。
func (s *Scanner) shouldReadParam(path string, size int64) bool {
	s.knownMu.Lock()
	defer s.knownMu.Unlock()
	if s.knownParam == nil {
		idx, err := s.store.ParamVersionIndex(parserEpoch)
		if err != nil {
			// 读不到索引时保守处理：不读包，靠文件名解析
			log.Printf("[Scanner] 读取版本索引失败，本轮跳过包内解析: %v", err)
			s.knownParam = map[string]int64{}
			s.knownErr = true
			return false
		}
		s.knownParam = idx
	}
	if s.knownErr {
		return false
	}
	// 索引里只收「已用当前 epoch 读过」的记录，查不到就说明需要读。
	prev, ok := s.knownParam[path]
	if !ok {
		return true
	}
	return prev != size
}

// parserEpoch 解析逻辑的版本号。
//
// shouldReadParam 的「文件大小没变就不重读」是有代价的：一旦解析逻辑本身修了
// （比如版本号从两段改成三段、新增了 DLC 判定），库里那些早就读过的记录会
// 永远停留在旧值上——文件没动过，就再也不会被重读。
//
// 所以把「读过 param.json」的语义扩展成「用 epoch 这一版的逻辑读过」：
// 升级 epoch 会让所有记录在下一轮扫描时重读一次，代价是一次性的大包寻道。
//
// 什么时候必须 +1：改变了会影响落库结果的解析行为。
//
//	epoch 1 → 2：版本号三段式（05.005.000 不再被折成 5.5）
const parserEpoch = 2

// PruneMissing 删除「文件已不存在」的记录。
//
// 安全约束：只处理 file_path 位于 roots（本次成功扫描到的目录）之下的记录，
// 避免外接硬盘临时离线时把整库误删。
func (s *Scanner) PruneMissing(roots []string) {
	if len(roots) == 0 {
		return
	}

	// 只清理「确实可读且非空」的根目录。
	// NAS / 外接盘掉线时挂载点会退化成空目录，此时扫描会「成功」但 0 个文件，
	// 若照常清理就会把该目录下的全部记录（含元数据与封面）一并删光。
	safeRoots := make([]string, 0, len(roots))
	for _, r := range roots {
		entries, err := os.ReadDir(r)
		if err != nil || len(entries) == 0 {
			log.Printf("[Scanner] 失效清理：跳过不可读或为空的根目录 %s", r)
			continue
		}
		safeRoots = append(safeRoots, r)
	}
	if len(safeRoots) == 0 {
		return
	}

	list, err := s.store.ListFilePaths()
	if err != nil {
		log.Printf("[Scanner] 失效清理：读取记录失败: %v", err)
		return
	}

	removed := 0
	for _, p := range list {
		if p.FilePath == "" || !pathUnderAny(p.FilePath, safeRoots) {
			continue
		}
		if _, err := os.Stat(p.FilePath); err == nil && !ignoredFile(p.FilePath) {
			continue // 文件仍在
		}
		if err := s.store.DeletePackage(p.ID); err != nil {
			log.Printf("[Scanner] 失效清理：删除失败 id=%d: %v", p.ID, err)
			continue
		}
		removed++
	}
	if removed > 0 {
		log.Printf("[Scanner] 失效清理完成：移除 %d 条记录（文件已删除或不是游戏文件）", removed)
	}
}

// ignoredFile 判断这些「不是游戏文件」的东西。
//
// macOS 在 SMB / exFAT 共享上写文件时会同时生成一个 ._ 开头的 AppleDouble
// 伴随文件（存 Finder 标签和扩展属性），扩展名和原文件一模一样，于是同一个
// PKG 会被扫成两条记录：本体几十 GB，伴随文件 0 字节。Windows 的 Thumbs.db 同理。
func ignoredFile(path string) bool {
	name := filepath.Base(path)
	return strings.HasPrefix(name, ".") || name == "Thumbs.db"
}

// pathUnderAny 判断文件路径是否位于任一给定根目录之下
func pathUnderAny(filePath string, roots []string) bool {
	ap, err := filepath.Abs(filePath)
	if err != nil {
		ap = filePath
	}
	for _, r := range roots {
		rel, err := filepath.Rel(r, ap)
		if err != nil {
			continue
		}
		if rel == "." || strings.HasPrefix(rel, "..") {
			continue
		}
		return true
	}
	return false
}

// FetchMissingCovers 为所有「尚无本地封面」的游戏自动抓取封面：
//  1. 优先使用元数据刮削已拿到的高清素材地址（RAWG / SteamGridDB / 本地 gamelist）
//  2. 回退 PS Store 官方竖版封面（2:3）
func (s *Scanner) FetchMissingCovers(ctx context.Context) {
	if s.cover == nil {
		return
	}
	games, err := s.store.GetGames("")
	if err != nil {
		log.Printf("[Scanner] 自动封面：读取游戏列表失败: %v", err)
		return
	}

	missing := func(g store.Package) bool {
		if s.cover.Exists(g.TitleID, g.ID) {
			return false
		}
		return g.TitleID != "" || g.ContentID != ""
	}

	// 一次性取回待处理记录的刮削元数据，避免逐条查询
	var pendingIDs []int64
	for i := range games {
		if missing(games[i]) {
			pendingIDs = append(pendingIDs, games[i].ID)
		}
	}
	if len(pendingIDs) == 0 {
		return
	}

	metaByID, err := s.store.GetMetaForIDs(pendingIDs)
	if err != nil {
		log.Printf("[Scanner] 自动封面：读取元数据失败: %v", err)
		metaByID = nil
	}

	log.Printf("[Scanner] 检测到 %d 个游戏缺少封面，开始自动抓取...", len(pendingIDs))

	pipe := s.pipeline()
	fetched := 0
	for i := range games {
		select {
		case <-ctx.Done():
			return
		default:
		}
		g := games[i]
		if !missing(g) {
			continue
		}

		var imgData []byte
		target := s.cover

		// 1) 先用刮削到的高清素材（在线 URL 直接下载；本地 file:// 直接读）
		//
		// 只用竖版封面：Hero / Banner 都是 16:9 横图，塞进 2:3 的封面位只会被
		// 裁成一条中间的窄条，看起来像「贴错了图」。没有竖版封面就交给下面的
		// 平台官方封面兜底。
		if m := metaByID[g.ID]; m != nil && pipe != nil {
			if candidate := strings.TrimSpace(m.Cover); candidate != "" {
				if data, ferr := meta.FetchImage(ctx, pipe.Config(), candidate); ferr == nil && len(data) > 1024 {
					imgData = data
				}
			}
		}

		// 2) 回退到 PS 官方封面接口
		if len(imgData) <= 1024 {
			imgData = pkg.FetchOnlineCoverByGameID(g.TitleID, g.ContentID)
		}

		if len(imgData) <= 1024 {
			log.Printf("[Scanner] 自动封面未命中: %s (%s)", g.Title, g.TitleID)
			continue
		}
		if err := target.Save(g.TitleID, g.ID, imgData); err != nil {
			log.Printf("[Scanner] 自动封面保存失败: %s: %v", g.Title, err)
			continue
		}
		_ = s.store.SetCoverStatus(g.ID, true)
		fetched++
		log.Printf("[Scanner] 自动封面已获取: %s (%s) %d bytes", g.Title, g.TitleID, len(imgData))
		time.Sleep(300 * time.Millisecond)
	}

	if fetched > 0 {
		log.Printf("[Scanner] 自动封面抓取完成：成功 %d/%d", fetched, len(pendingIDs))
	}
}

// ReclassifyCategories 对数据库中已有记录重新计算内容类型（game / dlc）与展示名。
//
// 注意：category 若已由 PKG 内 param.json 权威判定（CategoryAuthoritative），
// 则不再被启发式覆盖，避免外接盘离线时把 DLC 误改回本体。
func (s *Scanner) ReclassifyCategories() {
	list, err := s.store.ListPackagesForRefine()
	if err != nil {
		log.Printf("[Scanner] 分类校正读取失败: %v", err)
		return
	}

	fixed := 0
	// 同一个目录往往有几十个包（本体 + DLC + 补丁），每个都 ReadDir 一次纯属浪费。
	// 按目录缓存 peers，一次目录读盘服务全部记录。
	peerCache := make(map[string]map[string]int64)
	for i := range list {
		p := list[i]

		want := p.Category
		if !p.CategoryAuthoritative {
			// 带上同目录的其它包重新判定：已有记录大多是在「平铺 DLC」支持下线前
			// 入库的，那时只有一个包的目录里看不出谁大谁小，于是 DLC 被记成本体。
			dir := filepath.Dir(p.FilePath)
			peers, ok := peerCache[dir]
			if !ok {
				peers = s.peersFor(p.FilePath)
				peerCache[dir] = peers
			}
			want = pkg.DetectCategoryInDir(p.FilePath, p.FileSize, p.TitleID, p.Title, p.ContentID, peers)
		}

		wantDisplay := p.DisplayName
		if wantDisplay == "" || pkg.NameLooksRaw(wantDisplay, p.ContentID) {
			wantDisplay = pkg.DisplayNameFor(p.Title, p.ContentID, want, false)
		}
		if wantDisplay == "" {
			wantDisplay = p.Title
		}

		if want != p.Category || wantDisplay != p.DisplayName {
			if err := s.store.UpdateMeta(p.ID, want, wantDisplay); err != nil {
				log.Printf("[Scanner] 分类校正写入失败 id=%d: %v", p.ID, err)
				continue
			}
			fixed++
		}
	}
	if fixed > 0 {
		log.Printf("[Scanner] 分类/名称校正完成：共修正 %d 条记录", fixed)
	}
}

// peersFor 收集某个文件同目录下全部 PKG 的文件名 → 字节数，
// 供「平铺 DLC」的体积关系判定使用。目录不可读时返回 nil。
func (s *Scanner) peersFor(filePath string) map[string]int64 {
	dir := filepath.Dir(filePath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	peers := make(map[string]int64, len(entries))
	for _, e := range entries {
		if e.IsDir() || ignoredFile(e.Name()) || strings.ToLower(filepath.Ext(e.Name())) != ".pkg" {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		peers[e.Name()] = info.Size()
	}
	return peers
}
