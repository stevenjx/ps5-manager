package server

import "testing"

func TestParseMountCommandOutput(t *testing.T) {
	raw := "//admin@TS-532X._smb._tcp.local/PS5%E6%B8%B8%E6%88%8F on /Volumes/PS5游戏 (smbfs, nodev, nosuid, mounted by mac)\n" +
		"10.10.10.102:/volume1/games on /Volumes/games (nfs)\n" +
		"devfs on /dev (devfs, local)\n"

	entries := parseMountCommandOutput(raw)
	if len(entries) != 3 {
		t.Fatalf("应解析出 3 条挂载记录，得到 %d: %+v", len(entries), entries)
	}
	if entries[0].mountpoint != "/Volumes/PS5游戏" || entries[0].fstype != "smbfs" {
		t.Errorf("第 1 条解析错误: %+v", entries[0])
	}
	if entries[1].device != "10.10.10.102:/volume1/games" || entries[1].fstype != "nfs" {
		t.Errorf("第 2 条解析错误: %+v", entries[1])
	}
}

func TestSplitNetworkDevices(t *testing.T) {
	if host, share := splitCIFSDevice("//admin@TS-532X._smb._tcp.local/PS5%E6%B8%B8%E6%88%8F"); host != "TS-532X._smb._tcp.local" || share == "" {
		t.Errorf("CIFS 拆分错误: host=%q share=%q", host, share)
	}
	if host, share := splitCIFSDevice("//10.10.10.102/PS5游戏"); host != "10.10.10.102" || share != "PS5游戏" {
		t.Errorf("CIFS 拆分错误: host=%q share=%q", host, share)
	}
	if _, share := splitCIFSDevice("/dev/sda1"); share != "" {
		t.Error("本地块设备不该被当成 CIFS 共享")
	}
	if host, share := splitNFSDevice("10.10.10.102:/volume1/games"); host != "10.10.10.102" || share != "/volume1/games" {
		t.Errorf("NFS 拆分错误: host=%q share=%q", host, share)
	}
	if host, _ := splitNFSDevice("/dev/sda1"); host != "" {
		t.Error("本地块设备不该被当成 NFS 导出")
	}
}

// /proc/mounts 用 \040 表示空格，不还原的话共享名会带一串反斜杠数字。
func TestUnescapeMountPath(t *testing.T) {
	got := unescapeMountPath(`/mnt/nas/PS5\040Games`)
	if got != "/mnt/nas/PS5 Games" {
		t.Errorf("得到 %q", got)
	}
	if got := unescapeMountPath("/mnt/plain"); got != "/mnt/plain" {
		t.Errorf("无转义时应原样返回，得到 %q", got)
	}
}

func TestCleanMDNSName(t *testing.T) {
	cases := map[string]string{
		"TS-532X._smb._tcp.local": "TS-532X",
		"nas.local":               "nas",
		"10.10.10.102":            "10.10.10.102",
	}
	for in, want := range cases {
		if got := cleanMDNSName(in); got != want {
			t.Errorf("cleanMDNSName(%q) = %q，期望 %q", in, got, want)
		}
	}
}

// macOS 的 SMB 挂载写的是 mDNS 服务名，去掉服务后缀补 .local 才能解析出 IP。
func TestHostLookupCandidates(t *testing.T) {
	cases := []struct {
		host string
		want []string
	}{
		{"TS-532X._smb._tcp.local", []string{"TS-532X._smb._tcp.local", "TS-532X", "TS-532X.local"}},
		{"nas.local", []string{"nas.local", "nas"}},
		{"OrbStack", []string{"OrbStack", "OrbStack.local"}},
	}
	for _, c := range cases {
		got := hostLookupCandidates(c.host)
		if len(got) != len(c.want) {
			t.Fatalf("hostLookupCandidates(%q) = %v，期望 %v", c.host, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("hostLookupCandidates(%q)[%d] = %q，期望 %q", c.host, i, got[i], c.want[i])
			}
		}
	}
}

// /16 的配置最多按 /24 扫描：六万多个地址既慢又没有意义。
func TestHostsInCIDR_CapsToSlash24(t *testing.T) {
	hosts, err := hostsInCIDR("10.10.0.0/16")
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 254 {
		t.Fatalf("/16 应收敛成 /24 的 254 个可用地址，得到 %d", len(hosts))
	}
	if hosts[0] != "10.10.0.1" {
		t.Errorf("首个地址 = %q", hosts[0])
	}
	for _, h := range hosts {
		if h == "10.10.0.0" || h == "10.10.0.255" {
			t.Errorf("网络地址 / 广播地址不该被扫描: %s", h)
		}
	}
}

func TestCompareIPv4(t *testing.T) {
	if compareIPv4("192.168.1.9", "192.168.1.10") >= 0 {
		t.Error("9 应排在 10 前面")
	}
	if compareIPv4("192.168.1.10", "192.168.1.10") != 0 {
		t.Error("相同地址应相等")
	}
}
