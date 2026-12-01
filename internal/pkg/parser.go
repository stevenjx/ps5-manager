package pkg

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	titleIDRegexp   = regexp.MustCompile(`(CUSA\d{5}|PPSA\d{5})`)
	contentIDRegexp = regexp.MustCompile(`[A-Z]{2}\d{4}-(CUSA\d{5}|PPSA\d{5})_\d{2}-[A-Z0-9]{16}`)
	// 版本号：优先匹配三段式 v1.6.38 / 01.018.000，其次才是 v2.0 这样的短写法。
	// 旧实现只有 `v?(\d+\.\d+)`，会把 1.6.38 截成 1.6、2.0.6 截成 2.0。
	versionRegexp   = regexp.MustCompile(`(?i)v?(\d{1,2}(?:\.\d{1,3}){1,2})`)
	versionSuffixRe = regexp.MustCompile(`(?i)\s*-\s*v?\d{1,2}(?:\.\d{1,3}){1,2}`)
	pngHeader       = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
)

// ============ 内容类型识别（游戏本体 / DLC 追加内容） ============
//
// PS4/PS5 的 PKG 本体与 DLC 的差异体现在 PARAM.SFO 的 CATEGORY 字段
// （本体为 gd/gde，DLC 为 ac/DG 且带 PARENT_TITLE_ID）。由于 PKG 条目通常
// 经过 deflate 压缩，直接读取 PARAM.SFO 成本较高，这里采用业内通用的
// 「路径目录 + 标题关键词 + ContentID 内容标签」多信号启发式判定，
// 三者任一命中即认定为 DLC，可覆盖 fpkg 合集常见的组织方式。

// dlcDirMarkers 目录名中出现的 DLC 标记（大小写不敏感）
var dlcDirMarkers = []string{"dlc", "追加内容", "追加包", "扩展包", "addon", "add-on"}

// dlcTitleMarkers 标题 / 文件名中出现的 DLC 标记
var dlcTitleMarkers = []string{
	"dlc", "追加内容", "追加包", "扩展包", "扩充包", "season pass", "expansion pack",
}

// dlcContentLabelMarkers ContentID 内容标签中的强 DLC 关键词（保守取词，避免误伤本体）
var dlcContentLabelMarkers = []string{
	"DLC", "EXPANSION", "ADDON", "ADD-ON", "SEASONPASS", "SEASON_PASS", "UPGRADE",
}

// patchFileMarkers 文件名中出现的补丁标记。
//
// 刻意带上前导分隔符（-patch / _patch / .patch / " patch"），避免把
// "Patch Quest" 这类游戏名误判成补丁。PS5/PS4 的补丁与本体共用 TitleID，
// 文件名是唯一可靠的离线线索（param.json 里的 CATEGORY=gp 才是权威值）。
var patchFileMarkers = []string{
	"-patch", "_patch", ".patch", " patch", "-update", "_update", "补丁", "升级档",
}

// patchContentLabelMarkers ContentID 内容标签中的补丁关键词
var patchContentLabelMarkers = []string{"-PATCH", "_PATCH", "-UPDATE", "_UPDATE"}

// DetectCategory 综合文件路径、标题与 ContentID 判定内容类型
// 返回 "game"（游戏本体）或 "dlc"（追加内容）
func DetectCategory(filePath, title, contentID string) string {
	// 1. 路径任一目录段包含 DLC 标记
	//    例如 .../DLC/xxx.pkg、.../全DLC 6个安装包/刺客信条 影DLC1.pkg
	lowerPath := strings.ToLower(filepath.ToSlash(filePath))
	for _, seg := range strings.Split(lowerPath, "/") {
		if seg == "" {
			continue
		}
		for _, m := range dlcDirMarkers {
			if strings.Contains(seg, m) {
				return "dlc"
			}
		}
	}

	// 2. 标题 / 文件名包含 DLC 标记（例如「刺客信条 影DLC1」）
	lowerTitle := strings.ToLower(title)
	for _, m := range dlcTitleMarkers {
		if strings.Contains(lowerTitle, m) {
			return "dlc"
		}
	}

	// 3. ContentID 内容标签包含强 DLC 关键词（例如 ...-DLCEXPANSION0001）
	upperLabel := strings.ToUpper(contentID)
	for _, m := range dlcContentLabelMarkers {
		if strings.Contains(upperLabel, m) {
			return "dlc"
		}
	}

	// 4. 补丁：文件名 / 标题带补丁标记，或 ContentID 标签含 PATCH / UPDATE。
	//    排在 DLC 之后——DLC 的判定更明确，先命中先返回。
	lowerName := strings.ToLower(filepath.Base(filePath))
	for _, m := range patchFileMarkers {
		if strings.Contains(lowerName, m) || strings.Contains(lowerTitle, m) {
			return "patch"
		}
	}
	for _, m := range patchContentLabelMarkers {
		if strings.Contains(upperLabel, m) {
			return "patch"
		}
	}

	return "game"
}

// DetectCategoryInDir 在「同目录其它 PKG」的参照下判定内容类型。
//
// 背景：DLC 与本体平铺在同一个文件夹（不建 DLC 子目录）时，仅靠路径与文件名
// 完全无法区分——文件名 HP0177-PPSA08680_00-GBRELINKCHARA001-A0100-V0100.pkg
// 里既没有 "dlc" 字样，也没有 DLC 目录。此时唯一可用的离线规律是：
//
//	同一个 TitleID 下，体积最大的那个包是本体，其余同 TitleID 的包是 DLC 或补丁。
//
// 这条规律在实测库上成立（本体 80GB vs DLC 700KB），且不依赖目录结构。
// peers 传入「同目录内所有 PKG 的 文件名 → 字节数」，由调用方一次性收集，
// 避免依赖 filepath.Walk 的遍历顺序。
//
// 若 peers 为空或不含同 TitleID 的其它包，退回 DetectCategory 的多信号启发式。
func DetectCategoryInDir(filePath string, size int64, titleID, title, contentID string, peers map[string]int64) string {
	// 1) 明确信号优先：DLC 目录 / 标题关键词 / ContentID 强关键词 / 补丁标记。
	//    这些命中时不需要看 peers，避免把「DLC 恰好比本体大」的极端情况判错。
	if c := DetectCategory(filePath, title, contentID); c != "game" {
		return c
	}
	if len(peers) == 0 || titleID == "" {
		return "game"
	}

	// 2) 找同 TitleID 的同伴，并定位「本体」（体积最大者）。
	baseName := filepath.Base(filePath)
	var maxSize int64 = -1
	sameTitle := 0
	for name, sz := range peers {
		if name == baseName {
			continue
		}
		if !strings.Contains(strings.ToUpper(name), strings.ToUpper(titleID)) {
			continue
		}
		sameTitle++
		if sz > maxSize {
			maxSize = sz
		}
	}
	if sameTitle == 0 {
		return "game" // 同目录没有第二个同 TitleID 的包 → 无从比较
	}

	// 3) 自己就是最大的 → 本体；否则是无标记的追加内容。
	//    加一条下限保护：比自己大的同伴必须显著更大（≥8 倍）才认定对方是本体，
	//    避免「本体 + 同尺寸补丁」被误判成两个包互相都不是本体。
	if size >= maxSize {
		return "game"
	}
	if maxSize >= size*8 {
		return "dlc"
	}
	return "game"
}

type PackageInfo struct {
	TitleID    string
	ContentID  string
	Title      string
	IsPS5      bool
	Platform   string
	Version    string
	Region     string
	Category   string
	FileSize   int64
	CoverImage []byte

	// HasRealTitle 名称来自 PKG 内 param.json（官方真实名称）
	HasRealTitle bool
	// CategoryFromParam 分类来自 param.json 的 applicationCategoryType
	CategoryFromParam bool
	// VersionFromParam 版本号来自 param.json 的 contentVersion（权威值）
	VersionFromParam bool
}

// pkgEntry PKG 内部 Entry Table 的一条记录
type pkgEntry struct {
	id       uint32
	nameOff  uint32
	dataOff  uint32
	dataSize uint32
}

// pkgReader PKG 容器已解析出的定位信息
type pkgReader struct {
	file       *os.File
	base       int64
	entries    []pkgEntry
	nameTable  []byte
	entryCount uint32
}

// openPKG 解析 PS4/PS5 PKG 头部与 Entry Table，返回可进一步读取内部条目的句柄。
// 调用方负责关闭返回的 file。
func openPKG(filePath string) (*pkgReader, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}

	header := make([]byte, 256)
	n, err := file.Read(header)
	if err != nil || n < 32 {
		file.Close()
		return nil, fmt.Errorf("header too short")
	}

	var base int64 = -1
	switch {
	case bytes.Equal(header[:4], []byte{0x7F, 'C', 'N', 'T'}): // PS4
		base = 0
	case bytes.Equal(header[:4], []byte{0x7F, 'F', 'I', 'H'}) && n >= 0x60: // PS5 FIH
		base = int64(binary.LittleEndian.Uint64(header[0x58:0x60]))
	case bytes.Equal(header[:4], []byte{0x7F, 'L', 'I', 'H'}) && n >= 0x38: // PS5 LIH
		base = int64(binary.LittleEndian.Uint64(header[0x30:0x38]))
	}
	if base < 0 {
		file.Close()
		return nil, fmt.Errorf("unknown pkg magic")
	}

	// 计算 CNT 头的真实偏移。见 cntOffset 的注释：一个常见的错误理解是把
	// FIH 0x58 处的值当成绝对偏移，其实它是从「偏移本身」开始算的差值。
	off, cerr := cntOffset(file, base)
	if cerr != nil {
		file.Close()
		return nil, cerr
	}

	chdr := make([]byte, 0x80)
	if _, err := file.ReadAt(chdr, off); err != nil {
		file.Close()
		return nil, err
	}
	if !bytes.Equal(chdr[:4], []byte{0x7F, 'C', 'N', 'T'}) {
		file.Close()
		return nil, fmt.Errorf("cnt header invalid")
	}

	entryCount := binary.BigEndian.Uint32(chdr[0x10:0x14])
	entryTableOff := binary.BigEndian.Uint32(chdr[0x18:0x1C])
	if entryCount == 0 || entryCount > 65536 || entryTableOff == 0 {
		file.Close()
		return nil, fmt.Errorf("invalid entry table")
	}

	rawEntries := make([]byte, entryCount*32)
	if _, err := file.ReadAt(rawEntries, off+int64(entryTableOff)); err != nil {
		file.Close()
		return nil, err
	}

	r := &pkgReader{file: file, base: off, entryCount: entryCount}
	for i := uint32(0); i < entryCount; i++ {
		e := rawEntries[i*32 : (i+1)*32]
		r.entries = append(r.entries, pkgEntry{
			id:       binary.BigEndian.Uint32(e[0:4]),
			nameOff:  binary.BigEndian.Uint32(e[4:8]),
			dataOff:  binary.BigEndian.Uint32(e[16:20]),
			dataSize: binary.BigEndian.Uint32(e[20:24]),
		})
	}

	// 读取 Name Table (id 0x200)
	for i := range r.entries {
		if r.entries[i].id == 0x200 {
			sz := r.entries[i].dataSize
			if sz > 0 && sz < 10*1024*1024 {
				nt := make([]byte, sz)
				if _, err := file.ReadAt(nt, off+int64(r.entries[i].dataOff)); err == nil {
					r.nameTable = nt
				}
			}
			break
		}
	}
	return r, nil
}

// cntOffset 把 PKG 头里的 offset 字段换算成 CNT 头的真实文件偏移。
//
// 实测有两种写法，必须都支持：
//  1. 绝对偏移——字段值本身就是 CNT 起点。Granblue Relink 主包 0x58 处是
//     0x1324f30000 = 82224283648，该位置恰好是 7f CNT。
//  2. 相对偏移——字段值需要加上字段自身的偏移（0x58 / 0x30）。部分打包器这么写。
//
// 因此不靠猜测，而是把候选偏移逐个用魔数验证：命中即返回。
// 这也是唯一可靠的做法——把任一种写死都会让另一半包读不出图标和 param.json。
func cntOffset(file *os.File, offField int64) (int64, error) {
	fi, err := file.Stat()
	if err != nil {
		return 0, err
	}
	size := fi.Size()

	candidates := []int64{
		offField,        // 绝对偏移（实测主流写法）
		offField + 0x58, // FIH 相对偏移
		offField + 0x30, // LIH 相对偏移
		offField + 0x60,
		offField - 0x58,
		offField - 0x30,
	}
	magic := make([]byte, 4)
	for _, cand := range candidates {
		if cand < 0 || cand+4 > size {
			continue
		}
		if _, err := file.ReadAt(magic, cand); err == nil && bytes.Equal(magic, []byte{0x7F, 'C', 'N', 'T'}) {
			return cand, nil
		}
	}

	// 兜底：在候选值附近 ±2MB 内按 512 字节步长找魔数（打包器可能写近似值）。
	// 只做有界探测，绝不顺序扫描整包——PS5 PKG 动辄几十 GB。
	for _, cand := range candidates[:1] {
		for delta := int64(-2 << 20); delta <= 2<<20; delta += 512 {
			p := cand + delta
			if p < 0 || p+4 > size {
				continue
			}
			if _, err := file.ReadAt(magic, p); err == nil && bytes.Equal(magic, []byte{0x7F, 'C', 'N', 'T'}) {
				return p, nil
			}
		}
	}
	return 0, fmt.Errorf("cnt header not found near 0x%x", offField)
}

func (r *pkgReader) close() {
	if r.file != nil {
		r.file.Close()
	}
}

// readEntry 读取指定 id 的条目数据；limit 为安全上限
func (r *pkgReader) readEntry(id uint32, limit uint32) []byte {
	for i := range r.entries {
		pe := &r.entries[i]
		if pe.id == id && pe.dataSize > 0 && pe.dataSize <= limit {
			buf := make([]byte, pe.dataSize)
			if _, err := r.file.ReadAt(buf, r.base+int64(pe.dataOff)); err != nil {
				return nil
			}
			return buf
		}
	}
	return nil
}

// entryName 返回条目在 Name Table 中的文件名
func (r *pkgReader) entryName(pe *pkgEntry) string {
	if int(pe.nameOff) >= len(r.nameTable) {
		return ""
	}
	end := bytes.IndexByte(r.nameTable[pe.nameOff:], 0)
	if end < 0 {
		return string(r.nameTable[pe.nameOff:])
	}
	return string(r.nameTable[pe.nameOff : pe.nameOff+uint32(end)])
}

// findByName 按 Name Table 中的文件名查找条目
func (r *pkgReader) findByName(name string) *pkgEntry {
	if len(r.nameTable) == 0 {
		return nil
	}
	for i := range r.entries {
		if strings.EqualFold(r.entryName(&r.entries[i]), name) {
			return &r.entries[i]
		}
	}
	return nil
}

// readFile 读取任意条目的数据（用于按名查找的文件）
func (r *pkgReader) readFile(pe *pkgEntry, limit uint32) []byte {
	if pe == nil || pe.dataSize == 0 || pe.dataSize > limit {
		return nil
	}
	buf := make([]byte, pe.dataSize)
	if _, err := r.file.ReadAt(buf, r.base+int64(pe.dataOff)); err != nil {
		return nil
	}
	return buf
}

// paramJSON PS5 param.json 中我们关心的字段
type paramJSON struct {
	TitleID   string `json:"titleId"`
	ContentID string `json:"contentId"`
	// ContentVersion 是权威版本号，形如 "02.000.006"（major.minor.patch，每段补零到三位）。
	// 文件名里的 "v2.0.6" 只是发布方的写法，两者等价但后者经常被截断，
	// 因此优先用这里的值——这是「版本号显示不全」的根治点。
	ContentVersion string `json:"contentVersion"`
	// ContentType 用指针以区分「字段存在且为 0」（游戏本体）
	// 与「字段缺失」（追加内容 DLC）——这是 PS5 最可靠的分类依据。
	// 已对 34 个真实 PKG 验证：本体一律存在且为 0，DLC 一律缺失。
	ContentType *int `json:"applicationCategoryType"`
	Localized   struct {
		DefaultLanguage string `json:"defaultLanguage"`
		ZhHans          struct {
			TitleName string `json:"titleName"`
		} `json:"zh-Hans"`
		ZhHant struct {
			TitleName string `json:"titleName"`
		} `json:"zh-Hant"`
		EnUS struct {
			TitleName string `json:"titleName"`
		} `json:"en-US"`
		JaJP struct {
			TitleName string `json:"titleName"`
		} `json:"ja-JP"`
	} `json:"localizedParameters"`
}

// ReadParamJSON 从 PS5 PKG 内提取 param.json 并解析关键字段。
// PS5 已用 param.json 取代 PS4 的 PARAM.SFO，titleName 为官方真实名称。
func ReadParamJSON(filePath string) (*paramJSON, bool) {
	r, err := openPKG(filePath)
	if err != nil {
		return nil, false
	}
	defer r.close()

	// param.json 条目 id = 0x2000
	raw := r.readEntry(0x2000, 2*1024*1024)
	if raw == nil {
		// 兜底：按文件名查找
		raw = r.readFile(r.findByName("param.json"), 2*1024*1024)
	}
	if raw == nil {
		return nil, false
	}

	var pj paramJSON
	if err := json.Unmarshal(raw, &pj); err != nil {
		return nil, false
	}
	return &pj, true
}

// ExtractIconFromPKG 参考 pkg-viewer 解析 PS4 与 PS5 PKG 内部 Entry Table 提取 icon0.png
func ExtractIconFromPKG(filePath string) []byte {
	r, err := openPKG(filePath)
	if err != nil {
		return nil
	}
	defer r.close()

	// 优先 id 0x1200（icon0.png 规范位置）
	var iconEntry *pkgEntry
	for i := range r.entries {
		if r.entries[i].id == 0x1200 {
			iconEntry = &r.entries[i]
			break
		}
	}
	// 其次按文件名 icon0.png
	if iconEntry == nil {
		iconEntry = r.findByName("icon0.png")
	}
	// 兜底：pic0.png / pic1.png
	if iconEntry == nil {
		for _, id := range []uint32{0x1220, 0x1240} {
			for i := range r.entries {
				if r.entries[i].id == id {
					iconEntry = &r.entries[i]
					break
				}
			}
			if iconEntry != nil {
				break
			}
		}
	}
	if iconEntry == nil {
		if pe := r.findByName("pic0.png"); pe != nil {
			iconEntry = pe
		} else if pe := r.findByName("pic1.png"); pe != nil {
			iconEntry = pe
		}
	}

	imgBuf := r.readFile(iconEntry, 20*1024*1024)
	if imgBuf == nil {
		return nil
	}
	if bytes.HasPrefix(imgBuf, pngHeader) {
		return imgBuf
	}
	return nil
}

// ParseFilenameOnly 只按文件名构造 PackageInfo，不打开文件内容。
//
// 用于「已经读过 PKG」的记录：版本号、TitleID、平台、地区都能从文件名拿到，
// 省掉一次几十 GB 大包的尾部寻道。包内的真实名称与权威 contentVersion
// 仍由 Parse 提供，两者在 scanner 里按需组合。
func ParseFilenameOnly(filePath string) (*PackageInfo, error) {
	info, err := parseFilenameMeta(filePath)
	if err != nil {
		return nil, err
	}
	// 文件名能提供的分类线索仍然有效（DLC / patch 目录结构）
	info.Category = DetectCategory(filePath, info.Title, info.ContentID)
	return info, nil
}

// ParseFilenameOnlyInDir 同 ParseFilenameOnly，但当目录里有「同 TitleID 的多个包」时，
// 用体积关系判定本体 / DLC。peers 由调用方按目录一次性收集（文件名 → 字节数）。
func ParseFilenameOnlyInDir(filePath string, peers map[string]int64) (*PackageInfo, error) {
	info, err := parseFilenameMeta(filePath)
	if err != nil {
		return nil, err
	}
	info.Category = DetectCategoryInDir(filePath, info.FileSize, info.TitleID, info.Title, info.ContentID, peers)
	return info, nil
}

// parseFilenameMeta 只从文件名 + stat 构造 PackageInfo，不做分类判定。
func parseFilenameMeta(filePath string) (*PackageInfo, error) {
	info := &PackageInfo{
		Version:  "v1.0.0",
		Category: "game",
	}
	parseFromFilename(filepath.Base(filePath), info)
	if fi, err := os.Stat(filePath); err == nil {
		info.FileSize = fi.Size()
	} else {
		return nil, err
	}
	return info, nil
}

func Parse(filePath string) (*PackageInfo, error) {
	return ParseInDir(filePath, nil)
}

// ParseInDir 同 Parse，但允许传入「同目录里其它 PKG 的文件名 → 字节数」。
// peers 非空且同 TitleID 存在多个包时，用体积关系判定本体 / DLC，
// 解决「DLC 与本体平铺在同一目录、文件名里没有 dlc 字样」的漏判。
func ParseInDir(filePath string, peers map[string]int64) (*PackageInfo, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("打开文件失败: %w", err)
	}
	defer file.Close()

	fi, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("获取文件状态失败: %w", err)
	}

	info := &PackageInfo{
		FileSize: fi.Size(),
		Version:  "v1.0.0",
		Category: "game",
	}

	parseFromFilename(filepath.Base(filePath), info)

	// 参考 pkg-viewer：精准解析 PS4 (\x7fCNT)、PS5 (\x7fFIH) 与 Backport (\x7fLIH) 容器
	header := make([]byte, 256)
	if n, err := file.Read(header); err == nil && n >= 32 {
		var base int64 = -1
		switch {
		case bytes.Equal(header[:4], []byte{0x7F, 'C', 'N', 'T'}): // PS4
			base = 0
		case bytes.Equal(header[:4], []byte{0x7F, 'F', 'I', 'H'}) && n >= 0x60: // PS5 FIH
			base = int64(binary.LittleEndian.Uint64(header[0x58:0x60]))
		case bytes.Equal(header[:4], []byte{0x7F, 'L', 'I', 'H'}) && n >= 0x38: // PS5 LIH
			base = int64(binary.LittleEndian.Uint64(header[0x30:0x38]))
		}

		if base >= 0 {
			// 与 openPKG 共用同一套偏移换算，避免两处各自猜错
			off := base
			if !bytes.Equal(header[:4], []byte{0x7F, 'C', 'N', 'T'}) {
				if o, cerr := cntOffset(file, base); cerr == nil {
					off = o
				}
			}
			chdr := make([]byte, 0x80)
			if _, err := file.ReadAt(chdr, off); err == nil && bytes.Equal(chdr[:4], []byte{0x7F, 'C', 'N', 'T'}) {
				cidRaw := strings.TrimRight(string(chdr[0x40:0x40+48]), "\x00")
				if match := contentIDRegexp.FindString(cidRaw); match != "" {
					info.ContentID = match
				}
			}
		}
	}

	if info.TitleID == "" && info.ContentID != "" {
		if match := titleIDRegexp.FindString(info.ContentID); match != "" {
			info.TitleID = match
		}
	}

	if info.TitleID != "" {
		if strings.HasPrefix(info.TitleID, "PPSA") {
			info.IsPS5 = true
			info.Platform = "PS5"
		} else if strings.HasPrefix(info.TitleID, "CUSA") {
			info.IsPS5 = false
			info.Platform = "PS4"
		}
	}

	// 优先依据官方 ContentID 前缀精确匹配地区
	if len(info.ContentID) >= 2 {
		switch strings.ToUpper(info.ContentID[:2]) {
		case "HP":
			info.Region = "港版"
		case "JP":
			info.Region = "日版"
		case "UP":
			info.Region = "美版"
		case "EP":
			info.Region = "欧版"
		case "KP":
			info.Region = "韩版"
		}
	}

	// 本地提取：直接提取 fpkg 内置的 icon0.png
	info.CoverImage = ExtractIconFromPKG(filePath)

	// 分类判定：优先信任 PKG 内 param.json 的权威字段
	//   - applicationCategoryType 存在(=0) → 游戏本体
	//   - applicationCategoryType 缺失     → 追加内容 DLC（PS5 实测规律）
	// 该规律已对 34 个真实 PKG 全量验证（本体 6/6 存在，DLC 28/28 缺失），
	// 可稳定识别「本体 + DLC 一起打包」的整合版中的 DLC，而不依赖文件名/目录名。
	if pj, ok := ReadParamJSON(filePath); ok {
		if name := pickLocalizedTitle(pj); name != "" {
			info.Title = name
			info.HasRealTitle = true
		}
		if info.ContentID == "" && pj.ContentID != "" {
			info.ContentID = strings.TrimSpace(pj.ContentID)
		}
		if info.TitleID == "" && pj.TitleID != "" {
			info.TitleID = strings.TrimSpace(pj.TitleID)
		}
		// 权威版本号覆盖文件名推测值
		if v := normalizeContentVersion(pj.ContentVersion); v != "" {
			info.Version = v
			info.VersionFromParam = true
		}

		switch {
		case pj.ContentType == nil:
			// 缺失分类字段 → DLC（附加安全网：内容标签若为 APPLICATION 则仍按本体处理）
			if !strings.Contains(strings.ToUpper(pj.ContentID), "APPLICATION") {
				info.Category = "dlc"
				info.CategoryFromParam = true
			} else {
				info.Category = "game"
				info.CategoryFromParam = true
			}
		case *pj.ContentType != 0:
			// 显式给出非 0 类别 → 追加内容
			info.Category = "dlc"
			info.CategoryFromParam = true
		default:
			// 显式为 0 → 游戏本体
			info.Category = "game"
			info.CategoryFromParam = true
		}
	}

	// param.json 不可用时，回退到多信号启发式（有 peers 时叠加体积关系判定）
	if !info.CategoryFromParam {
		info.Category = DetectCategoryInDir(filePath, info.FileSize, info.TitleID, info.Title, info.ContentID, peers)
	}

	return info, nil
}

// pickLocalizedTitle 从 param.json 的本地化名称中按优先级挑选。
// 优先遵循内容自身的 defaultLanguage，其次按 繁中 → 简中 → 英文 → 日文 回退，
// 以免把英文游戏名强行替换为其它语言译名。
func pickLocalizedTitle(pj *paramJSON) string {
	defaultLang := strings.ToLower(strings.TrimSpace(pj.Localized.DefaultLanguage))
	switch {
	case defaultLang == "zh-hant" || defaultLang == "zh-tw" || defaultLang == "zh-hk":
		if s := strings.TrimSpace(pj.Localized.ZhHant.TitleName); s != "" {
			return s
		}
	case defaultLang == "zh-hans" || defaultLang == "zh-cn":
		if s := strings.TrimSpace(pj.Localized.ZhHans.TitleName); s != "" {
			return s
		}
	case defaultLang == "ja-jp":
		if s := strings.TrimSpace(pj.Localized.JaJP.TitleName); s != "" {
			return s
		}
	case defaultLang == "en-us" || defaultLang == "en-gb":
		if s := strings.TrimSpace(pj.Localized.EnUS.TitleName); s != "" {
			return s
		}
	}
	// 回退链
	for _, c := range []string{
		pj.Localized.ZhHant.TitleName,
		pj.Localized.ZhHans.TitleName,
		pj.Localized.EnUS.TitleName,
		pj.Localized.JaJP.TitleName,
	} {
		if strings.TrimSpace(c) != "" {
			return strings.TrimSpace(c)
		}
	}
	return ""
}

// NameLooksRaw 判断展示名是否为「原始未处理」形态（含 TitleID / 版本噪声 / 全大写内容标签），
// 只有这类名称才需要走 BeautifyDLCName 美化，避免把已经是友好名的记录改坏。
func NameLooksRaw(name, contentID string) bool {
	if strings.TrimSpace(name) == "" {
		return true
	}
	upper := strings.ToUpper(name)
	if titleIDRegexp.MatchString(name) {
		return true
	}
	if strings.Contains(upper, "_00-") || strings.Contains(upper, "PPSA") || strings.Contains(upper, "CUSA") {
		return true
	}
	if regexp.MustCompile(`-A\d{4}-V\d{4}`).MatchString(upper) {
		return true
	}
	// 去掉扩展名后若整体为「大写字母+数字」的长串，视为原始标签
	base := strings.TrimSuffix(name, filepath.Ext(name))
	base = strings.ReplaceAll(base, " ", "")
	if base != "" && regexp.MustCompile(`^[A-Z0-9_-]+$`).MatchString(strings.ToUpper(base)) && len(base) >= 12 {
		return true
	}
	_ = contentID
	return false
}

// DisplayNameFor 计算展示名：
//   - 游戏本体 或 已获得官方真实名称（param.json）：直接使用 title
//   - DLC 且 title 为原始标签形态：美化为较友好的名称
func DisplayNameFor(title, contentID, category string, hasRealTitle bool) string {
	title = strings.TrimSpace(title)
	if category != "dlc" || hasRealTitle {
		return title
	}
	if NameLooksRaw(title, contentID) {
		return BeautifyDLCName(title, contentID)
	}
	return title
}

// BeautifyDLCName 把 DLC 的原始内容标签 / 文件名美化为较友好的展示名。
// 仅当无法从 PKG 内 param.json 拿到真实名称、且名称确实为原始标签时使用。
func BeautifyDLCName(raw, contentID string) string {
	name := strings.TrimSpace(raw)
	name = strings.TrimSuffix(name, filepath.Ext(name))
	// 去掉常见来源站后缀
	for _, suffix := range []string{"[GKinto.com]", "[gkm]", "GKinto.com"} {
		name = strings.ReplaceAll(name, suffix, "")
	}
	name = strings.TrimSpace(name)

	// 提取 ContentID 的内容标签（形如 XX0000-PPSA00000_00-LABEL）
	label := ""
	if idx := strings.Index(contentID, "_00-"); idx >= 0 {
		label = contentID[idx+4:]
	} else if idx := strings.Index(contentID, "_"); idx >= 0 {
		label = contentID[idx+1:]
	}
	label = strings.Trim(label, "-")

	// 优先使用内容标签（比长文件名更像名称）
	base := name
	if label != "" && strings.Contains(name, "-") {
		base = label
	} else if label != "" && len(name) >= 20 {
		base = label
	}

	// 去掉末尾的版本/序号噪声，如 -A0100-V0100
	if re := regexp.MustCompile(`-A\d{4}-V\d{4}.*$`); re.MatchString(base) {
		base = re.ReplaceAllString(base, "")
	}
	base = beautifyLabel(base)
	base = strings.TrimSpace(base)
	if base == "" {
		base = name
	}
	if base == "" {
		base = "DLC 追加内容"
	}
	return base
}

// beautifyLabel 在驼峰/连续大写里插入空格，并保留编号，生成较友好的名称
func beautifyLabel(s string) string {
	if s == "" {
		return s
	}
	// 去掉常见前缀标签
	for _, p := range []string{"DLC", "EXPANSION", "ADDON"} {
		if strings.HasPrefix(strings.ToUpper(s), p) {
			s = s[len(p):]
			break
		}
	}
	s = strings.TrimLeft(s, "_- ")
	// 在「字母->数字」边界插入空格，如 CHARA001 -> CHARA 001
	s = regexp.MustCompile(`([A-Za-z])(\d)`).ReplaceAllString(s, "$1 $2")
	// 连续大写单词之间插空格
	s = regexp.MustCompile(`([A-Z]{2,})([A-Z][a-z])`).ReplaceAllString(s, "$1 $2")
	// 在「非字母数字」处转换为空格
	s = regexp.MustCompile(`[_-]+`).ReplaceAllString(s, " ")
	s = strings.Join(strings.Fields(s), " ")
	return strings.TrimSpace(s)
}

func parseFromFilename(filename string, info *PackageInfo) {
	cleanName := strings.TrimSuffix(filename, filepath.Ext(filename))

	if match := titleIDRegexp.FindString(cleanName); match != "" {
		info.TitleID = match
		if strings.HasPrefix(match, "PPSA") {
			info.IsPS5 = true
			info.Platform = "PS5"
		} else {
			info.IsPS5 = false
			info.Platform = "PS4"
		}
	}

	if match := contentIDRegexp.FindString(cleanName); match != "" {
		info.ContentID = match
	}

	// 版本号先剥掉 TitleID（PPSA08680 里的 08680 不是版本），再从剩余部分里找。
	nameForVersion := titleIDRegexp.ReplaceAllString(cleanName, " ")
	if match := versionRegexp.FindString(nameForVersion); match != "" {
		info.Version = normalizeVersion(match)
	}

	lower := strings.ToLower(cleanName)
	switch {
	case strings.Contains(lower, "港") || strings.Contains(lower, "asia") || strings.Contains(lower, "cht"):
		info.Region = "港版"
	case strings.Contains(lower, "日") || strings.Contains(lower, "jp"):
		info.Region = "日版"
	case strings.Contains(lower, "美") || strings.Contains(lower, "us"):
		info.Region = "美版"
	case strings.Contains(lower, "欧") || strings.Contains(lower, "eu"):
		info.Region = "欧版"
	default:
		info.Region = "全球"
	}

	parts := strings.Split(cleanName, " - ")
	if len(parts) > 0 && strings.TrimSpace(parts[0]) != "" {
		// 标题里可能还挂着版本尾巴，如 "Gran Turismo® 7 - v1.710.0" 的第一段是干净的，
		// 但 "007 First Light - v1.18.0" 这种整体被 Split 后同样只剩首段。
		title := strings.TrimSpace(parts[0])
		title = versionSuffixRe.ReplaceAllString(title, "")
		if strings.TrimSpace(title) != "" {
			info.Title = strings.TrimSpace(title)
		} else {
			info.Title = cleanName
		}
	} else {
		name := titleIDRegexp.ReplaceAllString(cleanName, "")
		name = versionRegexp.ReplaceAllString(name, "")
		name = strings.ReplaceAll(name, "-", "")
		name = strings.TrimSpace(name)
		if name != "" {
			info.Title = name
		} else if info.TitleID != "" {
			info.Title = info.TitleID
		} else {
			info.Title = cleanName
		}
	}
}

// normalizeVersion 把 "2.0.6" / "v2.0.6" / "01.018.000" 统一成带 v 前缀的形态。
//
// 只做前缀归一，不补零也不截断：展示层负责把 "02.000.006" 渲染得好看些，
// 但数据库里保留原始精度——否则又要重演「2.0.6 被截成 2.0」的老问题。
func normalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	if v == "" {
		return ""
	}
	return "v" + v
}

// normalizeContentVersion 把 param.json 的 contentVersion（"02.000.006"）转成展示版本。
//
// 规则：逐段去掉无意义的补零，但**段数原样保留**，不因为末段是 0 就折叠。
// "02.000.006" → "2.0.6"、"01.040.020" → "1.40.20"、"05.005.000" → "5.5.0"。
//
// 为什么不能折叠：PS5 的 contentVersion 是三段制，末段 0 是原本就有的值而非补位。
// 早前为了去掉 "1.18.0" 这种冗余把末段 0 折掉，结果 "05.005.000" 显示成 v5.5，
// 与 PKGviewer / 文件名里的 05.005.000 对不上，而且 "01.000.000" 的初版会被
// 折叠成 "1.0"，再与文件名解析出的 "1.0.0" 互相打架。
func normalizeContentVersion(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	segs := strings.Split(v, ".")
	out := make([]string, 0, len(segs))
	for _, s := range segs {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		// 去掉前导 0，但保留单个 "0"
		trimmed := strings.TrimLeft(s, "0")
		if trimmed == "" {
			trimmed = "0"
		}
		out = append(out, trimmed)
	}
	if len(out) == 0 {
		return ""
	}
	return "v" + strings.Join(out, ".")
}

// FetchOnlineCoverByGameID 从 PlayStation Store 官方商品页抓取「竖版」官方封面
//
// 背景：PS Store 的封面图存在多种规格，横竖不一（实测同一商品页内）：
//   - PORTRAIT_BANNER    1440x2160（2:3）竖版 key art  ← 官方竖版封面，首选
//   - MASTER             1024x1024 方形
//   - GAMEHUB_COVER_ART  3840x2160 横版
//   - SIXTEEN_BY_NINE_*  3840x2160 横版
//   - FOUR_BY_THREE_*    2880x2160 横版
//
// 因此这里只接受「竖版」图片作为封面，坚决不返回横版图，避免卡片出现横向照片。
// titleID 仅作保留参数（官方抓取依赖 ContentID 定位商品页）。
func FetchOnlineCoverByGameID(titleID, contentID string) []byte {
	_ = titleID
	if contentID == "" || !strings.Contains(contentID, "-") {
		return nil
	}

	client := &http.Client{
		Timeout: 12 * time.Second,
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment, // 兼容本地/容器代理环境变量
		},
	}

	if img := fetchFromPlayStationStore(client, contentID); len(img) > 1024 {
		return img
	}
	return nil
}

// fetchFromPlayStationStore 访问索尼 Store 官方商品页，抓取「竖版」官方封面
//
// PS Store 商品页内嵌 JSON 中包含多种图片角色（role），规格各不相同：
//   - PORTRAIT_BANNER    1440x2160（2:3）竖版 —— 官方竖版 key art，首选
//   - MASTER             1024x1024 方形
//   - GAMEHUB_COVER_ART  3840x2160 横版
//   - FOUR_BY_THREE_*    2880x2160 横版
//   - SIXTEEN_BY_NINE_*  3840x2160 横版
//   - EDITION_KEY_ART    3840x2160 横版
//
// 因此不能盲目取第一个匹配项，而应优先取 PORTRAIT_BANNER，并在下载后
// 用图片头校验真实分辨率，只有「竖版」（height > width）才返回。
func fetchFromPlayStationStore(client *http.Client, contentID string) []byte {
	// 严格对齐 pkg-viewer 的 _STORE_LOCALE 映射
	loc := "en-us"
	prefix := strings.ToUpper(strings.Split(contentID, "-")[0])
	if len(prefix) >= 2 {
		switch prefix[:2] {
		case "EP":
			loc = "en-gb"
		case "JP":
			loc = "ja-jp"
		case "HP":
			loc = "en-hk"
		case "UP":
			loc = "en-us"
		}
	}

	productURL := fmt.Sprintf("https://store.playstation.com/%s/product/%s", loc, contentID)
	req, err := http.NewRequest("GET", productURL, nil)
	if err != nil {
		return nil
	}

	// 注入完整浏览器 Header 绕过反爬过滤
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		return nil
	}
	htmlBytes, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || len(htmlBytes) == 0 {
		return nil
	}

	// 收集候选图片 URL：优先 PORTRAIT_BANNER（官方竖版 key art），
	// 其次扫描页面其余图片角色作为兜底（排除 SCREENSHOT / PREVIEW，它们通常是 16:9 横版截图）。
	// 页面内同一 role 可能因多个 edition 重复出现，全部收集以便逐个回退。
	var candidates []string
	seen := make(map[string]bool)
	addMatches := func(role string) {
		re := regexp.MustCompile(`"role":"` + role + `"[^}]{0,400}?"url":"(https://[^"]+)"`)
		for _, m := range re.FindAllSubmatch(htmlBytes, -1) {
			u := string(m[1])
			if !seen[u] {
				seen[u] = true
				candidates = append(candidates, u)
			}
		}
	}
	// 第一优先级：官方竖版 key art
	addMatches("PORTRAIT_BANNER")
	// 第二优先级：其它非截图类图片角色（仍会经 isPortraitImage 校验，只留竖版）
	for _, role := range []string{
		"EDITION_KEY_ART", "GAMEHUB_COVER_ART", "FOUR_BY_THREE_BANNER",
		"MASTER", "SIXTEEN_BY_NINE_BANNER", "BACKGROUND",
	} {
		addMatches(role)
	}

	// 依次下载并校验：必须是竖版图片才采用
	for _, u := range candidates {
		if data := downloadImage(client, u); len(data) > 1024 && isPortraitImage(data) {
			return data
		}
	}

	return nil
}

// isPortraitImage 通过图片文件头解析分辨率，判断是否为竖版（高 > 宽）。
// 仅支持 PNG / JPEG / WEBP，无法解析时返回 false（宁缺毋滥，避免返回横版）。
func isPortraitImage(data []byte) bool {
	w, h := imageDimensions(data)
	return w > 0 && h > 0 && h > w
}

// imageDimensions 解析 PNG / JPEG / WEBP 的宽高
func imageDimensions(data []byte) (int, int) {
	// PNG: IHDR 位于偏移 16..24
	if len(data) >= 24 && data[0] == 0x89 && data[1] == 'P' && data[2] == 'N' && data[3] == 'G' {
		w := int(binary.BigEndian.Uint32(data[16:20]))
		h := int(binary.BigEndian.Uint32(data[20:24]))
		return w, h
	}
	// JPEG: 遍历段查找 SOF0/1/2/3
	if len(data) >= 4 && data[0] == 0xFF && data[1] == 0xD8 {
		i := 2
		for i+9 < len(data) {
			if data[i] != 0xFF {
				i++
				continue
			}
			marker := data[i+1]
			switch {
			case marker == 0xC0 || marker == 0xC1 || marker == 0xC2 || marker == 0xC3:
				h := int(binary.BigEndian.Uint16(data[i+5 : i+7]))
				w := int(binary.BigEndian.Uint16(data[i+7 : i+9]))
				return w, h
			case marker == 0xD8 || marker == 0xD9 || (marker >= 0xD0 && marker <= 0xD7):
				i += 2
			default:
				segLen := int(binary.BigEndian.Uint16(data[i+2 : i+4]))
				if segLen < 2 {
					return 0, 0
				}
				i += 2 + segLen
			}
		}
	}
	// WEBP: RIFF....WEBP + VP8/VP8L/VP8X
	if len(data) >= 30 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		switch string(data[12:16]) {
		case "VP8X":
			w := 1 + (int(data[24]) | int(data[25])<<8 | int(data[26])<<16)
			h := 1 + (int(data[27]) | int(data[28])<<8 | int(data[29])<<16)
			return w, h
		case "VP8 ":
			if len(data) >= 30 {
				w := (int(data[26]) | int(data[27])<<8) & 0x3FFF
				h := (int(data[28]) | int(data[29])<<8) & 0x3FFF
				return w, h
			}
		case "VP8L":
			if len(data) >= 25 {
				b := uint32(data[21]) | uint32(data[22])<<8 | uint32(data[23])<<16 | uint32(data[24])<<24
				w := int(b&0x3FFF) + 1
				h := int((b>>14)&0x3FFF) + 1
				return w, h
			}
		}
	}
	return 0, 0
}

func downloadImage(client *http.Client, imgURL string) []byte {
	req, err := http.NewRequest("GET", imgURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		return nil
	}
	data, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err == nil && len(data) > 1024 {
		return data
	}
	return nil
}
