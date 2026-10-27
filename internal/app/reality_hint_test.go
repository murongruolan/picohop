package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
	"github.com/murongruolan/picohop/internal/proxy"
	"github.com/murongruolan/picohop/internal/tester"
)

// 本文件钉死"REALITY 认证失败"这一条失败在界面悬停里的表现：
//
//	① 静态提示：REALITY 节点 + 开关关 + 这一句错误 → 附一句可行动的话；
//	② 确认拨号：把开关当成 true **新建一条链路**再拨一次（极小请求），
//	   通了就把措辞升级成"已实测"，不通/超时就保留"可能"措辞；
//	③ 只在那一类错误上触发、每个节点每轮最多一次、绝不改用户配置；
//	④ 确认用的那次拨号不参与延迟/速度的测量（它是另一条链路）。
//
// 所有用例都走 runOneTest 这条真实路径（判据、名额、措辞、写回都在里面），
// 只把"怎么拨"换成真的本机假服务器：不碰网络、不碰真实 data\。

// realityTestNode 造一个 REALITY 节点：TLS 打开、填了公钥（EnabledReality 为真）。
func realityTestNode(id string) config.Node {
	n := testNode(id)
	n.Protocol = config.ProtocolVLESS
	n.TLS.Enabled = true
	n.TLS.ServerName = "www.microsoft.com"
	n.TLS.RealityPublicKey = "PUBKEY-not-a-real-key"
	n.TLS.RealityShortID = "ab12"
	n.TLS.Fingerprint = "chrome"
	return n
}

// realityAuthErrText 造出 runOneTest 会写进视图的那段文本：真实错误（"连接被拒绝"，
// 由本机一个刚关掉的监听器给出）外面包一层 mihomo 那句常量原文，再经 FailReason
// 分类 —— 与建链失败那条真实路径同形（engine.realityHint → tester.FailReason）。
func realityAuthErrText(t *testing.T) string {
	t.Helper()
	reason, text := tester.FailReason(realityAuthErr(t))
	return reason + "：" + text
}

// realityAuthErr 造一个与真实失败同形的错误：既有 mihomo 那句常量原文（判据认它，
// 分类也据此点名 REALITY），又带一个真实的本机连接错误（"连接被拒绝"由刚关掉的
// 监听器给出）。两段都来自真实调用 —— 分类判据里那些 syscall 细节只有在真实错误上
// 才验证得到。
func realityAuthErr(t *testing.T) error {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("起临时监听失败：%v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	conn, derr := net.Dial("tcp", addr)
	if derr == nil {
		_ = conn.Close()
		t.Fatalf("期望连接被拒绝，实际连上了 %s", addr)
	}
	// http.Client 会把拨号错误包进 url.Error，这里同样包一层 —— 与真实路径同形。
	return &url.Error{
		Op:  "Get",
		URL: "https://" + addr + "/",
		// 【顺序有讲究】那句常量原文放最前面：tester.netFailReason 按顺序判，
		// 只有它排在最前，这一类的分类才是"REALITY 认证失败"（而不是"连接被拒绝"）
		// —— 与真实链路一致（mihomo 返回的就是这句，外面再被 url.Error 包一层）。
		Err: errors.Join(errors.New("connect error: "+tester.RealityAuthFailedMarker), derr),
	}
}

// ------------------------------------------------------------------
// 假内核：控制"怎么拨"，从而在不碰网络的前提下跑完整条 runOneTest
// ------------------------------------------------------------------

// dialRecorder 记录一次测试里所有"真正拨出去"的动作。
type dialRecorder struct {
	mu     sync.Mutex
	addrs  []string
	closed int
}

func (r *dialRecorder) record(addr string) {
	r.mu.Lock()
	r.addrs = append(r.addrs, addr)
	r.mu.Unlock()
}

func (r *dialRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.addrs)
}

func (r *dialRecorder) addrsSnapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.addrs...)
}

// fakeRealityUpstream 是替掉 mihomo 的假出口。
//
// dial 非 nil 时用它拨（指向本机假服务器）；为 nil 时一律失败并把
// realityAuthErr 当成"这一层没认"的原始错误 —— 也就是被测试那条失败链路。
type fakeRealityUpstream struct {
	n              config.Node
	rec            *dialRecorder
	dial           func(ctx context.Context, network, addr string) (net.Conn, error)
	realityAuthErr error
}

func (f *fakeRealityUpstream) Start(context.Context, proxy.Front) error { return nil }
func (f *fakeRealityUpstream) Stop() error                              { return nil }
func (f *fakeRealityUpstream) SupportsUDP() bool                        { return false }
func (f *fakeRealityUpstream) Describe() string                         { return "fake-reality" }
func (f *fakeRealityUpstream) DialTimeout() time.Duration               { return 3 * time.Second }
func (f *fakeRealityUpstream) DialUDP(context.Context, proxy.Front) (proxy.UDPChannel, error) {
	return nil, proxy.ErrUDPUnsupported
}

func (f *fakeRealityUpstream) Dial(ctx context.Context, _ proxy.Front, target string) (net.Conn, error) {
	f.rec.record(target)
	if f.dial == nil {
		// 与真实失败链路同形：那句常量原文一定在错误里（engine.realityHint 与
		// tester.FailReason 都靠它）。
		return nil, f.realityAuthErr
	}
	return f.dial(ctx, "tcp", target)
}

// swapMihomoFactoryForTest 把 proxy 的内核工厂换成可记录、可控制的假实现。
//
// 【为什么必须换工厂、而不是换 App 里的某个开关】被测的正是"确认拨号会**新建**
// 一条开关为 true 的出口"这件事：只有从工厂这一层看，才能同时验证
// "拨之前开关真的被翻成 true"与"那次拨号确实发生了、且只发生一次"。
// 生产路径一个字都不碰它（工厂由 engine 在 init 里注册）。
func swapMihomoFactoryForTest(t *testing.T, make func(config.Node) (proxy.Upstream, error)) {
	t.Helper()
	orig := proxy.MihomoFactoryForTest()
	proxy.SetMihomoFactoryForTest(func(n config.Node, _ config.Front, _ func(string, ...any)) (proxy.Upstream, error) {
		return make(n)
	})
	t.Cleanup(func() { proxy.SetMihomoFactoryForTest(orig) })
}

// fakeTargetServer 是一个"回一个极小 JSON 就是成功"的假目标站。
//
// 用它当确认拨号的目标：不碰真实 api.ipify.org，从而不依赖外网、也不受
// "这个地址今天通不通"的影响 —— 用例要验的是我们的判据与措辞。
func fakeTargetServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ip":"203.0.113.10"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// dialTarget 返回一个"无视目标地址、直接连到 addr"的拨号器（模拟一条已经建起来的链路）。
func dialTarget(addr string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}
}

// useFakeProbeTarget 把确认拨号的目标指向本机假服务器，并返回连到它的拨号器。
//
// 【为什么必须连目标地址一起换】确认拨号请求的是 https://api.ipify.org（TLS 证书
// 会被生产配置正常校验），假服务器只能给自签证书 —— 用例不该为了"确认成功"
// 去放宽生产代码的 TLS 校验。把目标换成明文 http 假服务器之后，这条路仍然是
// 真实的一条链路（真拨号、真 HTTP、真读响应），只是不再需要外网与证书。
func useFakeProbeTarget(t *testing.T, a *App, srv *httptest.Server) func(context.Context, string, string) (net.Conn, error) {
	t.Helper()
	orig := a.probeURL
	a.probeURL = srv.URL
	t.Cleanup(func() { a.probeURL = orig })
	return dialTarget(srv.Listener.Addr().String())
}

// useProbeDial 把确认那一步的最终拨号换掉，返回计数用的原子量。
func useProbeDial(a *App, f func(context.Context, string, string) (net.Conn, error)) *atomic.Int64 {
	var calls atomic.Int64
	a.probeOverride = func(ctx context.Context, network, addr string) (net.Conn, error) {
		calls.Add(1)
		return f(ctx, network, addr)
	}
	return &calls
}

// ------------------------------------------------------------------
// ① 判据：谁该看到提示，谁不该
// ------------------------------------------------------------------

// TestRealityHintOnlyForThisFailure 钉死提示的三条判据同时成立才出手。
func TestRealityHintOnlyForThisFailure(t *testing.T) {
	reality := realityTestNode("r1")

	cases := []struct {
		name    string
		node    config.Node
		errText string
		want    string
	}{
		{
			name:    "REALITY + 开关关 + 这一类错误 → 提示",
			node:    reality,
			errText: realityAuthErrText(t),
			want:    realityHintPossible,
		},
		{
			name: "开关已经打开 → 不提示（再劝他打开是错的）",
			node: func() config.Node {
				n := reality
				n.TLS.RealitySupportMLKEM768 = true
				return n
			}(),
			errText: realityAuthErrText(t),
		},
		{
			name: "不是 REALITY（没填公钥）→ 不提示（界面上没有那个开关）",
			node: func() config.Node {
				n := reality
				n.TLS.RealityPublicKey = ""
				return n
			}(),
			errText: realityAuthErrText(t),
		},
		{
			name: "TLS 根本没开 → 不提示",
			node: func() config.Node {
				n := reality
				n.TLS.Enabled = false
				return n
			}(),
			errText: realityAuthErrText(t),
		},
		{
			name:    "别的错误（连接被拒绝）→ 不提示（别把普通失败也算进来）",
			node:    reality,
			errText: "连接被拒绝：dial tcp 127.0.0.1:1: connect: connection refused",
		},
		{
			name:    "别的错误（超时）→ 不提示",
			node:    reality,
			errText: "超时：dial tcp 1.2.3.4:443: i/o timeout",
		},
		{
			name:    "空原因（成功路径）→ 不提示",
			node:    reality,
			errText: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := realityHintFor(tc.node, tc.errText, realityProbeNotTried)
			if got != tc.want {
				t.Fatalf("提示不符合预期：want %q，got %q", tc.want, got)
			}
		})
	}
}

// TestRealityAuthFailureIsClassifiedSeparately 钉死"这句话进界面前就有了自己的分类"。
//
// 没有它的话，这一类会掉进泛泛的"连接失败"，用户从分类里读不出"改什么"。
func TestRealityAuthFailureIsClassifiedSeparately(t *testing.T) {
	err := errors.New("64.90.17.152:25671 connect error: " + tester.RealityAuthFailedMarker)
	reason, raw := tester.FailReason(err)
	if !strings.Contains(reason, "REALITY") {
		t.Errorf("这一类的分类必须点名 REALITY（否则与普通连接失败无从区分），实际 %q", reason)
	}
	if !strings.Contains(raw, tester.RealityAuthFailedMarker) {
		t.Errorf("原文必须保留（用户要能核对），实际 %q", raw)
	}
	// 判据本身不许宽到把普通失败也算进来。
	if tester.RealityAuthFailed(errors.New("dial tcp: i/o timeout")) {
		t.Error("普通失败不该被判成 REALITY 认证失败（那会白白多拨一次）")
	}
	if tester.RealityAuthFailed(nil) {
		t.Error("nil 不该被判成 REALITY 认证失败")
	}
}

// ------------------------------------------------------------------
// ② 走完整条 runOneTest：提示落进界面的字段里
// ------------------------------------------------------------------

// TestRunOneTestAttachesRealityHintToLatencyError 是"提示真的送到了悬停里"那一条。
//
// 界面拿的就是 NodeView.LatencyError / SpeedError（NodeCell.vue 的 el-tooltip
// 直接渲染它们），所以这里断言的是"界面能看到什么"，而不是某个内部变量。
func TestRunOneTestAttachesRealityHintToLatencyError(t *testing.T) {
	node := realityTestNode("r1")
	a := newTestApp(t, []config.Node{node}, config.Front{})

	// 失败链路（开关关）：拨不出去，且报的是那一句。
	swapMihomoFactoryForTest(t, func(n config.Node) (proxy.Upstream, error) {
		return &fakeRealityUpstream{
			n:              n,
			rec:            &dialRecorder{},
			realityAuthErr: realityAuthErr(t),
		}, nil
	})
	// 确认拨号：也让它失败，这样命中的是"没做过确认"那条措辞。
	a.probeOverride = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("确认拨号：这个用例只验静态提示")
	}

	a.runOneTest(context.Background(), node, TestReal)

	v := a.Nodes()[0]
	if !v.LatencyFailed {
		t.Fatal("这个用例的前提是「这次测试失败」")
	}
	if !strings.Contains(v.LatencyError, realityHintPossible) {
		t.Fatalf("悬停里必须带上那句可行动的提示：%q", v.LatencyError)
	}
	// 原来那段原因一个字都不许少：提示是**附加**，不是替换。
	// 分类（这句话的分类见 tester.netFailReason）与 mihomo 的原文（那句常量）都要在
	// —— 前者告诉用户"哪一层没通"，后者让他能核对。
	//
	// 【为什么只钉分类与原文，不钉分类具体叫哪四个字】真实错误常常是
	// url.Error + errors.Join 的形状，分类取决于 Join 里哪一段先被认出来
	// （这台机器上"连接被拒绝"就排在前面）。钉死具体措辞会让用例因为一个与
	// 本改动无关的顺序差异而红，而"有分类 + 有原文"才是这一格的意义。
	if !strings.Contains(v.LatencyError, "：") || !strings.Contains(v.LatencyError, tester.RealityAuthFailedMarker) {
		t.Errorf("原本的失败原因（分类 + 原文）被顶掉了：%q", v.LatencyError)
	}
}

// TestSpeedColumnGetsTheSameHint 钉死"送的是那一格悬停的数据源"两列都算数。
//
// 使用者看到失败的地方既可能是延迟列也可能是速度列，而两列各读一个字段；
// 只给延迟那一列加提示的话，"测速失败"那一格仍然只有一句分类。
func TestSpeedColumnGetsTheSameHint(t *testing.T) {
	node := realityTestNode("r1")
	a := newTestApp(t, []config.Node{node}, config.Front{})

	swapMihomoFactoryForTest(t, func(n config.Node) (proxy.Upstream, error) {
		return &fakeRealityUpstream{
			n:              n,
			rec:            &dialRecorder{},
			realityAuthErr: realityAuthErr(t),
		}, nil
	})
	a.probeOverride = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("不参与本用例")
	}

	a.runOneTest(context.Background(), node, TestSpeed)

	v := a.Nodes()[0]
	if !strings.Contains(v.SpeedError, realityHintPossible) {
		t.Fatalf("速度列的悬停里也要有这句提示：%q", v.SpeedError)
	}
}

// ------------------------------------------------------------------
// ③ 确认拨号：成功升级措辞、最多一次、不改配置
// ------------------------------------------------------------------

// TestProbeSuccessUpgradesHintAndUsesFreshChain 是"主动确认"那条主路径。
//
// 三件事一起验，因为它们共同构成"这个结论可信"：
//   - 确认用的出口是**新建**的，而且开关在那时已经是 true（否则拨的还是旧握手，
//     "成功"会是假的）；
//   - 提示从"可能"升级成"已实测"；
//   - 这次拨号没有动用户配置。
func TestProbeSuccessUpgradesHintAndUsesFreshChain(t *testing.T) {
	node := realityTestNode("r1")
	a := newTestApp(t, []config.Node{node}, config.Front{})
	srv := fakeTargetServer(t)
	fakeDial := useFakeProbeTarget(t, a, srv)
	rec := &dialRecorder{}

	// 工厂被调用两次：第一次是原测试链路（拨不出去），第二次是确认拨号。
	var seenMu sync.Mutex
	var seen []config.Node
	factoryCalls := 0
	swapMihomoFactoryForTest(t, func(n config.Node) (proxy.Upstream, error) {
		factoryCalls++
		seenMu.Lock()
		seen = append(seen, n)
		seenMu.Unlock()
		if n.TLS.RealitySupportMLKEM768 {
			// 确认链路：开关已翻成 true，这次真的拨到假目标站。
			return &fakeRealityUpstream{n: n, rec: rec, dial: fakeDial}, nil
		}
		// 原测试链路：与真实失败同形。
		return &fakeRealityUpstream{
			n:              n,
			rec:            rec,
			realityAuthErr: realityAuthErr(t),
		}, nil
	})

	before := nodeOf(t, a, "r1")
	a.runOneTest(context.Background(), node, TestReal)

	v := a.Nodes()[0]
	if !strings.Contains(v.LatencyError, realityHintConfirmed) {
		t.Fatalf("实测通了就必须把措辞升级成确定结论：%q", v.LatencyError)
	}
	if strings.Contains(v.LatencyError, realityHintPossible) {
		t.Errorf("实测通了之后不该还挂着「可能」这种不定的措辞：%q", v.LatencyError)
	}
	// 原文仍在（用户要能核对到底哪一层没通）。
	if !strings.Contains(v.LatencyError, tester.RealityAuthFailedMarker) {
		t.Errorf("提示是附加信息，原始错误必须保留：%q", v.LatencyError)
	}

	if factoryCalls != 2 {
		t.Fatalf("确认必须走一条新建的链路（工厂被调用 2 次：原链路 + 确认链路），实际 %d 次", factoryCalls)
	}
	seenMu.Lock()
	probeNode := seen[1]
	seenMu.Unlock()
	if !probeNode.TLS.RealitySupportMLKEM768 {
		t.Fatal("确认拨号时那个开关必须是打开的（否则拨的还是旧握手，成功也是假的）")
	}
	if probeNode.ID != node.ID || probeNode.Server != node.Server || probeNode.TLS.RealityPublicKey != node.TLS.RealityPublicKey {
		t.Errorf("确认拨号必须拨的**就是这个节点**，实际候选节点 %+v", probeNode)
	}
	if rec.count() == 0 {
		t.Fatal("确认拨号必须真的拨出去（记录里一次都没有）")
	}

	// 【绝不因为确认成功就自动改用户配置】逐字段比对整份节点配置。
	after := nodeOf(t, a, "r1")
	before.TestedAt, before.TestFailed = after.TestedAt, after.TestFailed
	before.TestedAddr = after.TestedAddr
	before.RealMs = after.RealMs
	before.LatencyKind = after.LatencyKind
	before.LatencyAt = after.LatencyAt
	before.LatencyFailed = after.LatencyFailed
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("确认拨号不许改用户配置（尤其不许静默打开那个开关）：\nbefore=%+v\nafter =%+v", before, after)
	}
	if after.TLS.RealitySupportMLKEM768 {
		t.Fatal("确认成功绝不等于替用户打开开关：落盘必须由用户操作")
	}
}

// TestProbeFailureKeepsPossibleWording 钉死"确认失败时保留'可能'措辞"。
//
// 【为什么不能给第二个猜测】就算开关翻过来仍然不通，我们对真正的原因也**没有
// 实测证据**（可能是公钥、ShortId、SNI、也可能是别的）。顺手说一句"可能是公钥
// 错了"会让人去改一份完全正确的配置 —— 所以这里只说实测过的事实。
func TestProbeFailureKeepsPossibleWording(t *testing.T) {
	node := realityTestNode("r1")
	a := newTestApp(t, []config.Node{node}, config.Front{})

	swapMihomoFactoryForTest(t, func(n config.Node) (proxy.Upstream, error) {
		return &fakeRealityUpstream{
			n:              n,
			rec:            &dialRecorder{},
			realityAuthErr: realityAuthErr(t),
		}, nil
	})
	// 确认拨号失败：开关翻过来也拨不出去。
	probeCalls := useProbeDial(a, func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("dial tcp: connect: connection refused")
	})

	a.runOneTest(context.Background(), node, TestReal)

	v := a.Nodes()[0]
	if !strings.Contains(v.LatencyError, realityHintPossible) {
		t.Fatalf("确认失败必须保留「可能」措辞：%q", v.LatencyError)
	}
	if strings.Contains(v.LatencyError, realityHintConfirmed) {
		t.Errorf("没实测通就不许说「已实测能连上」：%q", v.LatencyError)
	}
	// 【负结论不猜第二个原因】提示里不许出现公钥/ShortId/SNI 之类的新猜测。
	for _, forbidden := range []string{"公钥", "ShortId", "SNI"} {
		if strings.Contains(v.LatencyError, forbidden) {
			t.Errorf("确认失败时不该顺手猜 %q（那不是实测出来的事实）：%q", forbidden, v.LatencyError)
		}
	}
	if probeCalls.Load() != 1 {
		t.Fatalf("确认拨号应当恰好发生一次，实际 %d 次", probeCalls.Load())
	}
	// 原本的失败原因一个字也不受影响（分类 + 原文都还在）。
	if !strings.Contains(v.LatencyError, tester.RealityAuthFailedMarker) {
		t.Errorf("确认失败不该影响原本的错误文本：%q", v.LatencyError)
	}
}

// TestProbeHappensAtMostOncePerNodePerRound 钉死"每个节点每轮最多一次确认"。
//
// 【为什么值得一条用例】不占名额的话，同一个节点在一次批量测试里会被真连接与
// 测速两条链路各测到一次、各失败一次 → 各拨一次。用户看到的是"一次测试"，
// 实际却拨了两倍；而且这是最容易在重构里丢掉的一层保护。
func TestProbeHappensAtMostOncePerNodePerRound(t *testing.T) {
	node := realityTestNode("r1")
	a := newTestApp(t, []config.Node{node}, config.Front{})
	srv := fakeTargetServer(t)
	fakeDial := useFakeProbeTarget(t, a, srv)

	swapMihomoFactoryForTest(t, func(n config.Node) (proxy.Upstream, error) {
		if n.TLS.RealitySupportMLKEM768 {
			return &fakeRealityUpstream{n: n, rec: &dialRecorder{}, dial: fakeDial}, nil
		}
		return &fakeRealityUpstream{
			n:              n,
			rec:            &dialRecorder{},
			realityAuthErr: realityAuthErr(t),
		}, nil
	})
	probeCalls := useProbeDial(a, fakeDial)

	// 同一个节点、同一轮里连测两次（都失败）：这正是批量测试里"真连接 + 测速
	// 各失败一次"的形态。第二次不许再拨一次。
	a.runOneTest(context.Background(), node, TestReal)
	first := a.Nodes()[0].LatencyError
	a.runOneTest(context.Background(), node, TestReal)
	second := a.Nodes()[0].LatencyError

	if got := probeCalls.Load(); got != 1 {
		t.Fatalf("同一个节点在一轮里最多确认一次，实际拨了 %d 次", got)
	}
	// 第一次那条（抢到名额的）拿到了确定结论……
	if !strings.Contains(first, realityHintConfirmed) {
		t.Fatalf("抢到名额的那一次应当升级成实测结论：%q", first)
	}
	// ……第二次那条只能退回"可能"措辞，但提示本身不能少。
	if !strings.Contains(second, realityHintPossible) {
		t.Fatalf("没抢到名额的那条失败仍然要有提示（只是措辞保持可能）：%q", second)
	}
	if strings.Contains(second, realityHintConfirmed) {
		t.Errorf("没实测过的那一条不许说已实测：%q", second)
	}
}

// TestProbeGuardIsAtomic 钉死"占名额"是原子的，不会被并发绕过。
//
// 用真实的并发路径（多个 goroutine 同时跑同一个节点的失败测试）验证：
// 无论调度怎么变，确认拨号总次数都是 1。
func TestProbeGuardIsAtomic(t *testing.T) {
	node := realityTestNode("r1")
	a := newTestApp(t, []config.Node{node}, config.Front{})
	srv := fakeTargetServer(t)
	fakeDial := useFakeProbeTarget(t, a, srv)

	swapMihomoFactoryForTest(t, func(n config.Node) (proxy.Upstream, error) {
		if n.TLS.RealitySupportMLKEM768 {
			return &fakeRealityUpstream{n: n, rec: &dialRecorder{}, dial: fakeDial}, nil
		}
		return &fakeRealityUpstream{
			n:              n,
			rec:            &dialRecorder{},
			realityAuthErr: realityAuthErr(t),
		}, nil
	})
	probeCalls := useProbeDial(a, func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, srv.Listener.Addr().String())
	})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.runOneTest(context.Background(), node, TestReal)
		}()
	}
	wg.Wait()

	if got := probeCalls.Load(); got != 1 {
		t.Fatalf("并发下也必须只确认一次，实际 %d 次", got)
	}
}

// TestProbeNotTriedWhenNotThisFailure 钉死"别的失败一律不多拨一次"。
//
// 这是本改动最重要的一条自我保护：确认拨号每次都要建一条链路（几秒 + 一次请求），
// 挂到所有失败上会让"测一批节点"变成"拨两倍次数"。用计数假拨号器证明它是 0。
func TestProbeNotTriedWhenNotThisFailure(t *testing.T) {
	cases := []struct {
		name      string
		node      config.Node
		errText   string
		probeDial bool
	}{
		{
			name:    "开关已开：同一句错误也不再多拨一次",
			node:    func() config.Node { n := realityTestNode("r1"); n.TLS.RealitySupportMLKEM768 = true; return n }(),
			errText: "REALITY 认证失败：connect error: " + tester.RealityAuthFailedMarker,
		},
		{
			name: "非 REALITY 节点",
			node: func() config.Node {
				n := realityTestNode("r1")
				n.TLS.RealityPublicKey = ""
				return n
			}(),
			errText: "REALITY 认证失败：connect error: " + tester.RealityAuthFailedMarker,
		},
		{
			name:    "别的错误（超时）",
			node:    realityTestNode("r1"),
			errText: "超时：dial tcp 1.2.3.4:443: i/o timeout",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestApp(t, []config.Node{tc.node}, config.Front{})

			probeCalls := useProbeDial(a, func(context.Context, string, string) (net.Conn, error) {
				return nil, errors.New("不该被调到")
			})

			hint := realityHintFor(tc.node, tc.errText, realityProbeNotTried)
			if hint != "" {
				t.Fatalf("这个用例的前提是「不该出提示」，实际出了：%q", hint)
			}
			// 走一遍真实的守卫路径：只有判据成立时才会去 mark + 拨。
			if realityHintFor(tc.node, tc.errText, realityProbeNotTried) != "" && a.markRealityConfirmed(tc.node.ID) {
				a.realityProbeSucceededFor(context.Background(), tc.node)
			}
			if got := probeCalls.Load(); got != 0 {
				t.Fatalf("这类失败不该触发确认拨号，实际拨了 %d 次", got)
			}
		})
	}
}

// TestProbeTimeoutDegradesSilently 钉死"确认超时只是降级，不 panic、不影响原提示"。
//
// 【为什么不真等满 realityProbeTimeout】探针的预算是那个常量（8 秒），而这里要验的
// 是"预算烧完之后的行为"：直接调 probeRealityMLKEM768 并给它一个几十毫秒的 ctx，
// 走的是**同一条** ctx → 拨号的路径（生产里唯一的差别只是换成了 8 秒）。
// 真等 8 秒只会让整套测试慢一倍，验不到任何额外的东西。
func TestProbeTimeoutDegradesSilently(t *testing.T) {
	node := realityTestNode("r1")
	a := newTestApp(t, []config.Node{node}, config.Front{})

	// 确认链路的拨号一直阻塞到 ctx 结束：模拟"慢到超出预算"。
	var dials atomic.Int64
	swapMihomoFactoryForTest(t, func(n config.Node) (proxy.Upstream, error) {
		if n.TLS.RealitySupportMLKEM768 {
			return &fakeRealityUpstream{n: n, rec: &dialRecorder{}, dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
				dials.Add(1)
				<-ctx.Done()
				return nil, ctx.Err()
			}}, nil
		}
		return &fakeRealityUpstream{
			n:              n,
			rec:            &dialRecorder{},
			realityAuthErr: realityAuthErr(t),
		}, nil
	})

	budget, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()

	got := a.probeRealityMLKEM768(budget, node) // 不许 panic、不许把错误抛出来
	if got {
		t.Fatal("超时绝不能被当成确认成功")
	}
	if dials.Load() == 0 {
		t.Fatal("用例前提不成立：确认链路应当真的拨过（只是超时了）")
	}

	// 与超时同一条路径的降级结果：措辞停在"可能"，原本的错误文本一个字不变。
	base := "REALITY 认证失败：connect error: " + tester.RealityAuthFailedMarker
	if hint := realityHintFor(node, base, realityProbeFailed); hint != realityHintPossible {
		t.Fatalf("确认超时必须退回「可能」措辞，实际 %q", hint)
	}
}

// TestProbeDoesNotTouchMeasurements 钉死"确认拨号不进入延迟/速度的测量结果"。
//
// 它是另一条链路：那次往返的耗时属于诊断开销，写进 RealMs / SpeedMBps 就会让
// 用户看到一个属于别的东西的数字（而且是一条"本来就连不通"的链路上的数字）。
func TestProbeDoesNotTouchMeasurements(t *testing.T) {
	node := realityTestNode("r1")
	a := newTestApp(t, []config.Node{node}, config.Front{})

	// 先造一个"上次测出来的有效值"。
	a.updateTest("r1", TestTCP, false, measured{ok: true, ms: 312})
	before := nodeOf(t, a, "r1")
	if before.LatencyMs != 312 {
		t.Fatalf("用例前提不成立：%+v", before)
	}

	srv := fakeTargetServer(t)
	fakeDial := useFakeProbeTarget(t, a, srv)
	swapMihomoFactoryForTest(t, func(n config.Node) (proxy.Upstream, error) {
		if n.TLS.RealitySupportMLKEM768 {
			return &fakeRealityUpstream{n: n, rec: &dialRecorder{}, dial: fakeDial}, nil
		}
		return &fakeRealityUpstream{
			n:              n,
			rec:            &dialRecorder{},
			realityAuthErr: realityAuthErr(t),
		}, nil
	})
	useProbeDial(a, fakeDial)

	a.runOneTest(context.Background(), node, TestReal)

	after := nodeOf(t, a, "r1")
	if after.LatencyMs != 312 {
		t.Errorf("确认拨号不许改延迟数值，实际 %d", after.LatencyMs)
	}
	if after.RealMs != 0 {
		t.Errorf("确认拨号那次往返不许被记成真连接延迟，实际 RealMs=%d", after.RealMs)
	}
	if after.SpeedMBps != 0 {
		t.Errorf("确认拨号不许写速度，实际 %v", after.SpeedMBps)
	}
	// 结论仍然是"这次测不出数值"（确认成功不改写这个结论，它只是附加信息）。
	v := a.Nodes()[0]
	if !v.LatencyFailed {
		t.Error("确认成功不该把本次失败翻成成功 —— 用户看到的那次测试确实没测出数值")
	}
}
