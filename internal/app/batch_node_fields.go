package app

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/murongruolan/picohop/internal/config"
)

type BatchNodeOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type BatchNodeField struct {
	Key         string            `json:"key"`
	Section     string            `json:"section"`
	Label       string            `json:"label"`
	Kind        string            `json:"kind"`
	Placeholder string            `json:"placeholder,omitempty"`
	Options     []BatchNodeOption `json:"options,omitempty"`
	Required    bool              `json:"required,omitempty"`
	Mixed       bool              `json:"mixed"`
	Value       any               `json:"value"`
}

type batchPolicy struct {
	meaning string
	options []BatchNodeOption
}

type batchFieldSpec struct {
	field  BatchNodeField
	policy func(config.Node) batchPolicy
	value  func(config.Node) any
	write  func(*config.Node, json.RawMessage) error
}

func batchField[T any](key, label, kind, placeholder string, ptr func(*config.Node) *T,
	policy func(config.Node) batchPolicy, validate func(T) error) batchFieldSpec {
	return batchFieldSpec{
		field:  BatchNodeField{Key: key, Label: label, Kind: kind, Placeholder: placeholder},
		policy: policy,
		value:  func(n config.Node) any { return *ptr(&n) },
		write: func(n *config.Node, raw json.RawMessage) error {
			var value *T
			if err := json.Unmarshal(raw, &value); err != nil || value == nil {
				return fmt.Errorf("请填写有效值")
			}
			if validate != nil {
				if err := validate(*value); err != nil {
					return err
				}
			}
			*ptr(n) = *value
			return nil
		},
	}
}

func batchOptions(values ...string) []BatchNodeOption {
	out := make([]BatchNodeOption, 0, len(values))
	for _, v := range values {
		out = append(out, BatchNodeOption{Value: v, Label: v})
	}
	return out
}

func batchWhen(ok func(config.Node) bool, choices ...BatchNodeOption) func(config.Node) batchPolicy {
	return func(n config.Node) batchPolicy {
		if ok(n) {
			return batchPolicy{"same", choices}
		}
		return batchPolicy{}
	}
}

func batchProtocol(protocol string) func(config.Node) bool {
	return func(n config.Node) bool { return n.Protocol == protocol }
}

func batchRange(minimum, maximum int) func(int) error {
	return func(v int) error {
		if v < minimum || v > maximum {
			return fmt.Errorf("请输入 %d–%d 之间的整数", minimum, maximum)
		}
		return nil
	}
}

func batchTransport(n config.Node) string {
	if network := strings.ToLower(strings.TrimSpace(n.Transport.Network)); network != "" {
		return network
	}
	return "tcp"
}

func batchTransportPolicy(n config.Node) batchPolicy {
	// The single-node picker uses a shared list, but the outbound adapters do not.
	choices := []string{"tcp", "ws", "grpc"}
	switch n.Protocol {
	case config.ProtocolVMess:
		choices = append(choices, "http", "httpupgrade")
	case config.ProtocolVLESS:
		if n.Flow != "" {
			return batchPolicy{"transport", batchOptions("tcp")}
		}
		choices = append(choices, "http", "httpupgrade", "xhttp")
	case config.ProtocolTrojan:
	default:
		return batchPolicy{}
	}
	return batchPolicy{"transport", batchOptions(choices...)}
}

func batchTransportText(n config.Node) batchPolicy {
	switch network := batchTransport(n); network {
	case "ws":
		if batchV2Ray(n) && n.Flow == "" {
			return batchPolicy{meaning: network}
		}
	case "http", "httpupgrade":
		if n.Protocol == config.ProtocolVMess || n.Protocol == config.ProtocolVLESS && n.Flow == "" {
			return batchPolicy{meaning: network}
		}
	case "xhttp":
		if n.Protocol == config.ProtocolVLESS && n.Flow == "" {
			return batchPolicy{meaning: network}
		}
	}
	return batchPolicy{}
}

func batchV2Ray(n config.Node) bool {
	switch n.Protocol {
	case config.ProtocolVLESS, config.ProtocolVMess, config.ProtocolTrojan:
		return true
	}
	return false
}

func batchV2RayTLS(n config.Node) bool {
	return n.TLS.Enabled && batchV2Ray(n)
}

func batchTLSName(n config.Node) batchPolicy {
	if !n.TLS.Enabled {
		return batchPolicy{}
	}
	if n.Protocol == config.ProtocolHysteria2 {
		return batchPolicy{meaning: "sni"}
	}
	if !batchV2RayTLS(n) {
		return batchPolicy{}
	}
	switch {
	case batchTransport(n) == "xhttp":
		return batchPolicy{meaning: "xhttp-sni"}
	case n.TLS.EnabledReality():
		return batchPolicy{meaning: "reality-sni"}
	case batchTransport(n) == "grpc":
		return batchPolicy{meaning: "grpc-sni"}
	case batchTransportText(n).meaning != "" && strings.TrimSpace(n.Transport.Host) == "":
		return batchPolicy{meaning: "sni-and-host"}
	case batchTransport(n) == "h2":
		return batchPolicy{}
	default:
		return batchPolicy{meaning: "sni"}
	}
}

func batchFingerprint(n config.Node) batchPolicy {
	if !batchV2RayTLS(n) || slices.Contains([]string{"grpc", "h2"}, batchTransport(n)) {
		return batchPolicy{}
	}
	choices := batchOptions(config.UTLSFingerprints()...)
	meaning := "utls"
	if batchTransport(n) == "xhttp" {
		meaning = "xhttp-utls"
	}
	if n.TLS.EnabledReality() {
		return batchPolicy{"reality-" + meaning, choices}
	}
	return batchPolicy{meaning, append([]BatchNodeOption{{"", "不使用"}}, choices...)}
}

func batchALPN(n config.Node) batchPolicy {
	if !batchV2RayTLS(n) || n.TLS.EnabledReality() || batchTransport(n) != "tcp" {
		return batchPolicy{}
	}
	meaning := "tls-alpn"
	if n.Protocol == config.ProtocolTrojan {
		meaning = "trojan-alpn" // An empty value uses a different outbound default.
	}
	return batchPolicy{meaning, batchOptions("http/1.1", "h2", "h3")}
}

func batchVerify(n config.Node) batchPolicy {
	if n.Protocol == config.ProtocolHysteria2 {
		if n.TLS.Enabled && strings.TrimSpace(n.PinSHA256) == "" {
			return batchPolicy{meaning: "verify"}
		}
	} else if batchV2RayTLS(n) && !n.TLS.EnabledReality() {
		switch batchTransport(n) {
		case "xhttp":
			return batchPolicy{meaning: "xhttp-verify"}
		case "tcp", "ws", "grpc", "http", "httpupgrade":
			return batchPolicy{meaning: "verify"}
		}
	}
	return batchPolicy{}
}

func batchPin(pin string) error {
	if strings.TrimSpace(pin) == "" {
		return nil
	}
	decoded, err := hex.DecodeString(strings.TrimSpace(strings.ReplaceAll(pin, ":", "")))
	if err != nil || len(decoded) != 32 {
		return fmt.Errorf("请输入 SHA-256 证书指纹（64 位十六进制）")
	}
	return nil
}

func batchALPNValues(protocols []string) error {
	for _, p := range protocols {
		if p != strings.TrimSpace(p) || len(p) < 1 || len(p) > 255 {
			return fmt.Errorf("每个 ALPN 值须为 1–255 字节，首尾不能有空格")
		}
	}
	return nil
}

func batchAllowedIPs(value string) error {
	for _, part := range strings.Split(value, ",") {
		if part = strings.TrimSpace(part); part != "" {
			if _, err := netip.ParsePrefix(part); err != nil {
				return fmt.Errorf("允许 IP 必须使用 CIDR，例如 10.0.0.0/24")
			}
		}
	}
	return nil
}

func batchRealityKey(value string) error {
	key, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(value))
	if err != nil || len(key) != 32 {
		return fmt.Errorf("请输入有效的 Reality 公钥")
	}
	return nil
}

func batchRealityShortID(value string) error {
	id, err := hex.DecodeString(strings.TrimSpace(value))
	if err != nil || len(id) > 8 {
		return fmt.Errorf("ShortId 应为最多 16 位、长度为偶数的十六进制")
	}
	return nil
}

func batchMTU(v int) error {
	if v == 0 {
		return nil
	}
	return batchRange(576, 9000)(v)
}

var (
	batchAlways  = batchWhen(func(config.Node) bool { return true })
	batchHy2     = batchWhen(batchProtocol(config.ProtocolHysteria2))
	batchVMess   = batchWhen(batchProtocol(config.ProtocolVMess))
	batchWG      = batchWhen(func(n config.Node) bool { return n.Protocol == config.ProtocolWireGuard && n.WireGuard != nil })
	batchReality = batchWhen(func(n config.Node) bool {
		return n.Protocol == config.ProtocolVLESS && n.TLS.EnabledReality()
	})
	batchRealityKeyField = func() batchFieldSpec {
		field := batchField("tls.realityPublicKey", "公钥 pbk", "text", "",
			func(n *config.Node) *string { return &n.TLS.RealityPublicKey }, batchReality, batchRealityKey)
		field.field.Required = true
		return field
	}()
	batchFrontField = batchField("front", "前置节点", "select", "",
		func(n *config.Node) *string { return &n.Front }, batchAlways, nil)
)

type batchFieldGroup struct {
	label   string
	managed bool // Subscription refresh replaces these fields.
	specs   []batchFieldSpec
}

// The batch whitelist is fail-closed: credentials, identity and local ports
// never round-trip. Equal labels alone are not evidence of compatibility.
var batchFieldGroups = []batchFieldGroup{
	{"链路", false, []batchFieldSpec{batchFrontField}},
	{"传输层", true, []batchFieldSpec{
		batchField("transport.network", "网络", "select", "",
			func(n *config.Node) *string { return &n.Transport.Network }, batchTransportPolicy, nil),
		batchField("transport.serviceName", "服务名", "text", "gRPC serviceName",
			func(n *config.Node) *string { return &n.Transport.ServiceName },
			batchWhen(func(n config.Node) bool { return batchV2Ray(n) && n.Flow == "" && batchTransport(n) == "grpc" }), nil),
		batchField("transport.path", "路径", "text", "/path",
			func(n *config.Node) *string { return &n.Transport.Path }, batchTransportText, nil),
		batchField("transport.host", "Host", "text", "留空则跟随 TLS 配置",
			func(n *config.Node) *string { return &n.Transport.Host }, batchTransportText, nil),
	}},
	{"TLS", true, []batchFieldSpec{
		batchField("tls.enabled", "启用 TLS", "boolean", "",
			func(n *config.Node) *bool { return &n.TLS.Enabled },
			batchWhen(func(n config.Node) bool {
				return n.Protocol == config.ProtocolVMess ||
					n.Protocol == config.ProtocolVLESS && strings.TrimSpace(n.TLS.RealityPublicKey) == "" && n.Flow == ""
			}), nil),
		batchField("tls.serverName", "SNI", "text", "留空则用服务器地址",
			func(n *config.Node) *string { return &n.TLS.ServerName }, batchTLSName, nil),
		batchField("tls.fingerprint", "指纹", "select", "",
			func(n *config.Node) *string { return &n.TLS.Fingerprint }, batchFingerprint, nil),
		batchField("tls.alpn", "ALPN", "tags", "选择或输入后按回车",
			func(n *config.Node) *[]string { return &n.TLS.ALPN }, batchALPN, batchALPNValues),
		batchField("tls.allowInsecure", "跳过校验", "boolean", "",
			func(n *config.Node) *bool { return &n.TLS.AllowInsecure }, batchVerify, nil),
	}},
	{"Reality", true, []batchFieldSpec{
		batchRealityKeyField,
		batchField("tls.realityShortId", "ShortId", "text", "",
			func(n *config.Node) *string { return &n.TLS.RealityShortID }, batchReality, batchRealityShortID),
		batchField("tls.realitySupportMlkem768", "支持 X25519MLKEM768", "boolean", "",
			func(n *config.Node) *bool { return &n.TLS.RealitySupportMLKEM768 }, batchReality, nil),
	}},
	{"VMess", true, []batchFieldSpec{
		batchField("alterId", "AlterId", "integer", "0",
			func(n *config.Node) *int { return &n.AlterID }, batchVMess, batchRange(0, 65535)),
		batchField("security", "加密方式", "select", "",
			func(n *config.Node) *string { return &n.Security },
			batchWhen(batchProtocol(config.ProtocolVMess), batchOptions(config.VMessSecurities()...)...), nil),
	}},
	{"VLESS", true, []batchFieldSpec{
		batchField("flow", "流控", "select", "",
			func(n *config.Node) *string { return &n.Flow },
			batchWhen(func(n config.Node) bool {
				return n.Protocol == config.ProtocolVLESS && n.TLS.Enabled && batchTransport(n) == "tcp"
			}, BatchNodeOption{"", "不使用"}, BatchNodeOption{"xtls-rprx-vision", "xtls-rprx-vision"}), nil),
	}},
	{"Hysteria2", true, []batchFieldSpec{
		batchField("upMbps", "上行 Mbps", "integer", "0 = 不限",
			func(n *config.Node) *int { return &n.UpMbps }, batchHy2, batchRange(0, 1<<31-1)),
		batchField("downMbps", "下行 Mbps", "integer", "0 = 不限",
			func(n *config.Node) *int { return &n.DownMbps }, batchHy2, batchRange(0, 1<<31-1)),
		batchField("obfs", "混淆", "select", "",
			func(n *config.Node) *string { return &n.Obfs }, batchWhen(func(n config.Node) bool {
				return n.Protocol == config.ProtocolHysteria2 && n.ObfsPassword != ""
			}, BatchNodeOption{"", "不使用混淆"}, BatchNodeOption{"salamander", "salamander"}, BatchNodeOption{"gecko", "gecko"}), nil),
		batchField("pinSHA256", "PinSHA256", "text", "留空则不固定证书",
			func(n *config.Node) *string { return &n.PinSHA256 }, batchHy2, batchPin),
		batchField("ports", "端口跳跃", "text", "例如 1000-2000,3000",
			func(n *config.Node) *string { return &n.Ports }, batchHy2, config.ValidatePortRanges),
	}},
	{"Hysteria2", false, []batchFieldSpec{
		batchField("hopInterval", "跳跃间隔", "text", "例如 15 或 5-10；留空用默认值",
			func(n *config.Node) *string { return &n.HopInterval }, batchHy2, config.ValidateHopInterval),
	}},
	{"WireGuard", true, []batchFieldSpec{
		batchField("wireguard.allowedIPs", "允许 IP", "text", "0.0.0.0/0, ::/0",
			func(n *config.Node) *string { return &n.WireGuard.AllowedIPs }, batchWG, batchAllowedIPs),
		batchField("wireguard.persistentKeepalive", "持续保活（秒）", "integer", "0 = 不保活",
			func(n *config.Node) *int { return &n.WireGuard.PersistentKeepalive }, batchWG, batchRange(0, 65535)),
		batchField("wireguard.mtu", "MTU", "integer", "0 = 默认 1420",
			func(n *config.Node) *int { return &n.WireGuard.MTU }, batchWG, batchMTU),
	}},
	{"其它", false, []batchFieldSpec{
		batchField("remark", "备注", "text", "最多 200 字",
			func(n *config.Node) *string { return &n.Remark }, batchAlways, func(s string) error {
				if utf8.RuneCountInString(s) > 200 {
					return fmt.Errorf("备注不能超过 200 字")
				}
				return nil
			}),
	}},
}
