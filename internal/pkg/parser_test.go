package pkg

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestDetectCategoryPatch(t *testing.T) {
	cases := []struct {
		name      string
		filePath  string
		title     string
		contentID string
		want      string
	}{
		{
			name:     "文件名 -patch 后缀",
			filePath: "/games/UP0001-CUSA00001_00-ABC-patch.pkg",
			title:    "Some Game",
			want:     "patch",
		},
		{
			name:     "文件名带 update",
			filePath: "/games/CUSA00001_update.pkg",
			title:    "Some Game",
			want:     "patch",
		},
		{
			name:     "中文补丁标记",
			filePath: "/games/游戏名 补丁.pkg",
			title:    "游戏名",
			want:     "patch",
		},
		{
			name:      "ContentID 标签含 PATCH",
			filePath:  "/games/whatever.pkg",
			title:     "Some Game",
			contentID: "UP0001-CUSA00001_00-PATCH0000000001",
			want:      "patch",
		},
		{
			// 关键回归用例：游戏名里带 Patch 不应被误判
			name:     "游戏名含 Patch 但不是补丁",
			filePath: "/games/Patch Quest.pkg",
			title:    "Patch Quest",
			want:     "game",
		},
		{
			name:     "本体普通文件",
			filePath: "/games/UP0001-CUSA00001_00-ABCDEFGHIJKLMNOP.pkg",
			title:    "Some Game",
			want:     "game",
		},
		{
			// DLC 判定优先于补丁
			name:     "DLC 优先",
			filePath: "/games/Some Game DLC1-patch.pkg",
			title:    "Some Game DLC1",
			want:     "dlc",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := DetectCategory(c.filePath, c.title, c.contentID); got != c.want {
				t.Errorf("DetectCategory(%q, %q, %q) = %q, 期望 %q",
					c.filePath, c.title, c.contentID, got, c.want)
			}
		})
	}
}

// TestDetectCategoryInDir 覆盖「DLC 与本体平铺在同一目录」的识别。
//
// 真实样本（线上 NAS）：
//
//	Granblue Fantasy Relink - PPSA08680 - v2.0.6.pkg            82.5 GB  本体
//	HP0177-PPSA08680_00-GBRELINKCHARA001-A0100-V0100.pkg        0.7 MB   DLC
//
// 两者的文件名里都没有 "dlc"，目录里也没有 DLC 子文件夹，
// 旧逻辑会把 DLC 也判成本体，界面上就看不到 DLC 了。
func TestDetectCategoryInDir(t *testing.T) {
	const (
		baseName = "Granblue Fantasy Relink - PPSA08680 - v2.0.6.pkg"
		dlcName  = "HP0177-PPSA08680_00-GBRELINKCHARA001-A0100-V0100.pkg"
	)
	peers := map[string]int64{
		baseName: 82460688870,
		dlcName:  729738,
	}

	cases := []struct {
		name      string
		file      string
		size      int64
		titleID   string
		title     string
		contentID string
		peers     map[string]int64
		want      string
	}{
		{
			name:    "平铺：最大的包是本体",
			file:    "/games/GB/" + baseName,
			size:    82460688870,
			titleID: "PPSA08680",
			title:   "Granblue Fantasy Relink",
			peers:   peers,
			want:    "game",
		},
		{
			name:      "平铺：同 TitleID 的小包是 DLC",
			file:      "/games/GB/" + dlcName,
			size:      729738,
			titleID:   "PPSA08680",
			title:     "Granblue Fantasy Relink",
			contentID: "HP0177-PPSA08680_00-GBRELINKCHARA001",
			peers:     peers,
			want:      "dlc",
		},
		{
			name:    "目录里只有一个包时不臆测，仍算本体",
			file:    "/games/GB/" + dlcName,
			size:    729738,
			titleID: "PPSA08680",
			title:   "Granblue Fantasy Relink",
			peers:   map[string]int64{dlcName: 729738},
			want:    "game",
		},
		{
			name:    "peers 为 nil 时退回旧行为",
			file:    "/games/GB/" + dlcName,
			size:    729738,
			titleID: "PPSA08680",
			title:   "Granblue Fantasy Relink",
			peers:   nil,
			want:    "game",
		},
		{
			// 明确信号优先：即使体积不比本体小很多，DLC 目录标记也必须生效
			name:    "DLC 目录标记优先于体积关系",
			file:    "/games/GB/DLC/" + baseName,
			size:    82460688870,
			titleID: "PPSA08680",
			title:   "Granblue Fantasy Relink",
			peers:   peers,
			want:    "dlc",
		},
		{
			// 本体 + 同尺寸补丁：差得不够多就不猜，避免把补丁判成 DLC 之外的怪值
			name:    "体积接近时不判 DLC",
			file:    "/games/GB/other-PPSA08680.pkg",
			size:    80000000000,
			titleID: "PPSA08680",
			title:   "Granblue Fantasy Relink",
			peers: map[string]int64{
				"other-PPSA08680.pkg": 80000000000,
				baseName:              82460688870,
			},
			want: "game",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := DetectCategoryInDir(c.file, c.size, c.titleID, c.title, c.contentID, c.peers)
			if got != c.want {
				t.Errorf("DetectCategoryInDir(%q) = %q, 期望 %q", c.file, got, c.want)
			}
		})
	}
}

// TestNormalizeVersion 覆盖「版本号被截断」的回归用例。// 旧的正则 `v?(\d+\.\d+)` 会把 1.6.38 截成 1.6、2.0.6 截成 2.0。
func TestNormalizeVersion(t *testing.T) {
	cases := map[string]string{
		"v2.0.6":     "v2.0.6",
		"2.0.6":      "v2.0.6",
		"v1.6.38":    "v1.6.38",
		"01.018.000": "v01.018.000",
		"":           "",
	}
	for in, want := range cases {
		if got := normalizeVersion(in); got != want {
			t.Errorf("normalizeVersion(%q) = %q, 期望 %q", in, got, want)
		}
	}
}

// TestNormalizeContentVersion 校验 param.json 里 contentVersion 的展示化规则。
//
// 段数必须原样保留：末段 0 是 PS5 三段版本号里真实存在的一段，
// 折叠掉会和 PKGviewer／文件名对不上（曾把 05.005.000 显示成 v5.5）。
func TestNormalizeContentVersion(t *testing.T) {
	cases := map[string]string{
		"02.000.006": "v2.0.6",  // Granblue Fantasy Relink 2.0.6
		"01.000.000": "v1.0.0",  // 首发版，三段完整
		"01.018.000": "v1.18.0", // 007 First Light
		"01.006.038": "v1.6.38", // AC Black Flag
		"05.005.000": "v5.5.0",  // God of War Ragnarök
		"01.040.020": "v1.40.20",
		"":           "",
	}
	for in, want := range cases {
		if got := normalizeContentVersion(in); got != want {
			t.Errorf("normalizeContentVersion(%q) = %q, 期望 %q", in, got, want)
		}
	}
}

// TestParseFromFilenameVersion 文件名里的版本号要被完整保留，且不能被 TitleID 干扰。
func TestParseFromFilenameVersion(t *testing.T) {
	cases := []struct {
		filename string
		wantVer  string
		wantName string
	}{
		{"Granblue Fantasy Relink - PPSA08680 - v2.0.6.pkg", "v2.0.6", "Granblue Fantasy Relink"},
		{"Assassin's Creed™ Black Flag Resynced - PPSA28183 - v1.6.38.pkg", "v1.6.38", "Assassin's Creed™ Black Flag Resynced"},
		{"007 First Light - v1.18.0.pkg", "v1.18.0", "007 First Light"},
		{"Gran Turismo® 7 - v1.710.0.pkg", "v1.710.0", "Gran Turismo® 7"},
		{"ELDEN RING™ - PPSA04610 - v1.17.0.pkg", "v1.17.0", "ELDEN RING™"},
		{"God of War Ragnarök [05.005.000].pkg", "v05.005.000", "God of War Ragnarök [05.005.000]"},
	}
	for _, c := range cases {
		info := &PackageInfo{}
		parseFromFilename(c.filename, info)
		if info.Version != c.wantVer {
			t.Errorf("%s: Version = %q, 期望 %q", c.filename, info.Version, c.wantVer)
		}
		if info.Title != c.wantName {
			t.Errorf("%s: Title = %q, 期望 %q", c.filename, info.Title, c.wantName)
		}
	}
}

// TestCNTOffset 覆盖 FIH/LIH 的两种偏移写法：绝对偏移与「加上字段位置」的相对偏移。
//
// 两种都必须在真实包里生效——把任一种写死，另一半包就读不出图标与 param.json。
func TestCNTOffset(t *testing.T) {
	for _, tc := range []struct {
		name    string
		magic   string
		fieldAt int64
		delta   bool // true = 字段里写相对值，false = 写绝对偏移
	}{
		{"FIH 绝对偏移", "\x7fFIH", 0x58, false},
		{"FIH 相对偏移", "\x7fFIH", 0x58, true},
		{"LIH 绝对偏移", "\x7fLIH", 0x30, false},
		{"LIH 相对偏移", "\x7fLIH", 0x30, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "x.pkg")
			const cntAt = int64(4096)
			buf := make([]byte, cntAt+512)
			copy(buf[0:4], tc.magic)
			fieldVal := cntAt
			if tc.delta {
				fieldVal = cntAt - tc.fieldAt
			}
			binary.LittleEndian.PutUint64(buf[tc.fieldAt:tc.fieldAt+8], uint64(fieldVal))
			copy(buf[cntAt:cntAt+4], "\x7fCNT")
			binary.BigEndian.PutUint32(buf[cntAt+0x10:cntAt+0x14], 1)    // entryCount
			binary.BigEndian.PutUint32(buf[cntAt+0x18:cntAt+0x1C], 0x10) // entryTableOff
			if err := os.WriteFile(path, buf, 0o644); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			got, err := cntOffset(f, fieldVal)
			if err != nil {
				t.Fatalf("cntOffset 失败: %v", err)
			}
			if got != cntAt {
				t.Errorf("cntOffset = %d, 期望 %d", got, cntAt)
			}
		})
	}
}
