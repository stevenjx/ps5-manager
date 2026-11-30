// Package nas 发现局域网里的 NAS：已经挂载的网络共享，以及网段内开着
// SMB / NFS / AFP 的主机。
//
// 为什么需要它：游戏目录通常来自 NAS，但用户在设置页里只记得「那台群晖」，
// 不记得共享名和 IP。这里把「已连接的共享」直接读出来，再提供一个扫描，
// 把还没挂载的设备也列出来，让用户点一下就能拿到正确的路径。
//
// 全部基于标准库：挂载表读 /proc/self/mounts，设备发现走 TCP 端口探测 +
// NetBIOS 名称查询，不引入任何第三方依赖。
package nas

import (
	"context"
	"encoding/binary"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Share 一条已经挂载的网络共享。
type Share struct {
	Server     string `json:"server"`      // 挂载表里的服务器（可能是主机名）
	IP         string `json:"ip"`          // 解析出的局域网 IP（解析失败时与 Server 相同）
	Export     string `json:"export"`      // 共享名 / 导出路径
	MountPoint string `json:"mount_point"` // 本机挂载点
	FSType     string `json:"fstype"`      // cifs / nfs
}

// Device 一台网络存储设备。
type Device struct {
	IP       string   `json:"ip"`
	Name     string   `json:"name,omitempty"`    // NetBIOS / 反向 DNS 名称
	Services []string `json:"services"`          // smb / nfs / afp
	Mounted  []string `json:"mounted,omitempty"` // 该设备上已挂载的共享名
}

// servicePorts 用于判断一台主机是不是 NAS。
var servicePorts = []struct {
	name string
	port int
}{
	{"smb", 445},
	{"nfs", 2049},
	{"afp", 548},
}

// MountedShares 读取当前挂载的网络共享。
//
// 只认 cifs / nfs：本机磁盘与 loop 设备与「NAS」无关。
// 读不到挂载表（非 Linux 或容器里没挂 /proc）时返回空列表，不报错。
func MountedShares() []Share {
	raw, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return nil
	}
	return ParseMounts(string(raw))
}

// ParseMounts 解析 /proc/self/mounts 的内容（单独拆出来便于测试）。
func ParseMounts(content string) []Share {
	out := make([]Share, 0, 4)
	for _, line := range strings.Split(content, "\n") {
		if s, ok := parseMountLine(line); ok {
			out = append(out, s)
		}
	}
	return out
}

func parseMountLine(line string) (Share, bool) {
	fields := strings.Fields(line)
	if len(fields) < 3 {
		return Share{}, false
	}
	device, mountPoint, fstype := unescapeMount(fields[0]), unescapeMount(fields[1]), fields[2]
	switch fstype {
	case "cifs", "smb3", "smbfs":
		fstype = "cifs"
	case "nfs", "nfs4":
		fstype = "nfs"
	default:
		return Share{}, false
	}

	server, export, ok := splitDevice(device)
	if !ok {
		return Share{}, false
	}
	return Share{
		Server:     server,
		IP:         resolveIP(server),
		Export:     export,
		MountPoint: mountPoint,
		FSType:     fstype,
	}, true
}

// splitDevice 把挂载设备拆成「服务器 + 共享名」。
//
//	cifs: //user@10.0.0.2/PS5游戏  → 10.0.0.2 / PS5游戏
//	nfs : 10.0.0.2:/volume1/games  → 10.0.0.2 / /volume1/games
func splitDevice(device string) (server, export string, ok bool) {
	if rest, found := strings.CutPrefix(device, "//"); found {
		host, path, found := strings.Cut(rest, "/")
		if !found {
			return "", "", false
		}
		// CIFS 允许写成 user@host 或 domain;user@host
		if at := strings.LastIndex(host, "@"); at >= 0 {
			host = host[at+1:]
		}
		host = strings.TrimSpace(host)
		if host == "" {
			return "", "", false
		}
		return host, path, true
	}
	host, path, found := strings.Cut(device, ":")
	if !found {
		return "", "", false
	}
	host = strings.TrimSpace(host)
	if host == "" || strings.Contains(host, "/") {
		return "", "", false
	}
	return host, path, true
}

// unescapeMount 还原挂载表里的八进制转义（空格 \040、制表符 \011、反斜杠 \134）。
func unescapeMount(s string) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) && isOctal(s[i+1]) && isOctal(s[i+2]) && isOctal(s[i+3]) {
			b.WriteByte((s[i+1]-'0')<<6 | (s[i+2]-'0')<<3 | (s[i+3] - '0'))
			i += 3
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isOctal(c byte) bool { return c >= '0' && c <= '7' }

// resolveIP 把服务器名解析成 IP；本身是 IP 时原样返回。
func resolveIP(server string) string {
	if net.ParseIP(server) != nil {
		return server
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupHost(ctx, server)
	if err != nil {
		return server
	}
	for _, a := range addrs {
		if ip := net.ParseIP(a); ip != nil && ip.To4() != nil {
			return a
		}
	}
	return server
}

// DevicesFromShares 把已挂载的共享归并成设备列表（不发任何网络请求）。
func DevicesFromShares(shares []Share) []Device {
	byIP := make(map[string]*Device, len(shares))
	for _, s := range shares {
		key := s.IP
		d := byIP[key]
		if d == nil {
			d = &Device{IP: key, Name: s.Server}
			byIP[key] = d
		}
		d.Mounted = append(d.Mounted, s.Export)
		if s.FSType == "cifs" {
			d.addService("smb")
		} else {
			d.addService("nfs")
		}
	}
	out := make([]Device, 0, len(byIP))
	for _, d := range byIP {
		out = append(out, *d)
	}
	SortDevices(out)
	return out
}

func (d *Device) addService(name string) {
	for _, s := range d.Services {
		if s == name {
			return
		}
	}
	d.Services = append(d.Services, name)
}

// FillNames 给「名字还只是个 IP」的设备补上 NetBIOS 名称。
//
// 挂载表里通常写的是 IP（//10.0.0.2/PS5游戏），只显示成「NAS」对用户没有帮助；
// NetBIOS 查询只是发一个 UDP 包，代价可以忽略。设备之间并发查询，
// 整体最多等一个 timeout。
func FillNames(devices []Device, timeout time.Duration) {
	if timeout <= 0 {
		timeout = 300 * time.Millisecond
	}
	var wg sync.WaitGroup
	for i := range devices {
		if devices[i].Name != "" && net.ParseIP(devices[i].Name) == nil {
			continue
		}
		wg.Add(1)
		go func(d *Device) {
			defer wg.Done()
			if n := netbiosName(d.IP, timeout); n != "" {
				d.Name = n
			}
		}(&devices[i])
	}
	wg.Wait()
}

// SortDevices 按 IP 数值升序排列设备。
func SortDevices(list []Device) {
	sort.Slice(list, func(i, j int) bool { return lessIP(list[i].IP, list[j].IP) })
}

// lessIP 按数值比较 IP，避免 10.0.0.10 排在 10.0.0.9 前面。
func lessIP(a, b string) bool {
	ia, ib := net.ParseIP(a).To4(), net.ParseIP(b).To4()
	if ia == nil || ib == nil {
		return a < b
	}
	return binary.BigEndian.Uint32(ia) < binary.BigEndian.Uint32(ib)
}

// Scan 扫描网段内开着 SMB / NFS / AFP 的主机。
//
// 只做「有没有这个服务」的判断，不做任何登录或协议握手；
// 名称优先取 NetBIOS，失败时回退反向 DNS。
func Scan(ctx context.Context, cidr string, timeout time.Duration) []Device {
	ips := hostsInCIDR(cidr)
	if len(ips) == 0 {
		return nil
	}
	if timeout <= 0 {
		timeout = 300 * time.Millisecond
	}

	var mu sync.Mutex
	found := make([]Device, 0, 8)
	sem := make(chan struct{}, 64)
	var wg sync.WaitGroup

	for _, ip := range ips {
		select {
		case <-ctx.Done():
			wg.Wait()
			SortDevices(found)
			return found
		case sem <- struct{}{}:
		}
		wg.Add(1)
		go func(ip string) {
			defer wg.Done()
			defer func() { <-sem }()
			services := probeServices(ctx, ip, timeout)
			if len(services) == 0 {
				return
			}
			d := Device{IP: ip, Services: services, Name: netbiosName(ip, timeout)}
			mu.Lock()
			found = append(found, d)
			mu.Unlock()
		}(ip)
	}
	wg.Wait()
	SortDevices(found)
	return found
}

// probeServices 返回该主机上开放的存储服务。
func probeServices(ctx context.Context, ip string, timeout time.Duration) []string {
	var services []string
	for _, svc := range servicePorts {
		if ctx.Err() != nil {
			return services
		}
		dialer := net.Dialer{Timeout: timeout}
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(svc.port)))
		if err != nil {
			continue
		}
		_ = conn.Close()
		services = append(services, svc.name)
	}
	return services
}

// hostsInCIDR 展开网段内的可用主机地址（跳过网络地址与广播地址）。
func hostsInCIDR(cidr string) []string {
	_, network, err := net.ParseCIDR(strings.TrimSpace(cidr))
	if err != nil {
		return nil
	}
	networkIP := network.IP.To4()
	if networkIP == nil {
		return nil
	}
	ones, bits := network.Mask.Size()
	if bits != 32 || ones > 30 || ones < 22 {
		// /31 与 /32 没有可扫描的主机；/8 之类的超大网段也不扫，
		// 一次几十万个连接的扫描对 NAS 来说是灾难。上限取 /22（约 1000 台）。
		return nil
	}

	base := binary.BigEndian.Uint32(networkIP)
	count := uint32(1) << uint(32-ones)
	out := make([]string, 0, count-2)
	for i := uint32(1); i < count-1; i++ {
		b := make(net.IP, 4)
		binary.BigEndian.PutUint32(b, base+i)
		out = append(out, b.String())
	}
	return out
}

// ---------- NetBIOS 名称查询 ----------

// netbiosName 用 NBSTAT 查询主机名；失败返回空串（名称只是锦上添花）。
func netbiosName(ip string, timeout time.Duration) string {
	conn, err := net.DialTimeout("udp", net.JoinHostPort(ip, "137"), timeout)
	if err != nil {
		return ""
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))

	if _, err := conn.Write(nbstatQuery()); err != nil {
		return ""
	}
	buf := make([]byte, 1024)
	n, err := conn.Read(buf)
	if err != nil {
		return ""
	}
	return parseNBSTATName(buf[:n])
}

// nbstatQuery 构造 NBSTAT 通配查询（*<00><00>...，QTYPE=0x0021）。
func nbstatQuery() []byte {
	const encodedLen = 32 // 16 字节名字，每字节拆成两个 nibble
	pkt := make([]byte, 0, 12+1+encodedLen+1+4)
	pkt = append(pkt,
		0x82, 0x28, // transaction id
		0x00, 0x00, // flags: query
		0x00, 0x01, // qdcount
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	)
	pkt = append(pkt, encodedLen)
	// 名字 '*' + 15 个 0x00，按 first-level encoding 编码
	name := make([]byte, 16)
	name[0] = '*'
	for _, b := range name {
		pkt = append(pkt, 'A'+(b>>4), 'A'+(b&0x0f))
	}
	pkt = append(pkt, 0x00, 0x00, 0x21, 0x00, 0x01)
	return pkt
}

// parseNBSTATName 从 NBSTAT 应答里取出第一台主机的名称。
//
// 结构：12 字节头 → 34 字节名字（32 编码 + 长度 + 结束符）→ type/class/ttl/rdlength
// → 名称数量(1) → 每项 18 字节（15 字节名称 + 1 字节后缀 + 2 字节标志）。
func parseNBSTATName(resp []byte) string {
	const namesOffset = 12 + 34 + 2 + 2 + 4 + 2 // 56
	if len(resp) <= namesOffset {
		return ""
	}
	count := int(resp[namesOffset])
	if count == 0 {
		return ""
	}
	start := namesOffset + 1
	if len(resp) < start+16 {
		return ""
	}
	raw := resp[start : start+15]
	name := strings.TrimRight(string(raw), "\x00 ")
	// 只保留可打印字符，避免把二进制残留当成名字
	for _, r := range name {
		if r < 0x20 || r > 0x7e {
			return ""
		}
	}
	return strings.TrimSpace(name)
}
