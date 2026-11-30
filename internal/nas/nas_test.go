package nas

import (
	"testing"
	"time"
)

func TestParseMounts(t *testing.T) {
	content := `sysfs /sys sysfs rw,nosuid 0 0
/dev/sda1 / ext4 rw 0 0
//nasuser@10.10.10.102/PS5\040Games /mnt/nas cifs rw,vers=3.1.1 0 0
10.10.10.102:/volume1/games /mnt/nfs nfs4 rw 0 0
tmpfs /run tmpfs rw 0 0`

	shares := ParseMounts(content)
	if len(shares) != 2 {
		t.Fatalf("应只解析出 2 条网络共享，得到 %d: %+v", len(shares), shares)
	}

	cifs := shares[0]
	if cifs.Server != "10.10.10.102" || cifs.Export != "PS5 Games" || cifs.FSType != "cifs" {
		t.Errorf("cifs 解析错误: %+v", cifs)
	}
	if cifs.MountPoint != "/mnt/nas" {
		t.Errorf("挂载点应还原空格转义，得到 %q", cifs.MountPoint)
	}

	nfs := shares[1]
	if nfs.Server != "10.10.10.102" || nfs.Export != "/volume1/games" || nfs.FSType != "nfs" {
		t.Errorf("nfs 解析错误: %+v", nfs)
	}
}

func TestSplitDevice(t *testing.T) {
	cases := []struct {
		in, server, export string
		ok                 bool
	}{
		{"//10.0.0.2/share", "10.0.0.2", "share", true},
		{"//user@10.0.0.2/share/sub", "10.0.0.2", "share/sub", true},
		{"10.0.0.2:/export/data", "10.0.0.2", "/export/data", true},
		{"//host", "", "", false},
		{"/dev/sda1", "", "", false},
	}
	for _, c := range cases {
		server, export, ok := splitDevice(c.in)
		if ok != c.ok || server != c.server || export != c.export {
			t.Errorf("splitDevice(%q) = (%q, %q, %v)，期望 (%q, %q, %v)",
				c.in, server, export, ok, c.server, c.export, c.ok)
		}
	}
}

func TestDevicesFromShares(t *testing.T) {
	shares := []Share{
		{Server: "10.10.10.102", IP: "10.10.10.102", Export: "PS5GAMES", FSType: "cifs"},
		{Server: "10.10.10.102", IP: "10.10.10.102", Export: "电影", FSType: "cifs"},
		{Server: "10.10.10.9", IP: "10.10.10.9", Export: "/data", FSType: "nfs"},
	}
	devices := DevicesFromShares(shares)
	if len(devices) != 2 {
		t.Fatalf("同一台设备应合并成一条，得到 %d: %+v", len(devices), devices)
	}
	if devices[0].IP != "10.10.10.9" {
		t.Errorf("应按 IP 数值排序，第一条是 %s", devices[0].IP)
	}
	if len(devices[1].Mounted) != 2 {
		t.Errorf("10.10.10.102 应有两个共享，得到 %+v", devices[1].Mounted)
	}
}

func TestHostsInCIDR(t *testing.T) {
	hosts := hostsInCIDR("192.168.1.0/30")
	if len(hosts) != 2 || hosts[0] != "192.168.1.1" || hosts[1] != "192.168.1.2" {
		t.Errorf("/30 应展开成 2 个主机，得到 %v", hosts)
	}
	if got := hostsInCIDR("10.0.0.0/8"); got != nil {
		t.Errorf("超大网段不该展开，得到 %d 个地址", len(got))
	}
	if got := hostsInCIDR("not-a-cidr"); got != nil {
		t.Errorf("非法网段应返回 nil，得到 %v", got)
	}
}

// 应答结构：12 字节头 + 34 字节名字 + 10 字节记录头 + 名称数量 + 18 字节名称项。
func TestParseNBSTATName(t *testing.T) {
	resp := make([]byte, 12+34+10+1+18)
	resp[12+34+2+2+4] = 0 // rdlength 低位
	resp[56] = 1          // 名称数量
	copy(resp[57:57+15], []byte("MYNAS"))
	resp[57+15] = 0x00 // 工作站后缀
	if got := parseNBSTATName(resp); got != "MYNAS" {
		t.Fatalf("应解析出 MYNAS，得到 %q", got)
	}

	if got := parseNBSTATName([]byte("short")); got != "" {
		t.Fatalf("过短的应答应返回空串，得到 %q", got)
	}
}

// 已经有名字的设备不该再被查询；只有「名字还是个 IP」的才去问 NetBIOS。
// 用回环地址保证测试不碰外网，超时设得很短以免拖慢 CI。
func TestFillNamesSkipsNamedDevices(t *testing.T) {
	devs := []Device{
		{IP: "127.0.0.1", Name: "Synology"},
		{IP: "127.0.0.1", Name: "127.0.0.1"},
	}
	start := time.Now()
	FillNames(devs, 50*time.Millisecond)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("FillNames 超时过长: %v", elapsed)
	}
	if devs[0].Name != "Synology" {
		t.Errorf("已有名字不应被覆盖，得到 %q", devs[0].Name)
	}
	if devs[1].Name == "" {
		t.Errorf("查询失败时应保留原值，得到空串")
	}
}
