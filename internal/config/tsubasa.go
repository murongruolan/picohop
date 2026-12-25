package config

import (
	"errors"
	"net/netip"
	"strings"
	"unicode"
	"unicode/utf8"
)

func (n Node) TsubasaPrefix() string {
	if n.TsubasaObfs == "" {
		return "tls"
	}
	return n.TsubasaObfs
}

func (n Node) ValidateTsubasa() error {
	if n.Front != FrontDirect {
		return errors.New("Tsubasa 纯代理模式不支持前置，请选择直连")
	}
	if n.Server == "" || strings.ContainsAny(n.Server, "/@?#=,[]\\") || strings.IndexFunc(n.Server, unicode.IsSpace) >= 0 || strings.IndexFunc(n.Server, unicode.IsControl) >= 0 || n.Port < 1 || n.Port > 65535 {
		return errors.New("Tsubasa 服务器地址或端口无效")
	}
	if strings.Contains(n.Server, ":") {
		if _, err := netip.ParseAddr(n.Server); err != nil {
			return errors.New("Tsubasa IPv6 地址无效")
		}
	}
	if strings.TrimSpace(n.Password) == "" || !utf8.ValidString(n.Password) || strings.IndexFunc(n.Password, unicode.IsControl) >= 0 {
		return errors.New("Tsubasa 密码不能为空或含控制字符")
	}
	if n.TsubasaIP != "" {
		if p, err := netip.ParsePrefix(n.TsubasaIP); err != nil || !p.Addr().Is4() {
			return errors.New("Tsubasa ip 应为 IPv4 CIDR")
		}
	}
	if p := n.TsubasaPrefix(); p != "tls" && p != "none" {
		return errors.New("Tsubasa obfs 仅支持 tls / none")
	}
	return nil
}
