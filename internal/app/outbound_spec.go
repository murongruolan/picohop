package app

import (
	"crypto/sha256"
	"encoding/json"

	"github.com/murongruolan/picohop/internal/config"
)

func effectiveFront(f config.Front) config.Front {
	if f.Type == config.FrontTypeDirect {
		return config.Front{Type: f.Type, TimeoutMs: f.Timeout()}
	}
	f.TimeoutMs = f.Timeout()
	return f
}

func listenerAuthFingerprint(username, password string) [32]byte {
	data, _ := json.Marshal([2]string{username, password})
	return sha256.Sum256(data)
}

// Runtime identity also includes the resolved front and its error state, unlike
// import identity. Names, local ports, and statistics do not affect this exit.
func outboundFingerprint(n config.Node, front config.Front, frontErr error) [32]byte {
	remote := config.Node{Protocol: n.Protocol, Server: n.Server, Port: n.Port}
	switch n.Protocol {
	case config.ProtocolHTTP, config.ProtocolSOCKS5:
		remote.Username, remote.Password = n.Username, n.Password
	case config.ProtocolWireGuard:
		remote.WireGuard = n.WireGuard
	case config.ProtocolShadowsocks:
		remote.Method, remote.Password = n.Method, n.Password
	case config.ProtocolTsubasa:
		remote.Password, remote.TsubasaIP, remote.TsubasaObfs = n.Password, n.TsubasaIP, n.TsubasaPrefix()
	case config.ProtocolHysteria2:
		remote.Password, remote.PinSHA256 = n.Password, n.PinSHA256
		remote.Obfs, remote.ObfsPassword = n.Obfs, n.ObfsPassword
		remote.UpMbps, remote.DownMbps = n.UpMbps, n.DownMbps
		remote.Ports, remote.HopInterval = n.Ports, n.HopInterval
		remote.TLS.ServerName, remote.TLS.AllowInsecure = n.TLS.ServerName, n.TLS.AllowInsecure
	case config.ProtocolVMess, config.ProtocolVLESS, config.ProtocolTrojan:
		remote.UUID, remote.Password = n.UUID, n.Password
		remote.AlterID, remote.Security, remote.Flow = n.AlterID, n.Security, n.Flow
		remote.TLS, remote.Transport = n.TLS, n.Transport
		remote.TLS.RealitySpiderX = "" // Only used by share links.
	}
	v := struct {
		Remote       config.Node
		Front        config.Front
		MissingFront bool
	}{remote, effectiveFront(front), frontErr != nil}
	// This projection contains only JSON-safe configuration values, not measurements.
	data, _ := json.Marshal(v)
	return sha256.Sum256(data)
}
