package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/murongruolan/picohop/internal/config"
	"github.com/murongruolan/picohop/internal/proxy"
)

// TestNewMihomoFrontPlan 锁死"第一跳怎么走、哪些必须拒绝"。
//
// 【为什么这是本项目最不能接受的失败方式】MihomoUpstream 的出站只会连**节点自己的
// 服务器**。配了前置却不把这条连接交给前置，它就会从**本机 IP** 出去 —— 链式代理 /
// 住宅出口被绕开，而且完全静默（链路照样能通）。所以：配了前置必须**真的经前置**
// （装上 mihomoDialer），确实做不到的形态必须**拒绝启动**，两者都不许含糊。
func TestNewMihomoFrontPlan(t *testing.T) {
	directFront := config.Front{Type: config.FrontTypeDirect, TimeoutMs: 10000}
	globalSocks := config.Front{Type: config.FrontTypeSocks5, Host: "127.0.0.1", Port: 10808, TimeoutMs: 10000}
	httpFront := config.Front{Type: config.FrontTypeHTTP, Host: "127.0.0.1", Port: 8080, TimeoutMs: 10000}

	vless := func(front string) config.Node {
		return config.Node{
			ID: "n1", Name: "测试节点", Protocol: config.ProtocolVLESS,
			Server: "1.2.3.4", Port: 443, UUID: "11111111-2222-3333-4444-555555555555",
			Front: front,
		}
	}

	t.Run("直连（含空值/空白/零值前置）放行，且不装拨号器", func(t *testing.T) {
		for _, c := range []struct {
			name  string
			node  config.Node
			front config.Front
		}{
			{"前置为空 + 显式直连", vless(""), directFront},
			{"前置是纯空白 + 显式直连", vless("   "), directFront},
			{"前置为空 + 零值 Front（没给前置信息）", vless(""), config.Front{}},
			{"节点选全局前置、而全局前置本身就是 direct（等效直连）", vless(config.FrontGlobal), directFront},
		} {
			up, err := NewMihomo(c.node, c.front, nil)
			if err != nil {
				t.Fatalf("%s：直连形态不该被拒，实际 %v", c.name, err)
			}
			if mu := up.(*MihomoUpstream); mu.dialer != nil {
				t.Errorf("%s：直连时不该装经前置的拨号器（那会让 mihomo 自己的 "+
					"interface-name / routing-mark 等选项失效）", c.name)
			}
		}
	})

	t.Run("配了前置必须经前置：装上拨号器而不是拒绝", func(t *testing.T) {
		for _, c := range []struct {
			name  string
			node  config.Node
			front config.Front
		}{
			{"用全局前置", vless(config.FrontGlobal), globalSocks},
			{"全局前置类型残缺（空串 = 按 socks5 跑）", vless(config.FrontGlobal),
				config.Front{Host: "127.0.0.1", Port: 10808}},
			{"前置指向另一个节点", vless("node-b-id"), globalSocks},
			{"节点自称直连、调用方却递了非直连前置", vless(""), globalSocks},
			{"以另一个节点为前置（本地端口）", vless("node-b-id"),
				config.Front{Type: config.FrontTypeSocks5, Host: "127.0.0.1", Port: 10810}},
		} {
			up, err := NewMihomo(c.node, c.front, nil)
			if err != nil {
				t.Fatalf("%s：能经前置的节点不该被拒，实际 %v", c.name, err)
			}
			if mu := up.(*MihomoUpstream); mu.dialer == nil {
				t.Fatalf("%s：必须装上经前置的拨号器，否则会从本机 IP 静默直连", c.name)
			}
		}
	})

	t.Run("确实做不到的形态必须拒绝启动", func(t *testing.T) {
		hy2 := func(front string) config.Node {
			n := vless(front)
			n.Protocol = config.ProtocolHysteria2
			n.Password = "pw"
			n.UUID = ""
			n.TLS.Enabled = true
			n.TLS.ServerName = "sni.example.com"
			return n
		}
		for _, c := range []struct {
			name  string
			node  config.Node
			front config.Front
		}{
			{"节点前置指向另一个节点，解析出来却是直连（两边不一致）", vless("node-b-id"), directFront},
			{"Hysteria2 是纯 QUIC，而 HTTP 前置没有 UDP 转发", hy2(""), httpFront},
		} {
			up, err := NewMihomo(c.node, c.front, nil)
			if err == nil {
				t.Fatalf("%s：必须拒绝（否则会静默用本机 IP 直连），实际放行 %v", c.name, up)
			}
			msg := err.Error()
			for _, want := range []string{"拒绝", c.node.Name} {
				if !strings.Contains(msg, want) {
					t.Errorf("%s：错误信息要说到点子上，缺 %q：%s", c.name, want, msg)
				}
			}
		}
	})
}

// TestFrontedNodeStaysOnMihomo 走真注册链，锁死"配了前置的节点由 mihomo 自己经前置拨号"。
//
// A′ 之前这里断言的是"回退 sing-box"；前置在适配层里接通之后，正确行为变成
// **继续用 mihomo**（回退反而说明前置没接上）。而且 sing-box 已经摘除，
// 现在**没有任何回退可走** —— 这条测试同时守住"前置节点仍然被正常接住"。
// 只做构造不启动，所以不需要网络。
func TestFrontedNodeStaysOnMihomo(t *testing.T) {
	n := config.Node{
		ID: "n1", Name: "配了前置的节点", Protocol: config.ProtocolVLESS,
		Server: "1.2.3.4", Port: 443, UUID: "11111111-2222-3333-4444-555555555555",
		Front: "node-b-id",
	}
	up, err := proxy.NewUpstream(n, config.Front{
		Type: config.FrontTypeSocks5, Host: "127.0.0.1", Port: 10808, TimeoutMs: 10000,
	}, nil)
	if err != nil {
		t.Fatalf("配了前置的节点应当由 mihomo 经前置接住，实际报错 %v", err)
	}
	mu, ok := up.(*MihomoUpstream)
	if !ok {
		t.Fatalf("配了前置的节点必须走 mihomo（没有别的内核了），实际 %T", up)
	}
	if mu.dialer == nil {
		t.Fatal("必须装上经前置的拨号器，否则会从本机 IP 静默直连")
	}
}

// TestVlessOptionMapping 锁死"我们的节点 → mihomo vless 选项"的映射。
//
// 为什么值得单测：这是整条迁移里最容易错、错了又最难查的一环
// （症状是"节点连不上"，而原因可能只是 Host 放错了字段）。
// 纯函数 + 表驱动：不用起网络就能断言每个字段落对了地方。
//
// 其中三条是**实测/源码确认过的**，特别容易被写错：
//  1. mihomo 的 REALITY 必须显式给 client-fingerprint（否则报 uTLS 那句）；
//  2. HTTPOptions 没有 Host 字段，Host 要放进 Headers；
//  3. httpupgrade 在 mihomo 里复用 WSOpts（V2rayHttpUpgrade = true）；
//  4. h2 用 HTTP2Opts（Host 是数组），不是 HTTPOpts。
func TestVlessOptionMapping(t *testing.T) {
	base := func() config.Node {
		n := config.Node{
			ID: "n1", Name: "测试节点", Protocol: config.ProtocolVLESS,
			Server: "1.2.3.4", Port: 443, UUID: "11111111-2222-3333-4444-555555555555",
		}
		n.TLS.Enabled = true
		n.TLS.ServerName = "www.example.com"
		return n
	}

	t.Run("tcp 默认传输不写 transport 字段", func(t *testing.T) {
		o, err := vlessOption(base())
		if err != nil {
			t.Fatal(err)
		}
		if o.Network != "" {
			t.Fatalf("tcp 时 Network 应为空，实际 %q", o.Network)
		}
		if o.Server != "1.2.3.4" || o.Port != 443 || o.ServerName != "www.example.com" {
			t.Fatalf("基础字段映射错误：%+v", o)
		}
		if !o.TLS {
			t.Fatal("TLS 没传过去")
		}
	})

	t.Run("ws", func(t *testing.T) {
		n := base()
		n.Transport.Network = "ws"
		n.Transport.Path = "/p"
		n.Transport.Host = "cdn.example.com"
		o, err := vlessOption(n)
		if err != nil {
			t.Fatal(err)
		}
		if o.Network != "ws" || o.WSOpts.Path != "/p" {
			t.Fatalf("ws 映射错误：net=%q path=%q", o.Network, o.WSOpts.Path)
		}
		if got := o.WSOpts.Headers["Host"]; got != "cdn.example.com" {
			t.Fatalf("ws Host 应在 Headers[Host]，实际 %q", got)
		}
	})

	t.Run("grpc", func(t *testing.T) {
		n := base()
		n.Transport.Network = "grpc"
		n.Transport.ServiceName = "svc"
		o, err := vlessOption(n)
		if err != nil {
			t.Fatal(err)
		}
		if o.Network != "grpc" || o.GrpcOpts.GrpcServiceName != "svc" {
			t.Fatalf("grpc 映射错误：net=%q svc=%q", o.Network, o.GrpcOpts.GrpcServiceName)
		}
	})

	t.Run("http 伪装：Host 放 Headers 而不是 Host 字段", func(t *testing.T) {
		n := base()
		n.Transport.Network = "http"
		n.Transport.Path = "/h"
		n.Transport.Host = "h.example.com"
		o, err := vlessOption(n)
		if err != nil {
			t.Fatal(err)
		}
		if o.Network != "http" {
			t.Fatalf("http 的 network 应为 http，实际 %q", o.Network)
		}
		if len(o.HTTPOpts.Path) != 1 || o.HTTPOpts.Path[0] != "/h" {
			t.Fatalf("http Path 应是数组，实际 %v", o.HTTPOpts.Path)
		}
		if len(o.HTTPOpts.Headers["Host"]) != 1 || o.HTTPOpts.Headers["Host"][0] != "h.example.com" {
			t.Fatalf("http Host 应放 Headers[Host]（HTTPOptions 没有 Host 字段），实际 %v", o.HTTPOpts.Headers)
		}
	})

	t.Run("h2 用 HTTP2Opts", func(t *testing.T) {
		n := base()
		n.Transport.Network = "h2"
		n.Transport.Path = "/h2"
		n.Transport.Host = "h2.example.com"
		o, err := vlessOption(n)
		if err != nil {
			t.Fatal(err)
		}
		if o.Network != "http" { // mihomo 里 HTTP/2 也是 network="http"
			t.Fatalf("h2 的 network 应为 http，实际 %q", o.Network)
		}
		if o.HTTP2Opts.Path != "/h2" || len(o.HTTP2Opts.Host) != 1 || o.HTTP2Opts.Host[0] != "h2.example.com" {
			t.Fatalf("h2 映射错误：path=%q host=%v", o.HTTP2Opts.Path, o.HTTP2Opts.Host)
		}
	})

	t.Run("httpupgrade 复用 WSOpts（网络名必须是 ws）", func(t *testing.T) {
		n := base()
		n.Transport.Network = "httpupgrade"
		n.Transport.Path = "/u"
		n.Transport.Host = "u.example.com"
		o, err := vlessOption(n)
		if err != nil {
			t.Fatal(err)
		}
		// 【这条断言以前写的是 "httpupgrade" —— 把 bug 当成了期望值】
		// mihomo 的网络分支里没有这一档，写它等于"没有传输"：不发升级请求、直接把裸协议头
		// 发出去（036 轮在真服务器上抓包抓到的就是这个）。正确表达是 ws + V2rayHttpUpgrade。
		// 当初测试与实现来自同一个错误假设，所以它**从来没抓到过**这个问题。
		if o.Network != "ws" || o.WSOpts.Path != "/u" || !o.WSOpts.V2rayHttpUpgrade {
			t.Fatalf("httpupgrade 映射错误：net=%q path=%q flag=%v（网络名必须是 ws）",
				o.Network, o.WSOpts.Path, o.WSOpts.V2rayHttpUpgrade)
		}
	})

	t.Run("xhttp（本次迁移的起因）", func(t *testing.T) {
		n := base()
		n.Transport.Network = "xhttp"
		n.Transport.Path = "/63ffaa"
		n.Transport.Host = "www.amazon.com"
		o, err := vlessOption(n)
		if err != nil {
			t.Fatal(err)
		}
		if o.Network != "xhttp" || o.XHTTPOpts.Path != "/63ffaa" || o.XHTTPOpts.Host != "www.amazon.com" {
			t.Fatalf("xhttp 映射错误：net=%q path=%q host=%q", o.Network, o.XHTTPOpts.Path, o.XHTTPOpts.Host)
		}
	})

	t.Run("REALITY 缺指纹必须在构造前拦住", func(t *testing.T) {
		n := base()
		n.TLS.RealityPublicKey = "PUBKEY"
		n.TLS.RealityShortID = "abcd"
		// 故意不设 Fingerprint
		if _, err := vlessOption(n); err == nil {
			t.Fatal("REALITY 缺 client-fingerprint 应当报错，而不是发出去让 mihomo 报 uTLS 那句")
		}
	})

	t.Run("REALITY 带指纹正常映射", func(t *testing.T) {
		n := base()
		n.TLS.RealityPublicKey = "PUBKEY"
		n.TLS.RealityShortID = "abcd"
		n.TLS.Fingerprint = "chrome"
		o, err := vlessOption(n)
		if err != nil {
			t.Fatal(err)
		}
		if o.ClientFingerprint != "chrome" {
			t.Fatalf("指纹没传过去：%q", o.ClientFingerprint)
		}
		if o.RealityOpts.PublicKey != "PUBKEY" || o.RealityOpts.ShortID != "abcd" {
			t.Fatalf("RealityOpts 映射错误：%+v", o.RealityOpts)
		}
	})

	t.Run("REALITY：后量子密钥交换开关必须透传到 mihomo", func(t *testing.T) {
		// 【这条测试是为了一个真的把人挡住的缺陷】mihomo 的 `support-x25519mlkem768`
		// 在默认（false）时会**删掉** ClientHello 里的 X25519MLKEM768 key share
		// （component/tls/reality.go:58）。一部分新版 Xray REALITY 服务端只在收到
		// 这个 key share 时才认握手，客户端拿到的却是一句 `REALITY authentication failed`
		// —— 从这句话里看不出与"后量子"有任何关系。
		//
		// 实测（同一个服务端，唯一变量是这个布尔）：
		//	false → 143 ms ❌ REALITY authentication failed
		//	true  → 794 ms ✅ HTTP 200、拿到出口 IP
		//
		// 【反向验证】把 vlessOption 里 `SupportX25519MLKEM768:` 那一行删掉，这条立刻变红。
		n := base()
		// 公钥必须是**形状正确**的假值：mihomo 的 RealityOptions.Parse 会 base64url 解码
		// 并要求正好 32 字节，形状不对就构造不出出站（那样这条测试就验不到透传、
		// 只验到"公钥写错了"）。这一串是 0x00..0x1f 共 32 字节的 base64url 编码。
		const fakePubKey = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
		n.TLS.RealityPublicKey = fakePubKey
		n.TLS.RealityShortID = "abcd"
		n.TLS.Fingerprint = "chrome"

		// 默认（用户没打开）必须是 false —— 与 mihomo 自己的默认一致，不能替用户
		// 一刀切：实测里有服务端两个取值都行，而 mihomo 的源码注释明确写着这个
		// key share 对"旧 reality 服务端"不工作。
		o, err := vlessOption(n)
		if err != nil {
			t.Fatal(err)
		}
		if o.RealityOpts.SupportX25519MLKEM768 {
			t.Fatal("用户没打开时不该替他把后量子密钥交换打开（那会让只认旧握手的服务端失败）")
		}

		n.TLS.RealitySupportMLKEM768 = true
		o, err = vlessOption(n)
		if err != nil {
			t.Fatal(err)
		}
		if !o.RealityOpts.SupportX25519MLKEM768 {
			t.Fatal("节点打开了「支持 X25519MLKEM768」，但没透传给 mihomo —— " +
				"mihomo 会照样把它从 ClientHello 里删掉，症状是只有一句 " +
				"`REALITY authentication failed`，用户无从下手")
		}
		// 真的构造一遍：字段落位不等于 mihomo 收得下（它的 Parse 会校验公钥/ShortId 形状）。
		if _, err := buildMihomoOutbound(n, nil); err != nil {
			t.Fatalf("打开后量子开关的 REALITY 出站应当能构造出来，实际 %v", err)
		}
	})

	t.Run("必填缺失与未知传输都要明确报错", func(t *testing.T) {
		n := base()
		n.Server = ""
		if _, err := vlessOption(n); err == nil {
			t.Fatal("缺服务器地址应报错")
		}
		n = base()
		n.Port = 0
		if _, err := vlessOption(n); err == nil {
			t.Fatal("端口非法应报错")
		}
		n = base()
		n.UUID = ""
		if _, err := vlessOption(n); err == nil {
			t.Fatal("缺 UUID 应报错")
		}
		n = base()
		n.Transport.Network = "quic-unknown"
		if _, err := vlessOption(n); err == nil {
			t.Fatal("未知传输应报错")
		}
	})
}

// TestHTTPUpgradeMapsToWSWithFlag 是 036 轮真机测试抓出来的 bug 的回归测试。
//
// 【为什么值得单独一条】httpupgrade 在 mihomo 里不是"网络名"，而是"ws + 一个布尔"。
// 我们以前把 `Network` 直接写成了 `httpupgrade`，于是 mihomo 当成无传输处理、
// 直接把裸协议头发出去（真机抓包看到了），最后报的是一句
// `unexpected response version` —— 从错误信息完全看不出是传输映射错了。
//
// 这条测试同时钉住三件事：网络名必须是 ws、那个布尔必须为真、路径要传下去。
func TestHTTPUpgradeMapsToWSWithFlag(t *testing.T) {
	const uuid = "11111111-2222-3333-4444-555555555555"
	n := config.Node{
		ID: "hup", Name: "hup", Protocol: config.ProtocolVLESS,
		Server: "1.2.3.4", Port: 443, UUID: uuid,
		Transport: config.TransportOptions{Network: "httpupgrade", Path: "/hup", Host: "h.example.com"},
	}

	vo, err := vlessOption(n)
	if err != nil {
		t.Fatalf("vless+httpupgrade 选项映射失败：%v", err)
	}
	if vo.Network != "ws" {
		t.Fatalf("httpupgrade 的网络名必须是 ws（mihomo 没有 httpupgrade 这一档），实际 %q", vo.Network)
	}
	if !vo.WSOpts.V2rayHttpUpgrade {
		t.Fatal("httpupgrade 必须打开 WSOpts.V2rayHttpUpgrade，否则 mihomo 会按标准 WebSocket 握手")
	}
	if vo.WSOpts.Path != "/hup" {
		t.Fatalf("路径没传下去：%q", vo.WSOpts.Path)
	}

	// vmess 走同一个翻译函数，也要钉住
	mn := n
	mn.Protocol = config.ProtocolVMess
	mn.Security = "auto"
	mo, err := vmessOption(mn)
	if err != nil {
		t.Fatalf("vmess+httpupgrade 选项映射失败：%v", err)
	}
	if mo.Network != "ws" || !mo.WSOpts.V2rayHttpUpgrade {
		t.Fatalf("vmess+httpupgrade 同样必须是 ws + 标志，实际 network=%q flag=%v",
			mo.Network, mo.WSOpts.V2rayHttpUpgrade)
	}

	// 最后真的构造一遍：映射对了但不符 mihomo 的约束也会在这里炸出来
	for _, node := range []config.Node{n, mn} {
		if _, err := buildMihomoOutbound(node, nil); err != nil {
			t.Fatalf("%s+httpupgrade 出站应当能构造出来，实际 %v", node.Protocol, err)
		}
	}
}

// TestVmessSecurityFallsBackToAuto vmess 的加密方式为空时要兜成 auto。
//
// 【为什么】空值会让 mihomo 构造出站时报 `unsupported security type:` —— 一句看不出
// 是哪个字段的错。界面与分享链接解码端都兜了 auto，只有手写配置会踩到（036 轮的探针撞上了）。
func TestVmessSecurityFallsBackToAuto(t *testing.T) {
	n := config.Node{
		ID: "v", Name: "v", Protocol: config.ProtocolVMess,
		Server: "1.2.3.4", Port: 443, UUID: "11111111-2222-3333-4444-555555555555",
		// Security 故意留空
	}
	o, err := vmessOption(n)
	if err != nil {
		t.Fatalf("选项映射失败：%v", err)
	}
	if o.Cipher != "auto" {
		t.Fatalf("空的加密方式应当兜成 auto，实际 %q", o.Cipher)
	}
	if _, err := buildMihomoOutbound(n, nil); err != nil {
		t.Fatalf("Security 为空时也应当能构造出站，实际 %v", err)
	}
}

// TestMihomoSupportsIsHonest 守住那条规则："只声明已经实现的东西"。
//
// 第 3 轮这版的断言是"vmess/trojan/ss/hysteria2 还没接、不该声称支持"；
// 第 6 轮把它们实现了，那条断言随之过时 —— 但**意图不变**：
// 适配层没实现的协议必须当场拒绝，而不是等用户点了"激活"才发现没接。
func TestMihomoSupportsIsHonest(t *testing.T) {
	for _, p := range []string{
		config.ProtocolVLESS, config.ProtocolVMess, config.ProtocolTrojan,
		config.ProtocolShadowsocks, config.ProtocolHysteria2,
	} {
		if !mihomoSupports(p) {
			t.Errorf("%s 已经实现，必须放行", p)
		}
	}
	if mihomoSupports("nope-not-a-protocol") {
		t.Error("不认识的协议不该声称支持")
	}
}

func TestOtherProtocolOptions(t *testing.T) {
	t.Run("vmess：Security→Cipher、AlterID、传输 ws", func(t *testing.T) {
		n := config.Node{
			ID: "v", Name: "v", Protocol: config.ProtocolVMess,
			Server: "1.1.1.1", Port: 443, UUID: "uuid-1", AlterID: 64, Security: "auto",
		}
		n.TLS.Enabled = true
		n.TLS.ServerName = "sni.example.com"
		n.Transport.Network = "ws"
		n.Transport.Path = "/w"
		o, err := vmessOption(n)
		if err != nil {
			t.Fatal(err)
		}
		if o.Cipher != "auto" || o.AlterID != 64 {
			t.Fatalf("Cipher/AlterID 映射错误：cipher=%q alterID=%d", o.Cipher, o.AlterID)
		}
		if o.Network != "ws" || o.WSOpts.Path != "/w" {
			t.Fatalf("ws 映射错误：net=%q path=%q", o.Network, o.WSOpts.Path)
		}
	})

	t.Run("trojan：SNI 字段 + 传输白名单", func(t *testing.T) {
		n := config.Node{
			ID: "t", Name: "t", Protocol: config.ProtocolTrojan,
			Server: "t.example.com", Port: 443, Password: "pw",
		}
		n.TLS.ServerName = "sni.example.com"
		o, err := trojanOption(n)
		if err != nil {
			t.Fatal(err)
		}
		if o.SNI != "sni.example.com" || o.Password != "pw" {
			t.Fatalf("trojan 映射错误：sni=%q pw=%q", o.SNI, o.Password)
		}
		n.Transport.Network = "xhttp" // trojan 结构体没有这个选项
		if _, err := trojanOption(n); err == nil {
			t.Fatal("trojan + xhttp 应当明确报错，而不是静默忽略传输")
		}
	})

	t.Run("shadowsocks：Method→Cipher", func(t *testing.T) {
		n := config.Node{
			ID: "s", Name: "s", Protocol: config.ProtocolShadowsocks,
			Server: "s.example.com", Port: 8388, Password: "pw", Method: "aes-256-gcm",
		}
		o, err := shadowsocksOption(n)
		if err != nil {
			t.Fatal(err)
		}
		if o.Cipher != "aes-256-gcm" || o.Password != "pw" {
			t.Fatalf("ss 映射错误：cipher=%q pw=%q", o.Cipher, o.Password)
		}
	})

	t.Run("hysteria2：Up/Down 带单位、Obfs 透传", func(t *testing.T) {
		n := config.Node{
			ID: "h", Name: "h", Protocol: config.ProtocolHysteria2,
			Server: "h.example.com", Port: 443, Password: "pw",
			UpMbps: 100, DownMbps: 500, Obfs: "salamander", ObfsPassword: "op",
		}
		n.TLS.ServerName = "sni.example.com"
		o, err := hysteria2Option(n)
		if err != nil {
			t.Fatal(err)
		}
		if o.Up != "100 Mbps" || o.Down != "500 Mbps" {
			t.Fatalf("Up/Down 应当是带单位字符串，实际 up=%q down=%q", o.Up, o.Down)
		}
		if o.Obfs != "salamander" || o.ObfsPassword != "op" || o.SNI != "sni.example.com" {
			t.Fatalf("hysteria2 映射错误：%+v", o)
		}
	})

	t.Run("hysteria2：端口跳跃（Ports / HopInterval）透传且真的能构造出站", func(t *testing.T) {
		n := config.Node{
			ID: "h", Name: "h", Protocol: config.ProtocolHysteria2,
			Server: "h.example.com", Port: 443, Password: "pw",
			Ports: "1000-2000,3000", HopInterval: "5-10",
		}
		n.TLS.Enabled = true
		o, err := hysteria2Option(n)
		if err != nil {
			t.Fatal(err)
		}
		if o.Ports != "1000-2000,3000" || o.HopInterval != "5-10" {
			t.Fatalf("端口跳跃没透传：ports=%q hop=%q", o.Ports, o.HopInterval)
		}
		// 【为什么要连出站一起构造】"字段填上了"不等于"能跑"：这两个字符串是
		// **mihomo 自己解析**的（`utils.NewUnsignedRanges` / `utils.NewRange`），
		// 写法不对它会当场报错。这一句把"我们写的 DSL"与"它的解析器"绑在一起验证，
		// 比只比对字段值强得多 —— 上面 config 包的校验规则也是照它的限制抄的。
		if _, err := buildMihomoOutbound(n, nil); err != nil {
			t.Fatalf("带端口跳跃的 hysteria2 出站应当能构造出来，实际 %v", err)
		}
	})

	t.Run("hysteria2：PinSHA256 → 证书 pin（Fingerprint），不是 uTLS 指纹", func(t *testing.T) {
		// 【测试夹具一律用假值】真实节点的 pin 与凭据绝不进仓库（那是"哪个节点"的指纹）。
		// 这里只要是 32 字节 hex 就够 —— mihomo 的 pin 校验器只认这个形状。
		const pin = "aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899"
		n := config.Node{
			ID: "h", Name: "h", Protocol: config.ProtocolHysteria2,
			Server: "h.example.com", Port: 443, Password: "pw",
			PinSHA256: pin,
		}
		n.TLS.Enabled = true
		n.TLS.ServerName = "sni.example.com"
		// 同时给一个 uTLS 浏览器指纹：它**绝不能**落到证书 pin 那个字段上 ——
		// 这正是"证书 pin / client-fingerprint"最容易搞混的地方（hysteria2 的
		// 结构体里根本没有 ClientFingerprint，浏览器名喂给 Fingerprint 会被拒）。
		n.TLS.Fingerprint = "chrome"

		o, err := hysteria2Option(n)
		if err != nil {
			t.Fatal(err)
		}
		if o.Fingerprint != pin {
			t.Fatalf("证书 pin 没落到 Hysteria2Option.Fingerprint（实际 %q）；"+
				"少了它自签证书的 hysteria2 节点会报 x509 signed by unknown authority", o.Fingerprint)
		}
		if o.SkipCertVerify {
			t.Fatal("没开 allowInsecure 时不该跳过证书校验")
		}
		// 顺带把"这个字段真的是 sha256 pin"钉死：mihomo 会拿它去建 pin 校验器，
		// 形状不对（不是 32 字节 hex）当场构造失败。这一句同时防住"映射到
		// Certificate/PrivateKey（客户端证书）"这类改错字段的改法。
		if _, err := buildMihomoOutbound(n, nil); err != nil {
			t.Fatalf("带 pin 的 hysteria2 出站应当能构造出来，实际 %v", err)
		}
	})

	t.Run("hysteria2：allowInsecure → SkipCertVerify", func(t *testing.T) {
		n := config.Node{
			ID: "h2", Name: "h2", Protocol: config.ProtocolHysteria2,
			Server: "h.example.com", Port: 443, Password: "pw",
		}
		n.TLS.Enabled = true
		n.TLS.AllowInsecure = true

		o, err := hysteria2Option(n)
		if err != nil {
			t.Fatal(err)
		}
		if !o.SkipCertVerify {
			t.Fatal("「跳过校验」没往下传：用户勾了等于没勾，自签证书照样连不上")
		}
	})

	t.Run("没有 pin 时不许把 uTLS 指纹当成证书 pin", func(t *testing.T) {
		// 护栏：有人把映射改成 opt.Fingerprint = n.TLS.Fingerprint 的话，
		// mihomo 的 verifier 会因为 "chrome" 不是 32 字节 hex 而拒绝构造
		// （它专门为此提示改用 client-fingerprint）——这条测试就会红。
		n := config.Node{
			ID: "h3", Name: "h3", Protocol: config.ProtocolHysteria2,
			Server: "h.example.com", Port: 443, Password: "pw",
		}
		n.TLS.Enabled = true
		n.TLS.Fingerprint = "chrome"
		if _, err := buildMihomoOutbound(n, nil); err != nil {
			t.Fatalf("uTLS 指纹不该进证书 pin 字段，实际报错 %v", err)
		}
	})

	t.Run("五种协议都要被 mihomoSupports 放行", func(t *testing.T) {
		for _, p := range []string{
			config.ProtocolVLESS, config.ProtocolVMess, config.ProtocolTrojan,
			config.ProtocolShadowsocks, config.ProtocolHysteria2,
		} {
			if !mihomoSupports(p) {
				t.Fatalf("%s 已实现，应当放行", p)
			}
		}
	})
}

// TestTLSParamMappingAllTLSProtocols 锁死"带 TLS 的三个协议"的公共 TLS 字段落位。
//
// 【这一轮为什么会有这条测试】真机验证 trojan（`allowInsecure=1` + 自签证书）时，
// 出站构造成功、TCP 也通、SNI 也发出去了，却卡在
//
//	tls: failed to verify certificate: x509: certificate signed by unknown authority
//
// 归因实验（同一端点、**两次都用同一个假密码**，唯一变量是 SkipCertVerify）：
//
//	SkipCertVerify=false → 413ms 失败于上面那条证书错误
//	SkipCertVerify=true  → 387ms ✅ 拨号成功（TLS 握手已过）
//
// 证明卡点**只**在证书校验，与凭据无关 —— 也就是我们自己的映射缺口：
// `hysteria2Option` 在第 ⑲ 轮补过 `SkipCertVerify`，但 **vless / vmess / trojan
// 从来没把 `n.TLS.AllowInsecure` 传出去**（界面上勾了「跳过校验」等于没勾）。
//
// 【为什么表驱动 + 三个协议一起断言】这是一类**跨协议同类缺口**：只给 trojan 补上，
// 下次换个 vless 自签节点还会踩同一个坑。所以判据写成"凡是带 TLS 的协议都必须传"。
//
// 【反向验证】把任一协议的 `opt.SkipCertVerify = tlsSkipCertVerify(n)`
// 或 `opt.ALPN = tlsALPN(n)` 删掉，对应子测试立刻变红。
func TestTLSParamMappingAllTLSProtocols(t *testing.T) {
	// 夹具一律假值：真实节点的 SNI / 凭据绝不进仓库。
	vlessNode := func() config.Node {
		return config.Node{
			ID: "v", Name: "v", Protocol: config.ProtocolVLESS,
			Server: "v.example.com", Port: 443,
			UUID: "11111111-2222-3333-4444-555555555555",
		}
	}
	vmessNode := func() config.Node {
		return config.Node{
			ID: "m", Name: "m", Protocol: config.ProtocolVMess,
			Server: "m.example.com", Port: 443,
			UUID: "11111111-2222-3333-4444-555555555555", Security: "auto",
		}
	}
	trojanNode := func() config.Node {
		return config.Node{
			ID: "t", Name: "t", Protocol: config.ProtocolTrojan,
			Server: "t.example.com", Port: 443, Password: "fake-password",
		}
	}

	for _, c := range []struct {
		protocol string
		node     func() config.Node
		// skip / alpn / sni / fp 从映射结果里各取一个
		get func(config.Node) (skip bool, alpn []string, sni, fp string, err error)
	}{
		{"vless", vlessNode, func(n config.Node) (bool, []string, string, string, error) {
			o, err := vlessOption(n)
			return o.SkipCertVerify, o.ALPN, o.ServerName, o.ClientFingerprint, err
		}},
		{"vmess", vmessNode, func(n config.Node) (bool, []string, string, string, error) {
			o, err := vmessOption(n)
			return o.SkipCertVerify, o.ALPN, o.ServerName, o.ClientFingerprint, err
		}},
		{"trojan", trojanNode, func(n config.Node) (bool, []string, string, string, error) {
			o, err := trojanOption(n)
			return o.SkipCertVerify, o.ALPN, o.SNI, o.ClientFingerprint, err
		}},
	} {
		t.Run(c.protocol+"：allowInsecure → SkipCertVerify", func(t *testing.T) {
			// 先确认"没勾的时候不许跳过"——否则下面那条断言可能因为恒真而失去意义。
			n := c.node()
			_, _, _, _, err := c.get(n)
			if err != nil {
				t.Fatal(err)
			}
			if skip, _, _, _, _ := c.get(n); skip {
				t.Fatalf("%s：没开 allowInsecure 时不该跳过证书校验", c.protocol)
			}
			n.TLS.Enabled = true
			n.TLS.AllowInsecure = true
			skip, _, _, _, err := c.get(n)
			if err != nil {
				t.Fatal(err)
			}
			if !skip {
				t.Fatalf("%s：「跳过校验」没往下传（SkipCertVerify 仍是 false）—— "+
					"用户勾了等于没勾，自签证书的节点会在 TLS 握手阶段报 "+
					"x509: certificate signed by unknown authority", c.protocol)
			}
		})

		t.Run(c.protocol+"：ALPN → ALPN", func(t *testing.T) {
			n := c.node()
			n.TLS.Enabled = true
			n.TLS.ALPN = []string{"h2", "http/1.1"}
			_, alpn, _, _, err := c.get(n)
			if err != nil {
				t.Fatal(err)
			}
			if len(alpn) != 2 || alpn[0] != "h2" || alpn[1] != "http/1.1" {
				t.Fatalf("%s：ALPN 没落位（实际 %v）；分享链接 alpn= 会读进 TLS.ALPN，"+
					"漏传会让只认 h2 的节点协商失败", c.protocol, alpn)
			}
			// 没配 ALPN 时**不许**替用户塞默认值（那会把"用户没配"变成"我们替他配"）。
			n.TLS.ALPN = nil
			if _, alpn, _, _, err := c.get(n); err != nil || len(alpn) != 0 {
				t.Fatalf("%s：没配 ALPN 时应当是空的，实际 %v（err=%v）", c.protocol, alpn, err)
			}
		})

		t.Run(c.protocol+"：sni → SNI 字段、uTLS 指纹 → ClientFingerprint（不是证书 pin）", func(t *testing.T) {
			n := c.node()
			n.TLS.Enabled = true
			n.TLS.ServerName = "sni.example.com"
			n.TLS.Fingerprint = "chrome"
			skip, _, sni, fp, err := c.get(n)
			if err != nil {
				t.Fatal(err)
			}
			if sni != "sni.example.com" {
				t.Fatalf("%s：SNI 没落位（实际 %q）", c.protocol, sni)
			}
			if fp != "chrome" {
				t.Fatalf("%s：uTLS 指纹没落到 ClientFingerprint（实际 %q）—— "+
					"注意它**不是**证书 pin，别把 `fp=chrome` 映射到 Fingerprint/pin 那个字段", c.protocol, fp)
			}
			if skip {
				t.Fatalf("%s：指纹不该顺带把「跳过校验」打开", c.protocol)
			}
		})
	}

	// 【护栏】vmess 的 uTLS 指纹是这轮一起补的漏传（以前只映射给 vless/trojan）。
	// 这条用真实构造函数确认"指纹确实进了 mihomo 的选项"，而不是只在我们自己的
	// 结构体里对得上：构造成功 + 映射结果里的指纹非空。
	t.Run("vmess：uTLS 指纹必须真进 mihomo 出站选项", func(t *testing.T) {
		n := vmessNode()
		n.TLS.Enabled = true
		n.TLS.Fingerprint = "chrome"
		o, err := vmessOption(n)
		if err != nil {
			t.Fatal(err)
		}
		if o.ClientFingerprint != "chrome" {
			t.Fatal("vmess 的 uTLS 指纹没落位（带 fp=chrome 的 vmess 链接导入后指纹会退化成 Go 默认 TLS）")
		}
		if _, err := buildMihomoOutbound(n, nil); err != nil {
			t.Fatalf("带 uTLS 指纹的 vmess 出站应当能构造出来，实际 %v", err)
		}
	})

	// 【护栏】证书 pin 与 uTLS 指纹是**两个不同的字段**，别混。
	// 有人把 trojan/vless 的映射改成 `Fingerprint = n.TLS.Fingerprint` 的话，
	// mihomo 的 pin 校验器会因为 "chrome" 不是 32 字节 hex 而拒绝构造 —— 这条就红。
	t.Run("trojan/vless：uTLS 指纹不许被当成证书 pin", func(t *testing.T) {
		tn := trojanNode()
		tn.TLS.Enabled = true
		tn.TLS.Fingerprint = "chrome"
		if _, err := buildMihomoOutbound(tn, nil); err != nil {
			t.Fatalf("trojan：uTLS 指纹不该进证书 pin 字段，实际报错 %v", err)
		}
		vn := vlessNode()
		vn.TLS.Enabled = true
		vn.TLS.Fingerprint = "chrome"
		if _, err := buildMihomoOutbound(vn, nil); err != nil {
			t.Fatalf("vless：uTLS 指纹不该进证书 pin 字段，实际报错 %v", err)
		}
	})
}

// TestRealityAuthFailureGetsHint 锁死"`REALITY authentication failed` 这句要带上能行动的话"。
//
// 【为什么这句必须加话】它是本项目最难归因的一句失败：TCP 通、TLS 也通（直接发一次
// 普通 TLS 能拿到 SNI 那个站点真实的证书），问题只在 REALITY 那一层。原因可能是
// 公钥/ShortId/SNI，也可能是**服务端要求后量子密钥交换而我们的 ClientHello 里没有**
// —— 最后这一条对应一个开关，用户自己不可能从这句话里猜到。实测里它就是失败的唯一原因。
//
// 【判据为什么看文案】mihomo 那句是 errors.New 出来的普通错误，没有可判定的类型
// （component/tls/reality.go:127）。这里用构造出来的同形错误验证，不依赖网络。
func TestRealityAuthFailureGetsHint(t *testing.T) {
	raw := errors.New("64.90.17.152:25671 connect error: REALITY authentication failed")

	node := config.Node{ID: "r", Name: "r", Protocol: config.ProtocolVLESS}
	got := realityHint(raw, node)
	if !errors.Is(got, raw) {
		t.Fatal("提示必须包住原始错误（用户要能核对原文），实际没有")
	}
	// 【这里为什么不再要求出现 pbk / ShortId】给界面用的**长清单**挪到了 internal/app 一处拼装
	// （test.go 的 realityHintFor）：那句话会进界面的悬停提示，而悬停里放一长段很难看；而且只有
	// 那里才知道"这个节点当下是不是 REALITY、开关是什么状态"。引擎这句的职责变成"**先指开关**"
	// ——实测里它就是失败的唯一原因；**打开开关后仍失败**时才轮到下面那个分支（以及界面层）
	// 把方向指向公钥 pbk / ShortId / SNI，那一刻才是这几条有意义的时候。
	// 所以断言从"必须列全清单"收紧成"必须点名那个开关"（原始错误必须被包住这条照旧）。
	for _, want := range []string{"REALITY authentication failed", "X25519MLKEM768"} {
		if !strings.Contains(got.Error(), want) {
			t.Errorf("提示里缺 %q：%s", want, got)
		}
	}

	// 已经打开那个开关还报同一句 → 说明原因在别处，这时不许再劝他"打开开关"。
	opened := node
	opened.TLS.RealitySupportMLKEM768 = true
	got2 := realityHint(raw, opened)
	if strings.Contains(got2.Error(), "打开「支持 X25519MLKEM768」") {
		t.Errorf("已经打开开关时不该再提示去打开它：%s", got2)
	}
	if !strings.Contains(got2.Error(), "公钥") {
		t.Errorf("已经打开开关时应当把方向指向公钥/ShortId/SNI：%s", got2)
	}

	// 与 REALITY 无关的错误一律原样返回：提示不该出现在别的失败上。
	other := errors.New("dial tcp 1.2.3.4:443: i/o timeout")
	if got3 := realityHint(other, node); got3 != other {
		t.Errorf("无关错误不该被改写：%v", got3)
	}
	if got4 := realityHint(nil, node); got4 != nil {
		t.Errorf("nil 应当原样返回 nil，实际 %v", got4)
	}
}
