// Package netutil 提供端口探测与地址处理的小工具。
package netutil

import (
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
)

// PortAvailable 试绑定 host:port 判断端口是否可用。
// 注意：这是"独占"式探测 —— 只要能绑上就认为可用（哪怕端口处于 TIME_WAIT）。
func PortAvailable(host string, port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("端口 %d 非法", port)
	}
	if strings.TrimSpace(host) == "" {
		host = "127.0.0.1"
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("端口 %d 不可用：%w", port, err)
	}
	return ln.Close()
}

// FirstFreePort 从 start 开始向上寻找第一个可用端口，最多尝试 200 个。
func FirstFreePort(host string, start int) (int, error) {
	for i := 0; i < 200; i++ {
		p := start + i
		if p > 65535 {
			break
		}
		if err := PortAvailable(host, p); err == nil {
			return p, nil
		}
	}
	return 0, fmt.Errorf("从 %d 开始找不到可用端口", start)
}

// HostPortString 拼接 host:port，host 为空时用 127.0.0.1。
func HostPortString(host string, port int) string {
	if strings.TrimSpace(host) == "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// LocalIP 尽力探测本机在默认出口上的 IPv4 地址，用于 UDP ASSOCIATE 返回地址。
func LocalIP() string {
	conn, err := net.Dial("udp", "8.8.8.8:53")
	if err == nil {
		defer conn.Close()
		if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok {
			return ua.IP.String()
		}
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && !ipnet.IP.IsLoopback() {
				if v4 := ipnet.IP.To4(); v4 != nil {
					return v4.String()
				}
			}
		}
	}
	return "127.0.0.1"
}

// LanAddress 是一块可用于"局域网访问"的本机 IPv4 地址。
type LanAddress struct {
	// Iface 是网卡名（Windows 下通常是"以太网""WLAN"或虚拟交换机的友好名）。
	Iface string `json:"iface"`
	IP    string `json:"ip"`
	// IsVirtual 表示这块网卡常见于虚拟机/容器/隧道（WSL、Hyper-V、VMware、Tailscale…）。
	// 界面上要灰显并排在物理网卡之后 —— 它们大多**不是**邻居真能连到的地址。
	IsVirtual bool `json:"isVirtual"`
	// Recommended 是"首选的那一条"：与 LocalIP() 探测一致（也就是默认出口所在网卡）。
	Recommended bool `json:"recommended"`
}

// virtualIfaceKeywords 是常见的虚拟/隧道网卡特征词（小写匹配网卡名）。
//
// 【为什么要列这么长】Windows 上一个装了 Docker + WSL + VMware + Tailscale 的机器
// 能冒出六七块虚拟网卡，每块都有一个 172.x / 10.x 地址。用户照着界面复制一个
// 172.17.0.1 给手机连，永远连不上 —— 而他以为是程序坏了。把这些名字标出来、
// 排到物理网卡后面，是"局域网怎么连"这一步里最容易被忽略、也最影响成功率的一环。
var virtualIfaceKeywords = []string{
	"vethernet", "hyper-v", "wsl", "vmware", "virtualbox", "vbox",
	"docker", "tailscale", "wireguard", "zerotier", "clash", "meta",
	"mihomo", "utun", "tap-", "tun", "loopback", "npcap", "vpn",
	"bluetooth", "virtual", "bridge",
}

// isVirtualIface 判断网卡名是否命中虚拟网卡特征。
func isVirtualIface(name string) bool {
	n := strings.ToLower(name)
	for _, kw := range virtualIfaceKeywords {
		if strings.Contains(n, kw) {
			return true
		}
	}
	return false
}

// LanIPv4s 列出本机所有**可用于局域网访问**的 IPv4 地址。
//
// 过滤规则：
//   - 只取 FlagUp 且非 loopback 的网卡；
//   - 跳过链路本地 169.254.x.x（DHCP 失败时的自配地址，邻居连不到）；
//   - 跳过 0.0.0.0 / 组播 / 广播这类不可能作为目标地址的值。
//
// 排序：物理网卡在前、虚拟网卡在后；同类里 recommended 优先，其余按 IP 字典序
// （保证界面每次刷新顺序稳定，不会因为枚举顺序变化而跳动）。
func LanIPv4s() []LanAddress {
	probe := LocalIP()

	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	out := make([]LanAddress, 0, 4)
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, aerr := iface.Addrs()
		if aerr != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := ipnet.IP.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() || v4.IsUnspecified() {
				continue
			}
			out = append(out, LanAddress{
				Iface:       iface.Name,
				IP:          v4.String(),
				IsVirtual:   isVirtualIface(iface.Name),
				Recommended: v4.String() == probe,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Recommended != out[j].Recommended {
			return out[i].Recommended
		}
		if out[i].IsVirtual != out[j].IsVirtual {
			return !out[i].IsVirtual
		}
		if out[i].IP != out[j].IP {
			return out[i].IP < out[j].IP
		}
		return out[i].Iface < out[j].Iface
	})
	return out
}
