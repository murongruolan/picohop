package app

import (
	"strings"
	"testing"

	"github.com/murongruolan/picohop/internal/config"
)

// T2.3：分流端口的"四象限" —— 仅本机 / 配账密 / 匿名 / 被拦。
//
// 【为什么这几条必须在 app 层】分流端口是虚拟节点 + 独立状态机：配置到
// proxy.NewServer 之间还有 rulePortSpec 的 Host 解析、Digest 比对、热重建。
// 只测 config.RulePortHost 是纯函数，测不到"改了 LocalOnly 之后监听器真的
// 换成回环、而且不会因为 AllowLan 被审查 #22 拦下"。

// TestRulePortLocalOnlyBindsLoopbackUnderAllowLan 守的是本轮那条真实故障：
// 用户开局域网共享某个节点，本机原本好好的分流端口却因为"无鉴权 + 强制 0.0.0.0"
// 被直接拦死。勾了「仅本机监听」之后，它必须继续在 127.0.0.1 上跑。
func TestRulePortLocalOnlyBindsLoopbackUnderAllowLan(t *testing.T) {
	base := freeBase(t, 19850, 1)
	a := newTestApp(t, []config.Node{{
		ID: "n1", Name: "n1", Protocol: config.ProtocolSOCKS5,
		ListenHost: "127.0.0.1", ListenPort: base,
		Server: "127.0.0.1", Port: 1, Front: config.FrontDirect,
	}}, config.Front{Type: config.FrontTypeDirect})

	s := a.Settings()
	s.AllowLan = true
	s.AllowLanAnonymous = false
	s.RulePort = freeBase(t, 19900, 1)
	s.RulePortLocalOnly = true
	s.RuleDefaultActionRaw = ""
	if err := a.SetSettings(s); err != nil {
		t.Fatalf("保存设置失败：%v", err)
	}
	a.reconcileRulesPort()

	st := waitRulesPortRunning(t, a, s.RulePort)
	if !strings.HasPrefix(st, "127.0.0.1:") {
		t.Fatalf("勾了「仅本机监听」后应当绑回环，实际 %q（开局域网会把本机分流口炸掉）", st)
	}
}

// TestRulePortAnonymousLanStillRejectedWithoutAuth 守既有安全语义：
// 没勾「仅本机」、没配账密、又没开匿名 → 仍然被拒（并且原因要能显示出来，
// 而不是静默失败）。这里不会真的绑 0.0.0.0：拒绝发生在构造阶段。
func TestRulePortAnonymousLanStillRejectedWithoutAuth(t *testing.T) {
	base := freeBase(t, 20000, 1)
	a := newTestApp(t, []config.Node{{
		ID: "n1", Name: "n1", Protocol: config.ProtocolSOCKS5,
		ListenHost: "127.0.0.1", ListenPort: base,
		Server: "127.0.0.1", Port: 1, Front: config.FrontDirect,
	}}, config.Front{Type: config.FrontTypeDirect})

	s := a.Settings()
	s.AllowLan = true
	s.AllowLanAnonymous = false
	s.RulePort = freeBase(t, 20100, 1)
	s.RulePortLocalOnly = false
	if err := a.SetSettings(s); err != nil {
		t.Fatalf("保存设置失败：%v", err)
	}
	a.reconcileRulesPort()

	st := waitRulesPortSettled(t, a)
	if st.Running {
		t.Fatalf("非匿名 + 无账密 + 非仅本机：分流端口不该起来（%s）", st.Addr)
	}
	if !strings.Contains(st.Error, "本地端口鉴权") {
		t.Fatalf("失败原因必须点明「本地端口鉴权」（要显示在诊断区），实际：%q", st.Error)
	}
}

// TestRulePortDigestTracksAuthAndLocalOnly 保证"改这两个字段也会热重建"：
// Host 只会在 LocalOnly 变化时变，账密变化不改 Host —— 不把它俩进指纹，
// 用户改完密码就会发现"界面保存了、监听器还是旧凭据"。
func TestRulePortDigestTracksAuthAndLocalOnly(t *testing.T) {
	s := config.Default().Settings
	s.RulePort = 10889
	base := rulePortDigest(s, func(string) (config.Node, bool) { return config.Node{}, false })

	s.RuleListenUsername, s.RuleListenPassword = "u", "p"
	withAuth := rulePortDigest(s, func(string) (config.Node, bool) { return config.Node{}, false })
	if withAuth == base {
		t.Fatal("配了账密之后指纹没变：监听器不会重建，新凭据永远不生效")
	}

	s.RulePortLocalOnly = true
	withLocal := rulePortDigest(s, func(string) (config.Node, bool) { return config.Node{}, false })
	if withLocal == withAuth {
		t.Fatal("勾选「仅本机监听」之后指纹没变：监听地址会停在 0.0.0.0")
	}
}

// TestGetLanInfoEndpoints 守「局域网怎么连」的数据面：已激活节点必须出现、
// 运行状态/鉴权/出口说明都在，且**不带密码**（结构里根本没有这个字段）。
func TestGetLanInfoEndpoints(t *testing.T) {
	base := freeBase(t, 20200, 1)
	a := newTestApp(t, []config.Node{{
		ID: "n1", Name: "节点一", Protocol: config.ProtocolSOCKS5,
		ListenHost: "127.0.0.1", ListenPort: base,
		Server: "127.0.0.1", Port: 1, Front: config.FrontDirect,
	}}, config.Front{Type: config.FrontTypeDirect})

	if err := a.Activate([]string{"n1"}); err != nil {
		t.Fatalf("激活失败：%v", err)
	}

	info := a.GetLanInfo()
	if info.AllowLan {
		t.Fatal("默认 AllowLan 必须是关的")
	}
	if info.Addresses == nil {
		t.Fatal("网卡列表必须是空切片而不是 nil（前端直接 v-for）")
	}
	if len(info.Endpoints) != 1 {
		t.Fatalf("应当只有 1 个已激活节点端点，实际 %d：%+v", len(info.Endpoints), info.Endpoints)
	}
	ep := info.Endpoints[0]
	if ep.Kind != "node" || ep.ID != "n1" || ep.Port != base {
		t.Fatalf("端点字段不对：%+v", ep)
	}
	if !ep.Running {
		t.Fatalf("刚激活的节点应当是 running：%+v", ep)
	}
	if ep.RouteDesc == "" {
		t.Fatal("出口说明不能为空（界面靠它说清“走谁”）")
	}

	// 未激活的节点不进表
	if err := a.Deactivate([]string{"n1"}); err != nil {
		t.Fatalf("停用失败：%v", err)
	}
	if got := a.GetLanInfo().Endpoints; len(got) != 0 {
		t.Fatalf("停用后不该还有端点，实际 %+v", got)
	}
}
