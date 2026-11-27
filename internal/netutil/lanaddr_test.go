package netutil

import "testing"

// TestIsVirtualIface 锁死"虚拟网卡识别"这张表：
// 认错一边的代价很实际 —— 把物理网卡标成虚拟，用户就不敢用；把 Docker/WSL
// 标成物理，用户会照着 172.17.0.1 复制给手机，然后永远连不上。
func TestIsVirtualIface(t *testing.T) {
	virtual := []string{
		"vEthernet (Default Switch)",
		"vEthernet (WSL)",
		"VMware Network Adapter VMnet8",
		"VirtualBox Host-Only Network",
		"Docker Desktop",
		"Tailscale",
		"WireGuard Tunnel",
		"ZeroTier One",
		"Clash",
		"Mihomo",
		"utun3",
		"Hyper-V Virtual Ethernet Adapter",
	}
	for _, n := range virtual {
		if !isVirtualIface(n) {
			t.Errorf("%q 应当被识别为虚拟网卡", n)
		}
	}

	physical := []string{"以太网", "WLAN", "Ethernet", "Wi-Fi", "Realtek PCIe GbE Family Controller"}
	for _, n := range physical {
		if isVirtualIface(n) {
			t.Errorf("%q 不该被识别为虚拟网卡（会把真实可连的地址灰显）", n)
		}
	}
}
