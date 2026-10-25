package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
	a.speedTestWith(context.Background(), node, nil, cfgSrv.URL+"/speed", fbSrv.URL+"/speed", 1, 3*time.Second)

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
	if line := logLineContaining(logs(), "配置的测速地址", "已改用默认地址"); line == "" {
		t.Errorf("日志里应当说明配置的地址不可用、已改用默认地址；实际日志：%v", logs())
	}

	// 界面那两个字要能看到原因（NodeView.SpeedError → NodeCell.vue 的悬停）。
	view := a.Nodes()[0]
	for _, want := range []string{"403", "配置的地址失败", "默认地址也失败"} {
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
	a.speedTestWith(context.Background(), node, nil, cfgSrv.URL, fbSrv.URL, 1, 5*time.Second)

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
	a.speedTestWith(context.Background(), node, nil, cfgSrv.URL, fbSrv.URL, 1, 5*time.Second)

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
	a.speedTestWith(context.Background(), node, nil, deadURL(t), fbSrv.URL, 1, 3*time.Second)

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

// TestSpeedTimeoutDoesNotFallback 钉死"超时不兜底"，且超时要说得出是超时。
func TestSpeedTimeoutDoesNotFallback(t *testing.T) {
	a := newTestApp(t, []config.Node{testNode("n1")}, config.Front{})

	stall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done() // 收下连接但永不响应，直到客户端放弃
		_ = w
	}))
	t.Cleanup(stall.Close)

	fbSrv, fbHits := fakeSpeedServer(t, http.StatusOK, 1<<20)

	node, _ := a.GetNode("n1")
	// 故意给一个很短的建链预算，让用例几秒钟内跑完（生产值的下限是 15s，
	// 见 speedTestSetup —— 这里只验规则，不验那个数字）。
	a.speedTestWith(context.Background(), node, nil, stall.URL, fbSrv.URL, 1, 400*time.Millisecond)

	got := nodeOf(t, a, "n1")
	if got.TestFailed {
		t.Error("超时不得把节点判成无效")
	}
	if !got.SpeedFailed {
		t.Error("超时同样属于「这次没测出数值」")
	}
	if n := atomic.LoadInt32(fbHits); n != 0 {
		t.Errorf("超时不该触发兜底，实际试了 %d 次", n)
	}
	if view := a.Nodes()[0]; !strings.Contains(view.SpeedError, "超时") {
		t.Errorf("失败原因应当说明是超时，实际 %q", view.SpeedError)
	}
}

// TestSpeedTestSetupLinksToSeconds 钉死"建链预算与采样时长联动"的取值规则。
//
// 8 秒（默认）时仍是 15 秒 —— 与改动之前完全一致，不给现有用户换行为；
// 采样窗口更长时按窗口给，总预算随用户设置自然放大。
func TestSpeedTestSetupLinksToSeconds(t *testing.T) {
	cases := []struct {
		secs int
		want time.Duration
	}{
		{-1, 15 * time.Second}, // 非法值：下限
		{0, 15 * time.Second},  // 没设过：下限
		{1, 15 * time.Second},
		{8, 15 * time.Second},  // 默认值：与改动前一致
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
func TestShouldFallbackSpeedTestRule(t *testing.T) {
	statusErr := func(code int) error {
		return &tester.StatusError{Code: code, Status: strconv.Itoa(code), URL: "https://cfg.example/x"}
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
		{"超时不兜底", context.DeadlineExceeded, "https://cfg.example/x", "https://def.example/y", false},
		{"连不上不兜底", errors.New("dial tcp: connect: connection refused"), "https://cfg.example/x", "https://def.example/y", false},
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
