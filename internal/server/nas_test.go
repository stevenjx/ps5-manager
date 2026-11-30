package server

import (
	"testing"

	"ps5-manager/internal/nas"
)

// 扫描结果与挂载表要合成一条：名称用扫描到的，共享名用挂载表的。
func TestMergeNASDevices(t *testing.T) {
	scanned := []nas.Device{
		{IP: "10.0.0.2", Name: "MYNAS", Services: []string{"smb"}},
		{IP: "10.0.0.9", Services: []string{"nfs"}},
	}
	mounted := []nas.Device{
		{IP: "10.0.0.2", Name: "10.0.0.2", Services: []string{"smb"}, Mounted: []string{"PS5GAMES"}},
	}

	got := mergeNASDevices(scanned, mounted)
	if len(got) != 2 {
		t.Fatalf("同一 IP 应合并成一条，得到 %d 条: %+v", len(got), got)
	}
	if got[0].IP != "10.0.0.2" {
		t.Fatalf("应按 IP 数值排序，第一条是 %s", got[0].IP)
	}
	if got[0].Name != "MYNAS" {
		t.Errorf("名称应优先用扫描到的 NetBIOS 名，得到 %q", got[0].Name)
	}
	if len(got[0].Mounted) != 1 || got[0].Mounted[0] != "PS5GAMES" {
		t.Errorf("应保留挂载表里的共享名，得到 %+v", got[0].Mounted)
	}
}
