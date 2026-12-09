package config

import (
	"strings"
	"testing"
)

func TestNodeIdentityKeyDistinguishesRemoteOptions(t *testing.T) {
	base := Node{Protocol: ProtocolVLESS, Server: "relay.example", Port: 443,
		UUID:      "11111111-2222-3333-4444-555555555555",
		TLS:       TLSOptions{Enabled: true, ServerName: "route-a.example", Fingerprint: "safari"},
		Transport: TransportOptions{Network: "ws", Host: "route-a.example", Path: "/"}}
	for name, mutate := range map[string]func(*Node){
		"sni":          func(n *Node) { n.TLS.ServerName = "route-b.example" },
		"host":         func(n *Node) { n.Transport.Host = "route-b.example" },
		"path":         func(n *Node) { n.Transport.Path = "/route-b" },
		"network":      func(n *Node) { n.Transport.Network = "httpupgrade" },
		"service":      func(n *Node) { n.Transport.Network, n.Transport.ServiceName = "grpc", "route-b" },
		"tls":          func(n *Node) { n.TLS.Enabled = false },
		"verification": func(n *Node) { n.TLS.AllowInsecure = true },
		"alpn":         func(n *Node) { n.TLS.ALPN = []string{"h2", "http/1.1"} },
		"fingerprint":  func(n *Node) { n.TLS.Fingerprint = "chrome" },
		"flow":         func(n *Node) { n.Flow = "xtls-rprx-vision" },
		"reality key":  func(n *Node) { n.TLS.RealityPublicKey = "synthetic-public-key" },
		"reality id":   func(n *Node) { n.TLS.RealityShortID = "abcd" },
		"reality pq":   func(n *Node) { n.TLS.RealitySupportMLKEM768 = true },
	} {
		t.Run(name, func(t *testing.T) {
			other := base
			mutate(&other)
			if other.IdentityKey() == base.IdentityKey() {
				t.Fatal("different remote options were treated as one import")
			}
		})
	}
	grpc := base
	grpc.Transport = TransportOptions{Network: "grpc", ServiceName: "route-a"}
	other := grpc
	other.Transport.ServiceName = "route-b"
	if other.IdentityKey() == grpc.IdentityKey() {
		t.Fatal("different gRPC services were treated as one import")
	}
}

func TestNodeIdentityKeyProtocolOptions(t *testing.T) {
	for _, tc := range []struct {
		name, protocol string
		mutate         func(*Node)
	}{
		{"socks auth", ProtocolSOCKS5, func(n *Node) { n.Password = "other" }},
		{"http auth", ProtocolHTTP, func(n *Node) { n.Username = "other" }},
		{"ss method", ProtocolShadowsocks, func(n *Node) { n.Method = "aes-128-gcm" }},
		{"vmess alter id", ProtocolVMess, func(n *Node) { n.AlterID = 16 }},
		{"vmess cipher", ProtocolVMess, func(n *Node) { n.Security = "none" }},
		{"trojan sni", ProtocolTrojan, func(n *Node) { n.TLS.ServerName = "route-b.example" }},
		{"hy2 sni", ProtocolHysteria2, func(n *Node) { n.TLS.ServerName = "route-b.example" }},
		{"hy2 ports", ProtocolHysteria2, func(n *Node) { n.Ports = "20000-20010" }},
		{"hy2 interval", ProtocolHysteria2, func(n *Node) { n.HopInterval = "15" }},
		{"hy2 obfs", ProtocolHysteria2, func(n *Node) { n.Obfs = "salamander" }},
		{"hy2 obfs password", ProtocolHysteria2, func(n *Node) { n.ObfsPassword = "other" }},
		{"hy2 pin", ProtocolHysteria2, func(n *Node) { n.PinSHA256 = "synthetic-pin" }},
		{"hy2 up", ProtocolHysteria2, func(n *Node) { n.UpMbps = 10 }},
		{"hy2 down", ProtocolHysteria2, func(n *Node) { n.DownMbps = 20 }},
		{"wg psk", ProtocolWireGuard, func(n *Node) { n.WireGuard.PresharedKey = "other" }},
		{"wg address", ProtocolWireGuard, func(n *Node) { n.WireGuard.Address = "10.0.0.3/32" }},
		{"wg allowed ips", ProtocolWireGuard, func(n *Node) { n.WireGuard.AllowedIPs = "10.0.0.0/24" }},
		{"wg dns", ProtocolWireGuard, func(n *Node) { n.WireGuard.DNSServers = []string{"192.0.2.53"} }},
		{"wg mtu", ProtocolWireGuard, func(n *Node) { n.WireGuard.MTU = 1280 }},
		{"wg keepalive", ProtocolWireGuard, func(n *Node) { n.WireGuard.PersistentKeepalive = 25 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := Node{Protocol: tc.protocol, Server: "relay.example", Port: 443,
				UUID: "synthetic-uuid", Username: "user", Password: "synthetic-password",
				TLS:       TLSOptions{Enabled: true, ServerName: "route-a.example"},
				WireGuard: &WireGuardConfig{PrivateKey: "synthetic-private-key", PeerPublicKey: "synthetic-peer-key"}}
			other := base
			wg := *base.WireGuard
			other.WireGuard = &wg
			tc.mutate(&other)
			if base.IdentityKey() == other.IdentityKey() {
				t.Fatal("different protocol options were treated as one import")
			}
			for _, secret := range []string{base.UUID, base.Password, base.WireGuard.PrivateKey} {
				if strings.Contains(base.IdentityKey(), secret) {
					t.Fatal("identity exposes a credential")
				}
			}
		})
	}
}

func TestNodeIdentityKeyDefaultsAndInactiveFields(t *testing.T) {
	for _, protocol := range []string{ProtocolVLESS, ProtocolVMess, ProtocolTrojan, ProtocolHysteria2, ProtocolSOCKS5, ProtocolHTTP, ProtocolShadowsocks} {
		t.Run(protocol, func(t *testing.T) {
			base := Node{Protocol: protocol, Server: "relay.example", Port: 443, UUID: "synthetic", Password: "secret"}
			other := base
			other.Transport.Network = "tcp"
			other.TLS.ALPN = []string{}
			other.TLS.RealitySpiderX = "/share-only"
			if protocol == ProtocolVMess {
				other.Security = "auto"
			}
			if protocol == ProtocolTrojan || protocol == ProtocolHysteria2 {
				other.TLS.Enabled = true
			}
			if base.IdentityKey() != other.IdentityKey() {
				t.Fatal("equivalent defaults changed import identity")
			}
		})
	}
	base := Node{Protocol: ProtocolSOCKS5, Server: "relay.example", Port: 1080}
	other := base
	other.UUID, other.Method, other.ObfsPassword = "stale-uuid", "stale-method", "stale-obfs"
	other.TLS.ServerName, other.Transport.Host = "stale.example", "stale.example"
	if base.IdentityKey() != other.IdentityKey() {
		t.Fatal("inactive protocol fields bypassed duplicate protection")
	}
	other = base
	base.Password, other.Password = "secret", " secret "
	if base.IdentityKey() == other.IdentityKey() {
		t.Fatal("significant password whitespace was discarded")
	}
}
