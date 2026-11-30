package server

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 网络存储（NAS）检测。
//
// 服务端既不挂载也不卸载任何东西：容器里没有这个权限，替用户改宿主机状态也不合适。
// 能做的只有两件事，也正是设置页需要的：
//  1. 把「已经挂上的共享」讲清楚——NAS 名称、IP、共享名、挂载点；
//  2. 用户点扫描时，列出局域网里开着 SMB / NFS 的设备，省得手抄 IP。

// nasMount 一个已挂载的网络共享
type nasMount struct {
	Server     string `json:"server"`     // NAS 的局域网 IP
	Name       string `json:"name"`       // 反查到的 NAS 主机名，取不到时退回共享名
	Share      string `json:"share"`      // 共享名（如 PS5游戏 / volume1/games）
	Mountpoint string `json:"mountpoint"` // 本机挂载点
	FSType     string `json:"fstype"`     // cifs / smbfs / nfs / nfs4
	GameDir    bool   `json:"game_dir"`   // 是否就是当前配置的游戏目录
}

// nasDevice 扫描到的局域网设备
type nasDevice struct {
	IP    string `json:"ip"`
	Name  string `json:"name"`
	Ports []int  `json:"ports"`
}

// mountEntry 一条挂载记录（Linux /proc/mounts 与 macOS mount 命令归一后的形状）
type mountEntry struct {
	device     string
	mountpoint string
	fstype     string
}

// handleStorageMounts GET /api/v1/storage/mounts
func (h *ServerHandler) handleStorageMounts(w http.ResponseWriter, _ *http.Request) {
	mounts := detectNetworkMounts()
	dirs := h.store.GetScanDirs(h.cfg.GamesDir)
	for i := range mounts {
		mounts[i].GameDir = underAnyRoot(mounts[i].Mountpoint, dirs)
	}
	writeTVJSON(w, map[string]any{"data": mounts})
}

// handleStorageScan GET /api/v1/storage/scan
//
// 手动触发，不参与任何定时任务：一次 /24 的 445 / 2049 探测有几百个 TCP 连接，
// 只能由用户点一下才做。
func (h *ServerHandler) handleStorageScan(w http.ResponseWriter, r *http.Request) {
	cidr := strings.TrimSpace(h.cfg.SubnetCIDR)
	if cidr == "" {
		cidr = h.detectSubnetCIDR()
	}
	hosts, err := hostsInCIDR(cidr)
	if err != nil {
		writeTVJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "bad_subnet", "message": err.Error()})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	devices := probeNASDevices(ctx, hosts)

	writeTVJSON(w, map[string]any{"cidr": cidr, "data": devices})
}

// detectNetworkMounts 解析本机已挂载的网络共享（CIFS / SMB / NFS）。
func detectNetworkMounts() []nasMount {
	out := make([]nasMount, 0, 4)
	seen := make(map[string]bool)
	for _, e := range readMountEntries() {
		fs := strings.ToLower(e.fstype)
		var server, share string
		switch {
		case fs == "cifs" || strings.HasPrefix(fs, "smb"):
			server, share = splitCIFSDevice(e.device)
		case fs == "nfs" || strings.HasPrefix(fs, "nfs4"):
			server, share = splitNFSDevice(e.device)
		default:
			continue
		}
		if server == "" {
			continue
		}
		key := server + "|" + e.mountpoint
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, nasMount{
			Server:     server,
			Share:      percentDecode(share),
			Mountpoint: e.mountpoint,
			FSType:     fs,
		})
	}

	// 解析主机名要等 DNS，串行做会让设置页转好几秒；并发跑，总耗时等于最慢的一条。
	var wg sync.WaitGroup
	for i := range out {
		wg.Add(1)
		go func(m *nasMount) {
			defer wg.Done()
			m.Server, m.Name = resolveNasEndpoint(m.Server)
		}(&out[i])
	}
	wg.Wait()

	// 名称缺失时用共享名兜底（反查 DNS 失败很常见，不该让界面空着）
	for i := range out {
		if out[i].Name == "" {
			out[i].Name = out[i].Share
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Mountpoint < out[j].Mountpoint })
	return out
}

// nasLookupTimeout 单个候选名的解析上限。macOS 解析不了的名字会卡到 mDNS 超时，
// 不设上限的话设置页会转十秒。
const nasLookupTimeout = 400 * time.Millisecond

// resolveNasEndpoint 把挂载记录里的主机部分整理成「IP + 名称」。
//
// 入参可能是 IP，也可能是主机名（macOS 的 SMB 挂载写的是 mDNS 名字）。
// 返回的 server 只放 IPv4——用户在路由器 / NAS 后台看到的就是这个地址；
// 解析不出来时留空，绝不把主机名塞进 IP 位置。
func resolveNasEndpoint(host string) (server, name string) {
	host = strings.TrimSpace(host)
	if host == "" {
		return "", ""
	}
	if ip := net.ParseIP(host); ip != nil {
		return host, lookupHostName(host)
	}

	name = cleanMDNSName(host)
	for _, candidate := range hostLookupCandidates(host) {
		if ip := lookupIPv4(candidate, nasLookupTimeout); ip != "" {
			return ip, name
		}
	}
	return "", name
}

// lookupIPv4 限时解析主机名的 IPv4 地址，取不到返回空串。
func lookupIPv4(host string, timeout time.Duration) string {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	ips, err := net.DefaultResolver.LookupHost(ctx, host)
	if err != nil {
		return ""
	}
	for _, s := range ips {
		if ip := net.ParseIP(s); ip != nil && ip.To4() != nil {
			return ip.String()
		}
	}
	return ""
}

// hostLookupCandidates 给出一个挂载主机名值得尝试的解析形式。
//
// macOS 的 SMB 挂载写成 TS-532X._smb._tcp.local，这个名字不能直接解析；
// 去掉服务后缀再补 .local（TS-532X.local）才能命中 mDNS。
func hostLookupCandidates(host string) []string {
	name := cleanMDNSName(host)
	out := make([]string, 0, 3)
	seen := make(map[string]bool)
	for _, c := range []string{host, name, name + ".local"} {
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out
}

// cleanMDNSName 去掉 mDNS 服务后缀，只留主机名。
func cleanMDNSName(host string) string {
	lower := strings.ToLower(host)
	for _, suffix := range []string{"._smb._tcp.local", ".local"} {
		if strings.HasSuffix(lower, suffix) {
			return host[:len(host)-len(suffix)]
		}
	}
	return host
}

// percentDecode 还原 URL 编码的共享名（macOS 的 mount 输出会把中文编码）。
func percentDecode(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	if decoded, err := url.PathUnescape(s); err == nil {
		return decoded
	}
	return s
}

// readMountEntries 读取挂载表。
//
// Linux（容器）读 /proc/mounts；macOS 没有 /proc，退回 `mount` 命令的输出。
// 两条路径都归一成 mountEntry，后面的解析逻辑完全共用。
func readMountEntries() []mountEntry {
	if f, err := os.Open("/proc/mounts"); err == nil {
		defer f.Close()
		var out []mountEntry
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			fields := strings.Fields(scanner.Text())
			if len(fields) < 3 {
				continue
			}
			out = append(out, mountEntry{
				device:     unescapeMountPath(fields[0]),
				mountpoint: unescapeMountPath(fields[1]),
				fstype:     fields[2],
			})
		}
		return out
	}

	raw, err := exec.Command("mount").Output()
	if err != nil {
		return nil
	}
	return parseMountCommandOutput(string(raw))
}

// parseMountCommandOutput 解析 `mount` 的文本输出，例如：
//
//	//guest@10.10.10.102/PS5游戏 on /Volumes/PS5游戏 (smbfs, nodev, nosuid)
//	10.10.10.102:/volume1/games on /Volumes/games (nfs)
func parseMountCommandOutput(raw string) []mountEntry {
	var out []mountEntry
	for _, line := range strings.Split(raw, "\n") {
		device, rest, ok := strings.Cut(line, " on ")
		if !ok {
			continue
		}
		mountpoint, opts, ok := strings.Cut(rest, " (")
		if !ok {
			continue
		}
		fstype := strings.TrimSuffix(opts, ")")
		if i := strings.IndexByte(fstype, ','); i >= 0 {
			fstype = fstype[:i]
		}
		out = append(out, mountEntry{
			device:     strings.TrimSpace(device),
			mountpoint: strings.TrimSpace(mountpoint),
			fstype:     strings.TrimSpace(fstype),
		})
	}
	return out
}

// unescapeMountPath 还原 /proc/mounts 里的八进制转义（空格写作 \040）。
func unescapeMountPath(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// splitCIFSDevice 从 //host/share 里拆出主机与共享名（可能带 user@ 前缀）。
func splitCIFSDevice(device string) (server, share string) {
	rest := strings.TrimPrefix(device, "//")
	if rest == device {
		return "", ""
	}
	host, path, _ := strings.Cut(rest, "/")
	if at := strings.LastIndexByte(host, '@'); at >= 0 {
		host = host[at+1:]
	}
	return host, path
}

// splitNFSDevice 从 host:/export/path 里拆出主机与导出路径。
func splitNFSDevice(device string) (server, share string) {
	host, path, ok := strings.Cut(device, ":")
	if !ok {
		return "", ""
	}
	return host, path
}

// lookupHostName 反查主机名，失败返回空串。
func lookupHostName(ip string) string {
	if net.ParseIP(ip) == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	names, err := net.DefaultResolver.LookupAddr(ctx, ip)
	if err != nil || len(names) == 0 {
		return ""
	}
	return strings.TrimSuffix(names[0], ".")
}

// underAnyRoot 判断路径是否位于任一目录之下。
func underAnyRoot(path string, roots []string) bool {
	ap, err := filepath.Abs(path)
	if err != nil {
		ap = path
	}
	for _, r := range roots {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		ar, err := filepath.Abs(r)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(ar, ap)
		if err != nil {
			continue
		}
		if rel == "." || (!strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)) {
			return true
		}
	}
	return false
}

// ---------- 局域网扫描 ----------

// nasProbePorts 判定「这台是 NAS」的端口：SMB 与 NFS。
var nasProbePorts = []int{445, 2049}

// hostsInCIDR 枚举网段内的主机地址。
//
// 最多按 /24 处理：/16 会扫出六万多台，既不礼貌也没有意义。
func hostsInCIDR(cidr string) ([]string, error) {
	ip, network, err := net.ParseCIDR(cidr)
	if err != nil {
		return nil, err
	}
	ones, bits := network.Mask.Size()
	if bits-ones > 8 {
		ones = bits - 8
		network = &net.IPNet{IP: ip.Mask(net.CIDRMask(ones, bits)), Mask: net.CIDRMask(ones, bits)}
	}

	local := localIPs()
	var hosts []string
	for addr := nextIP(network.IP.Mask(network.Mask)); network.Contains(addr); addr = nextIP(addr) {
		// 跳过网络地址 / 广播地址与自己的地址
		if addr.Equal(lastIP(network)) || local[addr.String()] {
			continue
		}
		hosts = append(hosts, addr.String())
	}
	return hosts, nil
}

func nextIP(ip net.IP) net.IP {
	out := make(net.IP, len(ip))
	copy(out, ip)
	for i := len(out) - 1; i >= 0; i-- {
		out[i]++
		if out[i] != 0 {
			break
		}
	}
	return out
}

func lastIP(network *net.IPNet) net.IP {
	ip := make(net.IP, len(network.IP))
	copy(ip, network.IP)
	for i := range ip {
		ip[i] |= ^network.Mask[i]
	}
	return ip
}

// localIPs 本机所有网卡地址（扫描时跳过自己）。
func localIPs() map[string]bool {
	out := make(map[string]bool)
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return out
	}
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok {
			out[ipnet.IP.String()] = true
		}
	}
	return out
}

// probeNASDevices 并发探测网段内开放 SMB / NFS 的主机。
func probeNASDevices(ctx context.Context, hosts []string) []nasDevice {
	const workers = 64
	sem := make(chan struct{}, workers)
	var mu sync.Mutex
	var wg sync.WaitGroup
	found := make([]nasDevice, 0, 4)

	for _, host := range hosts {
		select {
		case <-ctx.Done():
		case sem <- struct{}{}:
		}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(host string) {
			defer wg.Done()
			defer func() { <-sem }()

			var ports []int
			for _, port := range nasProbePorts {
				d := net.Dialer{Timeout: 300 * time.Millisecond}
				conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
				if err != nil {
					continue
				}
				_ = conn.Close()
				ports = append(ports, port)
			}
			if len(ports) == 0 {
				return
			}
			mu.Lock()
			found = append(found, nasDevice{IP: host, Ports: ports})
			mu.Unlock()
		}(host)
	}
	wg.Wait()

	for i := range found {
		found[i].Name = lookupHostName(found[i].IP)
	}
	sort.Slice(found, func(i, j int) bool {
		return compareIPv4(found[i].IP, found[j].IP) < 0
	})
	return found
}

// compareIPv4 按数值比较点分 IPv4（字符串比较会把 .10 排到 .9 前面）。
func compareIPv4(a, b string) int {
	ia, ib := net.ParseIP(a).To4(), net.ParseIP(b).To4()
	if ia == nil || ib == nil {
		return strings.Compare(a, b)
	}
	for i := 0; i < 4; i++ {
		if ia[i] != ib[i] {
			if ia[i] < ib[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}
