package app

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
	"github.com/murongruolan/picohop/internal/tester"
)

// 本文件是"测速报失败"这个缺陷的回归测试。
//
// 缺陷原貌（用户报告）：真连接测试通过的节点，点「测速」很快报失败，速度列显示
// "失败"，日志里是 `速度测试失败：HTTP 403`。也就是**测速用的地址返回 403** ——
// 服务器收到了请求但拒绝服务，恰恰说明链路是通的。三处要一起改：
//
//  1. 默认测速地址本身要真的可用（本机直连实测 200，见 config.DefaultSpeedTestURL）；
//  2. 失败原因（HTTP 状态码 / 超时 / 连不上 / DNS）要能看见 —— 日志保留原文，
//     并且随 NodeView.SpeedError 送到界面上那两个字上做悬停；
//  3. 测速失败**不等于**节点无效（与真连接那条路同一判据），也不许把上一次
//     测出来的速度清成 0；
//  4. 配置的地址被 4xx 拒绝时，用默认地址再试**一次**（只一次）。
//
// 这里用本机假 HTTP 服务器，不碰任何真实网络与真实 data\（newTestApp 已经把
// PICOHOP_DATA_DIR 指到 t.TempDir()）。

// testSpeedCapMiB 是这些回归用例统一使用的字节上限（MiB）。
//
// 【为什么给得这么大】本文件量的全是"失败/兜底"的规则，它们都由**时间**决定结果
// （假服务器要么立刻回状态码、要么睡死）。上限给得足够大，字节闸门就绝不会抢先
// 停下，结论才只反映被验的那条规则。字节闸门本身另有专门用例（tester.Speed）。
const testSpeedCapMiB = 64

// fakeSpeedServer 起一个假测速服务器：记录被请求次数，并按需返回状态码或一段 body。
//
// 【为什么要数次数】"兜底只做一次"这件事只能靠计数证明：多试一次就是多下一遍
// 100 MiB，用户白等一个采样窗口；一次都不试则等于兜底没实现。
func fakeSpeedServer(t *testing.T, status, bodySize int) (*httptest.Server, *int32) {
	t.Helper()
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(bodySize))
		w.WriteHeader(http.StatusOK)
		chunk := make([]byte, 32*1024)
		for written := 0; written < bodySize; {
			n := len(chunk)
			if rest := bodySize - written; rest < n {
				n = rest
			}
			if _, err := w.Write(chunk[:n]); err != nil {
				return
			}
			written += n
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// deadURL 返回一个"一定没人监听"的本机地址（先监听拿到端口再立刻关掉）。
//
// 【为什么不用固定的 127.0.0.1:1】那个端口在有些 Windows 配置上会挂着不响应
// （变成超时而不是拒绝），用例就会慢且不稳定。
func deadURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("起临时监听失败：%v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return "http://" + addr + "/100mb.test"
}

// captureLogs 订阅日志事件，返回一个"取走目前所有日志行"的函数。
func captureLogs(a *App) func() []string {
	var mu sync.Mutex
	var lines []string
	unsub := a.Subscribe(func(e Event) {
		if e.Kind != EventLog {
			return
		}
		mu.Lock()
		lines = append(lines, e.Text)
		mu.Unlock()
	})
	return func() []string {
		unsub()
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), lines...)
	}
}

// logLineContaining 在日志行里找含某个子串的第一行；找不到返回空串。
func logLineContaining(lines []string, subs ...string) string {
	for _, l := range lines {
		ok := true
		for _, s := range subs {
			if !strings.Contains(l, s) {
				ok = false
				break
			}
		}
		if ok {
			return l
		}
	}
	return ""
}

// TestSpeedClientErrorFallsBackOnceAndKeepsOldValue 是缺陷的核心回归：
// 两条地址都返回 403 时 —— 节点**不**被判无效、旧速度值**保留**、失败原因可见，
// 且配置的地址与兜底地址各只被请求一次。
func TestSpeedClientErrorFallsBackOnceAndKeepsOldValue(t *testing.T) {
	a := newTestApp(t, []config.Node{testNode("n1")}, config.Front{})
	logs := captureLogs(a)

	// 先有一次成功的测速：这就是"上一次测出来的速度"，必须活过这次失败。
	a.updateTest("n1", TestSpeed, false, measured{ok: true, speed: 12.5})
	before := nodeOf(t, a, "n1")
	if before.SpeedMBps != 12.5 || before.SpeedAt.IsZero() {
		t.Fatalf("前置条件不成立：应当先有一次成功测速，实际 %+v", before)
	}

	cfgSrv, cfgHits := fakeSpeedServer(t, http.StatusForbidden, 0)
	fbSrv, fbHits := fakeSpeedServer(t, http.StatusForbidden, 0)

	node, ok := a.GetNode("n1")
	if !ok {
		t.Fatal("节点不存在")
	}
	// dial 传 nil = 直连（tester.targetDial 对 nil 的处理），假服务器就在本机。
	a.speedTestWith(context.Background(), node, nil, cfgSrv.URL+"/speed", []string{fbSrv.URL + "/speed"}, 1, testSpeedCapMiB, 3*time.Second)

	got := nodeOf(t, a, "n1")
	if got.TestFailed {
		t.Error("测速失败不得把节点判成无效（与真连接那条路同一判据：链路通了就算节点有效）")
	}
	if got.TestedAt.IsZero() {
		t.Error("失败结论本身仍要记时间戳（「移除测试无效项」靠它判断结论是否过期）")
	}
	if got.SpeedMBps != 12.5 {
		t.Errorf("测速失败不得抹掉上次测出来的速度：期望 12.5，实际 %v", got.SpeedMBps)
	}
	if !got.SpeedAt.Equal(before.SpeedAt) {
		t.Errorf("没测出数值就不该刷新速度的测量时间：%v → %v", before.SpeedAt, got.SpeedAt)
	}
	if !got.SpeedFailed {
		t.Error("最近一次测速没测出数值，应当标记为过期")
	}

	if n := atomic.LoadInt32(cfgHits); n != 1 {
		t.Errorf("配置的地址应当只被请求 1 次，实际 %d 次", n)
	}
	if n := atomic.LoadInt32(fbHits); n != 1 {
		t.Errorf("应当正好兜底一次（不能一次不试，也不能来回重试），实际 %d 次", n)
	}

	// 日志那行必须保留原因，且说明发生了兜底。
	if line := logLineContaining(logs(), "速度测试失败", "403"); line == "" {
		t.Errorf("日志里应当有一行带 403 的速度测试失败记录；实际日志：%v", logs())
	}
	// 【这条日志的措辞在加备用链时改过】以前只有"配置的地址 → 默认地址"两条，
	// 现在是一条备用链（config.SpeedTestFallbackURLs），所以日志要说的是"改用
	// 哪一个地址重试"，而不是笼统的"默认地址"。
	if line := logLineContaining(logs(), "测速地址", "重试一次"); line == "" {
		t.Errorf("日志里应当说明哪个测速地址不可用、改用了哪一个；实际日志：%v", logs())
	}

	// 界面那两个字要能看到原因（NodeView.SpeedError → NodeCell.vue 的悬停）。
	view := a.Nodes()[0]
	for _, want := range []string{"403", "配置的地址失败", "备用地址也都不行"} {
		if !strings.Contains(view.SpeedError, want) {
			t.Errorf("SpeedError 应当包含 %q，实际 %q", want, view.SpeedError)
		}
	}
}

// TestSpeedFallbackSucceedsFillsValueAndClearsFailure 钉死兜底成功之后就是一次
// 正常结果：速度写回、失败标记与失败原因都清干净。
//
// 【为什么要单独一条】兜底路径很容易写成"试了但结果没写回"，或者"旧原因没清掉"
// —— 后者会让一个已经恢复的节点一直悬停着一条过期的 403。
func TestSpeedFallbackSucceedsFillsValueAndClearsFailure(t *testing.T) {
	a := newTestApp(t, []config.Node{testNode("n1")}, config.Front{})

	// 先制造一个"上次失败"的残留，确认成功会把它清掉。
	a.updateTest("n1", TestSpeed, false, measured{errText: "旧的失败原因"})
	if !nodeOf(t, a, "n1").SpeedFailed {
		t.Fatal("前置条件不成立：应当先处于失败态")
	}

	cfgSrv, cfgHits := fakeSpeedServer(t, http.StatusForbidden, 0)
	const body = 1 << 20 // 1 MiB，足够算出非 0 的速度
	fbSrv, fbHits := fakeSpeedServer(t, http.StatusOK, body)

	node, _ := a.GetNode("n1")
	a.speedTestWith(context.Background(), node, nil, cfgSrv.URL, []string{fbSrv.URL}, 1, testSpeedCapMiB, 5*time.Second)

	got := nodeOf(t, a, "n1")
	if got.SpeedFailed {
		t.Error("兜底成功就是测出了数值，不该再标记失败")
	}
	if got.SpeedMBps <= 0 || got.SpeedAt.IsZero() {
		t.Errorf("兜底成功应当把速度与测量时间写回：%+v", got)
	}
	if got.TestFailed {
		t.Error("兜底成功更不能把节点判成无效")
	}
	if n := atomic.LoadInt32(cfgHits); n != 1 {
		t.Errorf("配置的地址应当只被请求 1 次，实际 %d 次", n)
	}
	if n := atomic.LoadInt32(fbHits); n != 1 {
		t.Errorf("兜底地址应当只被请求 1 次，实际 %d 次", n)
	}
	if view := a.Nodes()[0]; view.SpeedError != "" {
		t.Errorf("成功之后不该再挂着失败原因（否则用户会照着过期原因改设置）：%q", view.SpeedError)
	}
}

// TestSpeedConfiguredAddressWorksNoFallback 反向钉死：配置的地址能用时**不**兜底。
//
// 否则每次测速都会向默认地址多打一遍 100 MiB —— 用户自己配的地址等于白配，
// 流量也白花。
func TestSpeedConfiguredAddressWorksNoFallback(t *testing.T) {
	a := newTestApp(t, []config.Node{testNode("n1")}, config.Front{})

	cfgSrv, cfgHits := fakeSpeedServer(t, http.StatusOK, 1<<20)
	fbSrv, fbHits := fakeSpeedServer(t, http.StatusForbidden, 0)

	node, _ := a.GetNode("n1")
	a.speedTestWith(context.Background(), node, nil, cfgSrv.URL, []string{fbSrv.URL}, 1, testSpeedCapMiB, 5*time.Second)

	got := nodeOf(t, a, "n1")
	if got.SpeedFailed || got.SpeedMBps <= 0 {
		t.Errorf("配置的地址可用时应当正常测出速度：%+v", got)
	}
	if n := atomic.LoadInt32(cfgHits); n != 1 {
		t.Errorf("配置的地址应当只被请求 1 次，实际 %d 次", n)
	}
	if n := atomic.LoadInt32(fbHits); n != 0 {
		t.Errorf("配置的地址能用就不该去试兜底地址，实际试了 %d 次", n)
	}
}

// TestSpeedNetworkFailureDoesNotFallback 钉死"网络层失败不兜底"。
//
// 连不上（端口没人监听）时无法断言问题出在地址上 —— 可能是节点、可能是网络。
// 此时再打一遍默认地址只是把一个 20 秒的测试拖成 40 秒，结论却不会更可信。
// 用户要的是原因本身。
func TestSpeedNetworkFailureDoesNotFallback(t *testing.T) {
	a := newTestApp(t, []config.Node{testNode("n1")}, config.Front{})

	fbSrv, fbHits := fakeSpeedServer(t, http.StatusOK, 1<<20)

	node, _ := a.GetNode("n1")
	a.speedTestWith(context.Background(), node, nil, deadURL(t), []string{fbSrv.URL}, 1, testSpeedCapMiB, 3*time.Second)

	got := nodeOf(t, a, "n1")
	if got.TestFailed {
		t.Error("连不上测速地址不等于节点无效（链路可能只是到不了这个测速站）")
	}
	if !got.SpeedFailed {
		t.Error("没测出数值应当标记速度列过期")
	}
	if n := atomic.LoadInt32(fbHits); n != 0 {
		t.Errorf("网络层失败不该触发兜底，实际试了 %d 次", n)
	}
	if view := a.Nodes()[0]; view.SpeedError == "" {
		t.Error("失败原因必须随视图带给界面，否则用户只看到「失败」两个字")
	} else if !strings.Contains(view.SpeedError, "连接被拒绝") {
		t.Errorf("端口没人监听应当被说明成「连接被拒绝」，实际 %q", view.SpeedError)
	}
}

// TestSpeedTimeoutFallsBackToNextEndpoint 钉死"超时也要换地址再试一次，
// 但超时本身仍要能被说成超时"。
//
// 【判据为什么包含超时】实测（2026-10，真实香港节点）：同一个节点、同一时刻，
// 某一家 CDN 的地址整条不通（连上去就超时），换一个地址立刻拿到 20 MiB。
// 那时候"测速失败"四个字让用户以为节点坏了 —— 而实际上只是那一条地址不行。
// 归属确实无法判定（可能是地址、可能是节点），但"换一个地址"是唯一还能试的
// 动作，而且用户能在日志里看到发生了兜底、在悬停里看到原始原因。
//
// 反过来说：节点根本不通（连接被拒绝/连接被中断）时**不**兜底 —— 那是
// TestSpeedNetworkFailureDoesNotFallback 与 TestSpeedConnDropDoesNotFallback 钉的。
func TestSpeedTimeoutFallsBackToNextEndpoint(t *testing.T) {
	a := newTestApp(t, []config.Node{testNode("n1")}, config.Front{})
	logs := captureLogs(a)

	stall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done() // 收下连接但永不响应，直到客户端放弃
		_ = w
	}))
	t.Cleanup(stall.Close)

	fbSrv, fbHits := fakeSpeedServer(t, http.StatusOK, 1<<20)

	node, _ := a.GetNode("n1")
	// 故意给一个很短的建链预算，让用例几秒钟内跑完（生产值的下限是 15s，
	// 见 speedTestSetup —— 这里只验规则，不验那个数字）。
	a.speedTestWith(context.Background(), node, nil, stall.URL, []string{fbSrv.URL}, 1, testSpeedCapMiB, 400*time.Millisecond)

	got := nodeOf(t, a, "n1")
	if got.TestFailed {
		t.Error("超时不得把节点判成无效")
	}
	if n := atomic.LoadInt32(fbHits); n != 1 {
		t.Errorf("超时应当换一个地址再试一次（而不是直接把用户丢给「失败」），实际试了 %d 次", n)
	}
	if got.SpeedFailed {
		t.Errorf("换了地址之后拿到了数据，不该再标记失败：%+v", got)
	}
	if got.SpeedMBps <= 0 {
		t.Errorf("兜底成功应当写回速度，实际 %v", got.SpeedMBps)
	}
	// 原始原因仍然要留在日志里 —— 用户要能从"配置的那条地址为什么不行"里
	// 判断该不该改设置。
	if line := logLineContaining(logs(), "测速地址", "超时", "重试一次"); line == "" {
		t.Errorf("日志里应当说明哪条地址超时、改用了哪条；实际日志：%v", logs())
	}
}

// TestSpeedTestSetupLinksToSeconds 钉死"建链预算与采样时长联动"的取值规则。
//
// 10 秒（现在的默认值，参考实现也是 10）时仍是 15 秒 —— 下限没被动过，用户感觉
// 不到变化；采样窗口更长时按窗口给，总预算随用户设置自然放大。
func TestSpeedTestSetupLinksToSeconds(t *testing.T) {
	cases := []struct {
		secs int
		want time.Duration
	}{
		{-1, 15 * time.Second}, // 非法值：下限
		{0, 15 * time.Second},  // 没设过：下限
		{1, 15 * time.Second},
		{8, 15 * time.Second},  // 老默认值：与改动前一致
		{10, 15 * time.Second}, // 现默认值：仍在下限之内，建链预算不变
		{15, 15 * time.Second}, // 正好等于下限
		{30, 30 * time.Second}, // 窗口比下限长：按窗口给
		{120, 120 * time.Second},
	}
	for _, c := range cases {
		if got := speedTestSetup(c.secs); got != c.want {
			t.Errorf("speedTestSetup(%d) = %v, want %v", c.secs, got, c.want)
		}
	}
}

// TestShouldFallbackSpeedTestRule 把兜底规则一条条钉死（纯函数，不碰网络）。
//
// 【判据的取舍写在这里】"地址的问题"→兜底；"在地址与节点之间无法归因"→不兜底
// （如实报原因）。每一条都对应一次真实观测（见 tester.IsEndpointProblem 的注释）。
func TestShouldFallbackSpeedTestRule(t *testing.T) {
	statusErr := func(code int) error {
		return &tester.StatusError{Code: code, Status: strconv.Itoa(code), URL: "https://cfg.example/x"}
	}
	tlsHandshake := func() error {
		// 与真实路径同形：明文 HTTP 服务端被当成 HTTPS 端点访问。
		return &url.Error{Op: "Get", URL: "https://cfg.example/x", Err: tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}}
	}
	cases := []struct {
		name     string
		err      error
		cfgURL   string
		fallback string
		want     bool
	}{
		{"成功时不兜底", nil, "https://cfg.example/x", "https://def.example/y", false},
		{"4xx 兜底", statusErr(403), "https://cfg.example/x", "https://def.example/y", true},
		{"404 也兜底", statusErr(404), "https://cfg.example/x", "https://def.example/y", true},
		{"5xx 不兜底", statusErr(502), "https://cfg.example/x", "https://def.example/y", false},
		{"超时兜底（换地址是唯一还能试的动作）", context.DeadlineExceeded, "https://cfg.example/x", "https://def.example/y", true},
		{"域名解析失败兜底（换一个域名可能就好）", &net.DNSError{Err: "no such host", Name: "cfg.example", IsNotFound: true}, "https://cfg.example/x", "https://def.example/y", true},
		{"TLS 握手失败兜底", tlsHandshake(), "https://cfg.example/x", "https://def.example/y", true},
		{"极小响应（错误页）兜底", &tester.ReadExpectationError{URL: "https://cfg.example/x", Got: 25, Expected: 1 << 20}, "https://cfg.example/x", "https://def.example/y", true},
		{"连接被拒绝不兜底（端口没人监听，换地址也一样失败）", &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}, "https://cfg.example/x", "https://def.example/y", false},
		{"拨号失败不兜底（TCP 都没连上）", &url.Error{Op: "Get", URL: "https://cfg.example/x", Err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("no route to host")}}, "https://cfg.example/x", "https://def.example/y", false},
		// 【连接被中断则要兜底】链路建立过（本次已经连上对端），换一个地址能
		// 把"这条线路对某个站点不行"与"节点整体不行"分开 —— 实测里正是这个
		// 区别让用户以为健康节点坏了（见 tester.IsEndpointProblem 的注释）。
		{"连接被中断兜底（链路建立过，换地址能给出答案）", io.ErrUnexpectedEOF, "https://cfg.example/x", "https://def.example/y", true},
		// 【这条是本机实测抓到的坑】http.Client 返回的 *url.Error 始终实现
		// net.Error（Timeout 转发内层），所以"EOF 包在 url.Error 里"不能靠
		// Timeout() 来判 —— 那会把每一次"连接被中断"都误当成超时。
		{"连接被中断（包在 url.Error 里）也兜底", &url.Error{Op: "Get", URL: "https://cfg.example/x", Err: io.EOF}, "https://cfg.example/x", "https://def.example/y", true},
		{"地址本来就等于兜底地址：不重复打", statusErr(403), "https://def.example/y", "https://def.example/y", false},
		{"没有兜底地址：不兜底", statusErr(403), "https://cfg.example/x", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := shouldFallbackSpeedTest(c.err, c.cfgURL, c.fallback); got != c.want {
				t.Errorf("shouldFallbackSpeedTest = %v, want %v", got, c.want)
			}
		})
	}
}

// TestSpeedTestRunResolvesURLAndSeconds 钉死参数解析那一步：
// 地址为空时用兜底（生产环境 = 默认）地址，而不是把"地址为空"变成一次必然失败。
func TestSpeedTestRunResolvesURLAndSeconds(t *testing.T) {
	a := newTestApp(t, []config.Node{testNode("n1")}, config.Front{})

	srv, hits := fakeSpeedServer(t, http.StatusOK, 1<<20)

	node, _ := a.GetNode("n1")
	// 配置里没写测速地址（老配置/被手工改坏）：应当直接用兜底地址，一次就成。
	s := a.Settings()
	s.SpeedTestURL = ""
	s.SpeedTestSeconds = 0
	s.SpeedTestMaxMiB = 0
	a.speedTestRun(context.Background(), node, nil, s, srv.URL)

	got := nodeOf(t, a, "n1")
	if got.SpeedFailed || got.SpeedMBps <= 0 {
		t.Errorf("地址为空时应当按默认地址测出速度：%+v", got)
	}
	if n := atomic.LoadInt32(hits); n != 1 {
		t.Errorf("地址为空时应当只打一次（不需要「兜底」），实际 %d 次", n)
	}
	if view := a.Nodes()[0]; view.SpeedError != "" {
		t.Errorf("成功时不该有失败原因：%q", view.SpeedError)
	}
}

// TestSpeedTestRunHoldsByteCap 钉死"设置里的字节上限真的会传到下载上"。
//
// 【为什么要有这条】上限是这道改动的全部意义：如果 speedTestRun / speedTestWith
// 哪一层漏传（或者把 MiB 当成了字节），用户改设置就毫无效果，而速度数字照样正常
// —— 只有流量账单知道。所以这里不只看"测出了速度"，而是让假服务器**按 Range
// 请求头**决定吐多少字节，再看服务端一共发出去了多少：
//
//	上限 1 MiB + 假服务器老实遵守 Range → 服务端必须正好发出 1 MiB；
//	若上限没传下去，服务器会吐 8 MiB，断言立刻红。
func TestSpeedTestRunHoldsByteCap(t *testing.T) {
	const (
		capMiB     = 1
		capBytes   = int64(capMiB) * 1024 * 1024
		serverBody = 8 << 20 // 服务器"本来有" 8 MiB：上限必须把它挡住
	)

	var gotRange atomic.Value
	var served int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRange.Store(r.Header.Get("Range"))
		// 老实实现 Range：照着请求头只发那么多（这就是我们指望真实 CDN 做的事）。
		// 带上 accept-ranges 是为了让"Range 头确实发出去了 + 服务端确实只发了这么多"
		// 两件事在同一个用例里都能看到。
		w.Header().Set("Accept-Ranges", "bytes")
		from, to := int64(0), int64(serverBody-1)
		if h := r.Header.Get("Range"); strings.HasPrefix(h, "bytes=0-") {
			if v, err := strconv.ParseInt(strings.TrimPrefix(h, "bytes=0-"), 10, 64); err == nil && v < to {
				to = v
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, to, serverBody))
			w.Header().Set("Content-Length", strconv.FormatInt(to-from+1, 10))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.Header().Set("Content-Length", strconv.Itoa(serverBody))
			w.WriteHeader(http.StatusOK)
		}
		chunk := make([]byte, 32*1024)
		for written := from; written <= to; {
			n := len(chunk)
			if rest := to - written + 1; rest < int64(n) {
				n = int(rest)
			}
			if _, err := w.Write(chunk[:n]); err != nil {
				return
			}
			atomic.AddInt64(&served, int64(n))
			written += int64(n)
		}
	}))
	t.Cleanup(srv.Close)

	a := newTestApp(t, []config.Node{testNode("n1")}, config.Front{})
	node, _ := a.GetNode("n1")
	s := a.Settings()
	s.SpeedTestURL = srv.URL
	s.SpeedTestSeconds = 5
	s.SpeedTestMaxMiB = capMiB
	a.speedTestRun(context.Background(), node, nil, s, srv.URL)

	if r, _ := gotRange.Load().(string); r != "bytes=0-1048575" {
		t.Fatalf("请求头 Range = %q，want %q：字节上限没有传到下载上（或 Range 写错了）",
			r, "bytes=0-1048575")
	}
	if got := atomic.LoadInt64(&served); got != capBytes {
		t.Errorf("服务端一共发出 %d 字节，want %d：上限没有生效", got, capBytes)
	}

	got := nodeOf(t, a, "n1")
	if got.SpeedFailed || got.SpeedMBps <= 0 {
		t.Fatalf("撞上字节上限仍然是一次正常的测速，不该标记失败：%+v", got)
	}

	// 【速度必须按"实际用时"算，而不是按窗口长度】这条用例只有一个 MiB，
	// 本地回环上几十毫秒就读完了。若分母错用了 5 秒的窗口，读数会落在
	// 0.2 MB/s 量级；按实际用时算则一定是几十 MB/s。用这个量级差把
	// "分母用了窗口长度"这种错误钉死。
	if got.SpeedMBps < 1 {
		t.Errorf("速度 %.3f MB/s 明显偏低：1 MiB 在本地回环上不可能只跑出这个数，"+
			"分母八成用了采样窗口长度（5 秒）而不是实际用时", got.SpeedMBps)
	}
}

// stubSpeedServer 起一个"返回 200 + 极小错误页"的假服务器 —— 实测里默认测速
// 地址在真实节点上的形态（25 字节的 `CFS 1124`）。
func stubSpeedServer(t *testing.T) (*httptest.Server, *int32) {
	t.Helper()
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		stub := []byte("CFS 1124 not a big file\n")
		w.Header().Set("Content-Length", strconv.Itoa(len(stub)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(stub)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// TestSpeedStubPageFallsBackAndIsNotReportedAsSpeed 钉死"极小响应"这件事：
// 它既不能算成一次成功的测速（假速度），也不能让用户以为节点坏了 ——
// 它必须被识别成"这个地址没给测速数据"，然后换下一个地址。
func TestSpeedStubPageFallsBackAndIsNotReportedAsSpeed(t *testing.T) {
	a := newTestApp(t, []config.Node{testNode("n1")}, config.Front{})
	logs := captureLogs(a)

	stub, stubHits := stubSpeedServer(t)
	good, goodHits := fakeSpeedServer(t, http.StatusOK, 2<<20) // 2 MiB，够算出非 0 速度

	node, _ := a.GetNode("n1")
	a.speedTestWith(context.Background(), node, nil, stub.URL, []string{good.URL}, 1, testSpeedCapMiB, 5*time.Second)

	if n := atomic.LoadInt32(stubHits); n != 1 {
		t.Errorf("配置的地址应当只被请求 1 次，实际 %d 次", n)
	}
	if n := atomic.LoadInt32(goodHits); n != 1 {
		t.Errorf("极小响应必须触发换地址重试（否则一个地址的变化就会让所有节点报失败），实际 %d 次", n)
	}
	got := nodeOf(t, a, "n1")
	if got.SpeedFailed {
		t.Errorf("换了地址之后拿到了真数据，不该标记失败：%+v", got)
	}
	if got.SpeedMBps <= 0 {
		t.Errorf("应当写回真实速度，实际 %v", got.SpeedMBps)
	}
	if line := logLineContaining(logs(), "重试一次", "只返回了"); line == "" {
		t.Errorf("日志要说明这条地址只返回了几十字节、已换地址；实际日志：%v", logs())
	}
}

// TestSpeedFallbackChainIsTriedInOrderThenStops 钉死备用链的三条规则：
// 依次试、成功即停、全失败把每一条的原因都带回来。
//
// 【为什么要"依次试"而不是"一次只试一条"】实测里第一条默认地址（cachefly）
// 与第二条（Cloudflare）在真实节点上都不行，只有第三条能给数据。只试一次的
// 兜底等于没有兜底。
func TestSpeedFallbackChainIsTriedInOrderThenStops(t *testing.T) {
	a := newTestApp(t, []config.Node{testNode("n1")}, config.Front{})

	cfgSrv, cfgHits := stubSpeedServer(t)                       // 第一条：极小响应
	fb1, fb1Hits := fakeSpeedServer(t, http.StatusForbidden, 0) // 第二条：4xx
	fb2, fb2Hits := fakeSpeedServer(t, http.StatusOK, 2<<20)    // 第三条：成功
	fb3, fb3Hits := fakeSpeedServer(t, http.StatusOK, 2<<20)    // 第四条：不该再被试

	node, _ := a.GetNode("n1")
	a.speedTestWith(context.Background(), node, nil, cfgSrv.URL,
		[]string{fb1.URL, fb2.URL, fb3.URL}, 1, testSpeedCapMiB, 5*time.Second)

	for name, c := range map[string]struct {
		hits *int32
		want int32
	}{
		"配置地址":     {cfgHits, 1},
		"备用1(403)": {fb1Hits, 1},
		"备用2(成功)":  {fb2Hits, 1},
		"备用3":      {fb3Hits, 0}, // 成功即停：不该再打后面那条
	} {
		if got := atomic.LoadInt32(c.hits); got != c.want {
			t.Errorf("%s 被请求 %d 次，want %d", name, got, c.want)
		}
	}
	if got := nodeOf(t, a, "n1"); got.SpeedFailed || got.SpeedMBps <= 0 {
		t.Errorf("最终成功了就不该标记失败：%+v", got)
	}
}

// TestSpeedFallbackChainExhaustedKeepsEveryReason 钉死"备用链全失败时，
// 每一条地址的原因都要留给用户"。
//
// 只报最后一条的话，用户换回默认地址之后仍然不知道原来那条错在哪 ——
// 而"原来那条为什么不可用"正是他要判断该不该改设置的依据。
func TestSpeedFallbackChainExhaustedKeepsEveryReason(t *testing.T) {
	a := newTestApp(t, []config.Node{testNode("n1")}, config.Front{})

	cfgSrv, _ := stubSpeedServer(t)
	fb1, _ := fakeSpeedServer(t, http.StatusForbidden, 0)
	fb2, _ := stubSpeedServer(t)

	node, _ := a.GetNode("n1")
	a.speedTestWith(context.Background(), node, nil, cfgSrv.URL,
		[]string{fb1.URL, fb2.URL}, 1, testSpeedCapMiB, 5*time.Second)

	got := nodeOf(t, a, "n1")
	if !got.SpeedFailed {
		t.Fatal("三条地址都不行，应当标记失败")
	}
	if got.TestFailed {
		t.Error("地址的问题不等于节点无效")
	}
	view := a.Nodes()[0]
	for _, want := range []string{"配置的地址失败", "只返回了", "403", "备用地址也都不行"} {
		if !strings.Contains(view.SpeedError, want) {
			t.Errorf("SpeedError 应当包含 %q，实际 %q", want, view.SpeedError)
		}
	}
	// 三条地址都该在原因里出现（用户要能逐条核对）。
	for _, u := range []string{cfgSrv.URL, fb1.URL, fb2.URL} {
		if !strings.Contains(view.SpeedError, u) {
			t.Errorf("原因里缺少地址 %s：%q", u, view.SpeedError)
		}
	}
}

// TestSpeedConnDropFallsBackButIsStillNamed 钉死"连接被中断时换一个地址再试，
// 但原因文案仍然是「连接被中断」"。
//
// 【为什么这一类要兜底】实测里"读完请求就 EOF"最常见的原因是这一条**线路**
// 对某个站点不行（同一个节点换一个地址立刻拿到完整数据）。换地址是唯一能
// 把"线路对这个站点不行"与"节点整体不行"分开的动作。
func TestSpeedConnDropFallsBackButIsStillNamed(t *testing.T) {
	a := newTestApp(t, []config.Node{testNode("n1")}, config.Front{})
	logs := captureLogs(a)

	// 一个"读完请求就关掉、一个字节都不回"的地址 → 连接被中断。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败：%v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go func(c net.Conn) {
				buf := make([]byte, 4096)
				_, _ = c.Read(buf)
				_ = c.Close()
			}(c)
		}
	}()

	fb, fbHits := fakeSpeedServer(t, http.StatusOK, 1<<20)

	node, _ := a.GetNode("n1")
	a.speedTestWith(context.Background(), node, nil, "http://"+ln.Addr().String()+"/100mb.test",
		[]string{fb.URL}, 1, testSpeedCapMiB, 3*time.Second)

	if n := atomic.LoadInt32(fbHits); n != 1 {
		t.Errorf("连接被中断应当换一个地址再试一次，实际试了 %d 次", n)
	}
	// 换了地址之后拿到了数据 → 不该再标记失败，但原始原因仍要在日志里。
	if got := nodeOf(t, a, "n1"); got.SpeedFailed {
		t.Errorf("换了地址拿到了数据，不该标记失败：%+v", got)
	}
	if line := logLineContaining(logs(), "连接被中断", "重试一次"); line == "" {
		t.Errorf("日志要说明这条地址被中断、已换地址；实际日志：%v", logs())
	}
}

// TestSpeedDialFailureDoesNotFallBack 钉死"TCP 都没连上时不换地址"。
//
// 与上面那条的区别只有一点，但含义相反：拨号失败说明这台服务器根本连不上，
// 换任何地址都会一样失败，多试只是多花一个采样窗口。
func TestSpeedDialFailureDoesNotFallBack(t *testing.T) {
	a := newTestApp(t, []config.Node{testNode("n1")}, config.Front{})

	fb, fbHits := fakeSpeedServer(t, http.StatusOK, 1<<20)

	node, _ := a.GetNode("n1")
	// deadURL 是一个"确定没人监听"的地址 → 拨号阶段就被拒。
	a.speedTestWith(context.Background(), node, nil, deadURL(t), []string{fb.URL}, 1, testSpeedCapMiB, 3*time.Second)

	if n := atomic.LoadInt32(fbHits); n != 0 {
		t.Errorf("拨号失败不该换地址重试，实际试了 %d 次", n)
	}
	if view := a.Nodes()[0]; !strings.Contains(view.SpeedError, "连接被拒绝") {
		t.Errorf("失败原因应当说明是「连接被拒绝」，实际 %q", view.SpeedError)
	}
}

// TestOtherFallbacksSkipsPrimary 钉死"备用链里不会重复出现主地址"。
//
// 【为什么值得一个用例】重复一条等于用同一个地址白打一遍：多花一整个采样窗口
// 和几十 MiB 流量，还会让日志看起来像"试了三个地址"。
func TestOtherFallbacksSkipsPrimary(t *testing.T) {
	primary := config.SpeedTestFallbackURLs[0]
	got := otherFallbacks(primary)
	if len(got) != len(config.SpeedTestFallbackURLs)-1 {
		t.Fatalf("应当排掉主地址后剩 %d 条，实际 %d 条：%v",
			len(config.SpeedTestFallbackURLs)-1, len(got), got)
	}
	for _, u := range got {
		if u == primary {
			t.Errorf("备用链里不该再出现主地址 %s：%v", primary, got)
		}
	}
	// 主地址不在链里时，整条链都应当保留。
	if got := otherFallbacks("https://example.invalid/x"); len(got) != len(config.SpeedTestFallbackURLs) {
		t.Errorf("主地址不在链里时应当全部保留，实际 %v", got)
	}
}
