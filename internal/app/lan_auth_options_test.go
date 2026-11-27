package app

import (
	"testing"

	"github.com/murongruolan/picohop/internal/config"
)

// TestProxyOptionsFollowSettings 守 T2.2 的"设置 → 构造器"这一段：
// 两个开关必须从 Settings 一路换算到 proxy.Options，且全部构造点（节点端口、
// 全局节点端口、分流端口）都用同一个换算函数 —— 否则会出现"节点端口能开、
// 全局端口还被拦"的半截状态（这正是主人报告的现象之一）。
//
// 【为什么不在这一层真的绑 0.0.0.0】那会弹 Windows 防火墙授权窗；判据
// （拒绝 / 放行）在 proxy.NewServerWithOptions 这一层已经用真用例覆盖了
// （见 internal/proxy/lan_auth_options_test.go），这里只验接线。
func TestProxyOptionsFollowSettings(t *testing.T) {
	a := newTestApp(t, []config.Node{{
		ID: "n1", Name: "n1", Protocol: config.ProtocolSOCKS5,
		ListenHost: "127.0.0.1", ListenPort: 15900,
		Server: "127.0.0.1", Port: 1, Front: config.FrontDirect,
	}}, config.Front{Type: config.FrontTypeDirect})

	if got := a.proxyOptions(); got.AllowLanAnonymous || got.ExemptLoopback {
		t.Fatalf("默认两个开关都必须是关的，实际 %+v", got)
	}

	s := a.Settings()
	s.AllowLan = true
	s.AllowLanAnonymous = true
	s.LanAuthExemptLoopback = true
	if err := a.SetSettings(s); err != nil {
		t.Fatalf("保存设置失败：%v", err)
	}

	if got := a.Settings(); !got.AllowLanAnonymous || !got.LanAuthExemptLoopback {
		t.Fatalf("设置没有落盘/回读：%+v", got)
	}
	got := a.proxyOptions()
	if !got.AllowLanAnonymous || !got.ExemptLoopback {
		t.Fatalf("proxyOptions 没跟着设置走：%+v", got)
	}

	// 反向：关掉之后必须立刻回到"两个都关"，因为 SaveSettings 之后的构造
	// 全读这一份，残留一个 true 就等于用户以为关了、实际还开着。
	s.AllowLanAnonymous, s.LanAuthExemptLoopback = false, false
	if err := a.SetSettings(s); err != nil {
		t.Fatalf("保存设置失败：%v", err)
	}
	if got := a.proxyOptions(); got.AllowLanAnonymous || got.ExemptLoopback {
		t.Fatalf("关掉之后仍在放行：%+v", got)
	}
}

// TestAllowLanAnonymousIsOptIn 从用户视角确认"匿名是显式选择"：
// 只打开「允许局域网」而不打开匿名开关时，没配鉴权的节点仍然被拒（审查 #22 不变）。
// 这与 internal/app/allowlan_auth_required_test.go 是同一条链路的**新分支**。
func TestAllowLanAnonymousIsOptIn(t *testing.T) {
	base := freeBase(t, 15950, 1)
	a := newTestApp(t, []config.Node{{
		ID: "n1", Name: "没配鉴权", Protocol: config.ProtocolSOCKS5,
		ListenHost: "127.0.0.1", ListenPort: base,
		Server: "127.0.0.1", Port: 1, Front: config.FrontDirect,
	}}, config.Front{Type: config.FrontTypeDirect})

	s := a.Settings()
	s.AllowLan = true
	s.AllowLanAnonymous = false
	if err := a.SetSettings(s); err != nil {
		t.Fatalf("保存设置失败：%v", err)
	}

	// 注意：这里会**先**被鉴权判定拦下，不会真的去 bind 0.0.0.0。
	if err := a.Activate([]string{"n1"}); err == nil {
		t.Fatal("只开 AllowLan、没开匿名，却没被拦 —— 匿名变成了隐式默认")
	}
	if srv := a.serverOf("n1"); srv != nil && srv.Running() {
		t.Fatalf("被拒绝的节点不该留下监听实例：%s", srv.Addr())
	}
}
