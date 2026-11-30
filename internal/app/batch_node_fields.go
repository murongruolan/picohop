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
	if batchV2RayVariant(n) == "" {
		return batchPolicy{}
	}
	choices := []string{"tcp", "ws", "grpc"}
	switch n.Protocol {
	case config.ProtocolVMess:
		choices = append(choices, "http", "httpupgrade")
	case config.ProtocolVLESS:
		if strings.TrimSpace(n.Flow) != "" {
			return batchPolicy{} // Vision is TCP only; there is no meaningful transport edit.
		}
		choices = append(choices, "http", "httpupgrade", "xhttp")
		if n.TLS.EnabledReality() {
			// WebSocket and HTTPUpgrade use mihomo's WS TLS path, not Reality.
			choices = slices.DeleteFunc(choices, batchWebSocket)
		}
		if batchXHTTPVersion(n) == "h3" && (!n.TLS.Enabled || n.TLS.EnabledReality() ||
			batchTransport(n) != "xhttp" && n.FrontKind() != config.FrontDirect) {
			choices = slices.DeleteFunc(choices, func(c string) bool { return c == "xhttp" })
		}
	case config.ProtocolTrojan:
	default:
		return batchPolicy{}
	}
	// Imported h2 has a legacy mapping that does not use the entered h2 opts.
	if !slices.Contains(choices, batchTransport(n)) {
		return batchPolicy{}
	}
	meaning := "transport/" + batchTLSMode(n)
	if slices.Contains(choices, "xhttp") {
		meaning += "/xhttp-" + batchXHTTPVersion(n)
	}
	return batchPolicy{meaning, batchOptions(choices...)}
}

func batchXHTTPVersion(n config.Node) string {
	var selected string
	for _, p := range n.TLS.ALPN {
		if p = strings.TrimSpace(p); p != "" {
			if selected != "" {
				return "h2"
			}
			selected = p
		}
	}
	if selected != "" {
		switch selected {
		case "h3":
			return "h3"
		case "http/1.1":
			return "h1"
		}
	}
	return "h2"
}

func batchTLSMode(n config.Node) string {
	if n.Protocol == config.ProtocolVLESS && strings.TrimSpace(n.Flow) != "" {
		if n.TLS.EnabledReality() {
			return "reality-vision"
		}
		return "vision"
	}
	if n.Protocol == config.ProtocolVLESS && n.TLS.EnabledReality() {
		return "reality"
	}
	if n.TLS.Enabled {
		return "tls"
	}
	return "plain"
}

func batchV2RayVariant(n config.Node) string {
	if !batchV2Ray(n) || n.Protocol == config.ProtocolVLESS && !n.TLS.Enabled &&
		(strings.TrimSpace(n.TLS.RealityPublicKey) != "" || strings.TrimSpace(n.Flow) != "") {
		return ""
	}
	network, mode := batchTransport(n), batchTLSMode(n)
	if strings.HasSuffix(mode, "vision") && network != "tcp" || mode == "reality" && batchWebSocket(network) {
		return ""
	}
	switch network {
	case "tcp":
	case "grpc", "ws":
		if n.Protocol == config.ProtocolTrojan {
			network = "trojan-" + network
		}
	case "http", "httpupgrade", "xhttp":
		if n.Protocol == config.ProtocolTrojan {
			return ""
		}
		if network == "xhttp" {
			version := batchXHTTPVersion(n)
			if n.Protocol != config.ProtocolVLESS || version == "h3" && mode != "tls" {
				return ""
			}
			network += "-" + version
		}
	default:
		return ""
	}
	return network + "/" + mode
}

func batchWebSocket(network string) bool { return network == "ws" || network == "httpupgrade" }

func batchTransportText(n config.Node) batchPolicy {
	switch batchTransport(n) {
	case "ws", "http", "httpupgrade", "xhttp":
		return batchPolicy{meaning: batchV2RayVariant(n)}
	}
	return batchPolicy{}
}

func batchHost(n config.Node) batchPolicy {
	p := batchTransportText(n)
	if p.meaning != "" && n.Protocol == config.ProtocolVLESS && !n.TLS.Enabled && batchWebSocket(batchTransport(n)) {
		p.meaning += "/random-host-fallback"
	}
	return p
}

func batchPath(n config.Node) batchPolicy {
	p := batchTransportText(n)
	if p.meaning != "" && n.Protocol == config.ProtocolVLESS && batchTransport(n) == "http" {
		p.meaning += "/explicit-empty-path"
	}
	return p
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
		if strings.TrimSpace(n.PinSHA256) != "" {
			return batchPolicy{meaning: "pinned-sni"}
		}
		return batchPolicy{meaning: "sni"}
	}
	variant := batchV2RayVariant(n)
	if variant == "" {
		return batchPolicy{}
	}
	if variant == "tcp/tls" {
		return batchPolicy{meaning: "sni"}
	}
	if batchTransportText(n).meaning != "" && strings.TrimSpace(n.Transport.Host) == "" {
		variant += "/also-host"
	}
	return batchPolicy{meaning: "sni/" + variant}
}

func batchFingerprint(n config.Node) batchPolicy {
	variant := batchV2RayVariant(n)
	if !batchV2RayTLS(n) || variant == "" || batchTransport(n) == "grpc" ||
		strings.HasPrefix(variant, "xhttp-h3/") {
		return batchPolicy{}
	}
	choices := batchOptions(config.UTLSFingerprints()...)
	if n.Protocol == config.ProtocolTrojan && variant == "tcp/tls" {
		variant = "trojan-" + variant
	}
	if n.Protocol == config.ProtocolVLESS && n.TLS.EnabledReality() {
		return batchPolicy{"utls/" + variant, choices}
	}
	return batchPolicy{"utls/" + variant, append([]BatchNodeOption{{"", "不使用"}}, choices...)}
}

func batchALPN(n config.Node) batchPolicy {
	if !batchV2RayTLS(n) || batchV2RayVariant(n) != "tcp/tls" ||
		(n.TLS.Fingerprint != "" && n.TLS.Fingerprint != "none") {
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
	} else if batchV2RayTLS(n) && !(n.Protocol == config.ProtocolVLESS && n.TLS.EnabledReality()) {
		if variant := batchV2RayVariant(n); variant != "" {
			if variant != "tcp/tls" {
				return batchPolicy{meaning: "verify/" + variant}
			}
			return batchPolicy{meaning: "verify"}
		}
	}
	return batchPolicy{}
}

func batchTLSToggle(n config.Node) batchPolicy {
	if n.Protocol != config.ProtocolVMess && n.Protocol != config.ProtocolVLESS ||
		n.Protocol == config.ProtocolVLESS && (strings.TrimSpace(n.TLS.RealityPublicKey) != "" || strings.TrimSpace(n.Flow) != "") ||
		batchV2RayVariant(n) == "" || batchTransport(n) == "xhttp" && batchXHTTPVersion(n) == "h3" {
		return batchPolicy{}
	}
	meaning := batchTransport(n)
	if batchWebSocket(meaning) {
		meaning += "/" + n.Protocol // Plain VLESS has a different Host fallback.
	}
	return batchPolicy{meaning: meaning}
}

func batchRealityVariant(n config.Node) batchPolicy {
	if n.Protocol == config.ProtocolVLESS && n.TLS.EnabledReality() {
		return batchPolicy{meaning: batchV2RayVariant(n)}
	}
	return batchPolicy{}
}

func batchFlow(n config.Node) batchPolicy {
	if n.Protocol != config.ProtocolVLESS || !n.TLS.Enabled || batchTransport(n) != "tcp" {
		return batchPolicy{}
	}
	meaning := "flow/tls"
	if n.TLS.EnabledReality() {
		meaning = "flow/reality"
	}
	return batchPolicy{meaning, []BatchNodeOption{{"", "不使用"}, {"xtls-rprx-vision", "xtls-rprx-vision"}}}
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
	batchAlways          = batchWhen(func(config.Node) bool { return true })
	batchHy2             = batchWhen(batchProtocol(config.ProtocolHysteria2))
	batchVMess           = batchWhen(batchProtocol(config.ProtocolVMess))
	batchWG              = batchWhen(func(n config.Node) bool { return n.Protocol == config.ProtocolWireGuard && n.WireGuard != nil })
	batchRealityKeyField = func() batchFieldSpec {
		field := batchField("tls.realityPublicKey", "公钥 pbk", "text", "",
			func(n *config.Node) *string { return &n.TLS.RealityPublicKey }, batchRealityVariant, batchRealityKey)
		field.field.Required = true
		return field
	}()
	batchTransportField = func() batchFieldSpec {
		field := batchField("transport.network", "网络", "select", "",
			func(n *config.Node) *string { return &n.Transport.Network }, batchTransportPolicy, func(value string) error {
				if value == "" || value != strings.ToLower(strings.TrimSpace(value)) {
					return fmt.Errorf("请选择有效的传输网络")
				}
				return nil
			})
		field.value = func(n config.Node) any { return batchTransport(n) }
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
		batchTransportField,
		batchField("transport.serviceName", "服务名", "text", "gRPC serviceName",
			func(n *config.Node) *string { return &n.Transport.ServiceName }, func(n config.Node) batchPolicy {
				if batchTransport(n) == "grpc" {
					return batchPolicy{meaning: batchV2RayVariant(n)}
				}
				return batchPolicy{}
			}, nil),
		batchField("transport.path", "路径", "text", "/path",
			func(n *config.Node) *string { return &n.Transport.Path }, batchPath, nil),
		batchField("transport.host", "Host", "text", "留空则跟随 TLS 配置",
			func(n *config.Node) *string { return &n.Transport.Host }, batchHost, nil),
	}},
	{"TLS", true, []batchFieldSpec{
		batchField("tls.enabled", "启用 TLS", "boolean", "",
			func(n *config.Node) *bool { return &n.TLS.Enabled }, batchTLSToggle, nil),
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
			func(n *config.Node) *string { return &n.TLS.RealityShortID }, batchRealityVariant, batchRealityShortID),
		batchField("tls.realitySupportMlkem768", "支持 X25519MLKEM768", "boolean", "",
			func(n *config.Node) *bool { return &n.TLS.RealitySupportMLKEM768 }, batchRealityVariant, nil),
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
			func(n *config.Node) *string { return &n.Flow }, batchFlow, nil),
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
			func(n *config.Node) *string { return &n.HopInterval }, batchWhen(func(n config.Node) bool {
				return n.Protocol == config.ProtocolHysteria2 && strings.TrimSpace(n.Ports) != "" && config.ValidatePortRanges(n.Ports) == nil
			}), config.ValidateHopInterval),
	}},
	{"WireGuard", true, []batchFieldSpec{
		batchField("wireguard.allowedIPs", "允许 IP", "text", "0.0.0.0/0, ::/0",
			func(n *config.Node) *string { return &n.WireGuard.AllowedIPs }, batchWG, batchAllowedIPs),
		batchField("wireguard.persistentKeepalive", "持续保活（秒）", "integer", "0 = 不保活",
			func(n *config.Node) *int { return &n.WireGuard.PersistentKeepalive }, batchWG, batchRange(0, 65535)),
		batchField("wireguard.mtu", "MTU", "integer", "0 = 默认 1420",
			func(n *config.Node) *int { return &n.WireGuard.MTU }, batchWG, batchMTU),
	}},
	// Shadowsocks cipher changes can require a new password/key (especially SIP022).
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
