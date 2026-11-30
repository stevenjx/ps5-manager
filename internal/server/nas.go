package server

import (
	"context"
	"net/http"
	"time"

	"ps5-manager/internal/nas"
)

// handleNAS 返回当前已挂载的网络共享，以及由它们归并出的设备。
//
//	GET /api/v1/nas
//
// 只读 /proc/self/mounts，外加每个还不知道名字的设备一次 NetBIOS 查询
// （UDP 137，最多等 400ms），所以可以随时调用。
func (*ServerHandler) handleNAS(w http.ResponseWriter, _ *http.Request) {
	shares := nas.MountedShares()
	devices := nas.DevicesFromShares(shares)
	nas.FillNames(devices, 400*time.Millisecond)
	writeTVJSON(w, map[string]any{
		"mounted": shares,
		"devices": devices,
	})
}

// handleNASScan 扫描局域网内开着 SMB / NFS / AFP 的主机。
//
//	POST /api/v1/nas/scan
//
// 只探测端口并查 NetBIOS 名称，不做登录、不读共享列表。整个扫描有 20 秒上限，
// 网段太大（或用户在 /16 里点扫描）时不会把请求挂死。
func (h *ServerHandler) handleNASScan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	cidr := h.cfg.SubnetCIDR
	if cidr == "" {
		cidr = h.detectSubnetCIDR()
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	shares := nas.MountedShares()
	merged := mergeNASDevices(nas.Scan(ctx, cidr, 300*time.Millisecond), nas.DevicesFromShares(shares))

	writeTVJSON(w, map[string]any{
		"cidr":    cidr,
		"mounted": shares,
		"devices": merged,
	})
}

// mergeNASDevices 把扫描结果与已挂载设备合并：同一 IP 只保留一条，
// 名称优先取扫描到的 NetBIOS 名，共享列表取自挂载表。
func mergeNASDevices(scanned, mounted []nas.Device) []nas.Device {
	byIP := make(map[string]*nas.Device, len(scanned)+len(mounted))
	for i := range mounted {
		d := mounted[i]
		byIP[d.IP] = &d
	}
	for i := range scanned {
		d := scanned[i]
		if existing, ok := byIP[d.IP]; ok {
			if d.Name != "" {
				existing.Name = d.Name
			}
			existing.Services = mergeStrings(existing.Services, d.Services)
			continue
		}
		byIP[d.IP] = &d
	}

	out := make([]nas.Device, 0, len(byIP))
	for _, d := range byIP {
		out = append(out, *d)
	}
	nas.SortDevices(out)
	return out
}

func mergeStrings(a, b []string) []string {
	for _, v := range b {
		found := false
		for _, existing := range a {
			if existing == v {
				found = true
				break
			}
		}
		if !found {
			a = append(a, v)
		}
	}
	return a
}
