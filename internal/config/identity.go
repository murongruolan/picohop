package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// IdentityKey identifies a remote connection, not merely an account on a relay.
// SNI, transport routing and protocol options can select different exits even
// with identical server/port/credentials. Local state never participates.
func (n Node) IdentityKey() string {
	remote := n.identityAccount()
	switch remote.Protocol {
	case ProtocolVMess, ProtocolVLESS, ProtocolTrojan:
		remote.TLS, remote.Transport = n.TLS, n.Transport
		remote.TLS.RealitySpiderX = "" // Share-link metadata, not used by the engine.
		if len(remote.TLS.ALPN) == 0 {
			remote.TLS.ALPN = nil
		}
		remote.Transport.Network = strings.ToLower(strings.TrimSpace(remote.Transport.Network))
		if remote.Transport.Network == "" {
			remote.Transport.Network = "tcp"
		}
		if remote.Protocol == ProtocolTrojan {
			remote.TLS.Enabled = true // Mandatory TLS; the stored switch is ignored.
		}
		if remote.Protocol == ProtocolVMess {
			remote.AlterID, remote.Security = n.AlterID, strings.ToLower(strings.TrimSpace(n.Security))
			if remote.Security == "" {
				remote.Security = "auto"
			}
		}
		if remote.Protocol == ProtocolVLESS {
			remote.Flow = n.Flow
		}
	case ProtocolTsubasa:
		remote.TsubasaIP, remote.TsubasaObfs = n.TsubasaIP, n.TsubasaPrefix()
	case ProtocolHysteria2:
		remote.TLS.ServerName, remote.TLS.AllowInsecure = n.TLS.ServerName, n.TLS.AllowInsecure
		remote.Obfs, remote.PinSHA256 = n.Obfs, n.PinSHA256
		remote.Ports, remote.HopInterval = n.Ports, n.HopInterval
		remote.UpMbps, remote.DownMbps = n.UpMbps, n.DownMbps
	case ProtocolWireGuard:
		if n.WireGuard != nil {
			wg := *n.WireGuard
			if len(wg.DNSServers) == 0 {
				wg.DNSServers = nil
			}
			remote.WireGuard = &wg
		}
	}
	return identityDigest(remote)
}

// SubscriptionAccountKey is ONLY a conservative refresh fallback. It must never
// be used to deduplicate: one relay account can contain multiple distinct routes.
// Callers may reuse local state only when both old and incoming account groups
// contain exactly one route; exact IdentityKey matches always take priority.
func (n Node) SubscriptionAccountKey() string {
	return identityDigest(n.identityAccount())
}

func (n Node) identityAccount() Node {
	remote := Node{
		Protocol: strings.ToLower(strings.TrimSpace(n.Protocol)),
		Server:   strings.ToLower(strings.TrimSpace(n.Server)),
		Port:     n.Port,
	}
	switch remote.Protocol {
	case ProtocolSOCKS5, ProtocolHTTP:
		remote.Username, remote.Password = n.Username, n.Password
	case ProtocolVMess, ProtocolVLESS:
		remote.UUID = n.UUID
	case ProtocolShadowsocks:
		remote.Method, remote.Password = n.Method, n.Password
	case ProtocolTrojan, ProtocolTsubasa:
		remote.Password = n.Password
	case ProtocolHysteria2:
		remote.Password, remote.ObfsPassword = n.Password, n.ObfsPassword
	case ProtocolWireGuard:
		if n.WireGuard != nil {
			remote.WireGuard = &WireGuardConfig{
				PrivateKey: n.WireGuard.PrivateKey, PeerPublicKey: n.WireGuard.PeerPublicKey,
				PresharedKey: n.WireGuard.PresharedKey,
			}
		}
	}
	return remote
}

func identityDigest(remote Node) string {
	// Only JSON-safe configuration values enter the projection. JSON framing also
	// prevents delimiter ambiguity in passwords/paths; the key contains no secrets.
	data, _ := json.Marshal(remote)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}
