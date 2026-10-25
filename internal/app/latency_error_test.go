package app

import (
	"context"
	"net"
	"net/url"
	"strings"
	"testing"

	"github.com/murongruolan/picohop/internal/config"
	"github.com/murongruolan/picohop/internal/tester"
)

// 本文件钉死"失败原因不止测速一列有，延迟那一列也要有，而且要说人话"。
//
// 缺陷原貌：界面上「延迟」与「速度」两列失败时都只有"失败"两个字。速度列在前几轮
// 已经能悬停看到原因（NodeView.SpeedError），延迟列没有 —— 而延迟失败往往才是
// "这个节点到底能不能用"的关键证据（TCP 通、真连接不通）。原因只写在后端日志里，
// 用户只能来问。

// dialRefusedErrText 用真实的"端口没人监听"错误造出 runOneTest 会写进视图的那段
// 文本（分类 + 原文）。刻意不用手搓错误：分类的判据（syscall.Errno）只有在真实
// 错误上才验证得到，而 Windows 的 errno 与 Unix 的常量本来就不是一回事。
func dialRefusedErrText(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("起临时监听失败：%v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close() // 立刻关掉：接下来连它必然是"连接被拒绝"

	conn, derr := net.Dial("tcp", addr)
	if derr == nil {
		_ = conn.Close()
		t.Fatalf("期望连接被拒绝，实际连上了 %s", addr)
	}
	// http.Client 会把拨号错误包进 url.Error，这里同样包一层 —— 与真实路径同形。
	wrapped := &url.Error{Op: "Get", URL: "https://" + addr + "/100mb.test", Err: derr}
	reason, raw := tester.FailReason(wrapped)
	return reason + "：" + raw
}

// TestLatencyFailureReasonReachesView 钉死"延迟失败的原因随视图到达界面"。
func TestLatencyFailureReasonReachesView(t *testing.T) {
	a := newTestApp(t, []config.Node{testNode("n1")}, config.Front{})
	errText := dialRefusedErrText(t)
	if !strings.Contains(errText, "连接被拒绝") {
		t.Fatalf("用例前提不成立：期望分类里出现「连接被拒绝」，实际 %q", errText)
	}

	a.updateTest("n1", TestReal, false, measured{errText: errText})

	view := a.Nodes()[0]
	if !view.LatencyFailed {
		t.Fatal("没测出数值应当标记延迟列过期")
	}
	if view.LatencyError == "" {
		t.Fatal("延迟失败的原因必须随视图带给界面，否则用户只看到「失败」两个字")
	}
	// 分类（能行动）与原文（能核对）都要在。
	for _, want := range []string{"连接被拒绝", "dial"} {
		if !strings.Contains(view.LatencyError, want) {
			t.Errorf("LatencyError 应当同时有分类与原文，缺 %q：%q", want, view.LatencyError)
		}
	}
}

// TestLatencyReasonClearedOnSuccess 钉死"成功之后不留过期原因"。
//
// 与测速同一理由：留着会让用户照着一条已经不适用的原因去改设置。
func TestLatencyReasonClearedOnSuccess(t *testing.T) {
	a := newTestApp(t, []config.Node{testNode("n1")}, config.Front{})

	a.updateTest("n1", TestReal, false, measured{errText: dialRefusedErrText(t)})
	if v := a.Nodes()[0]; v.LatencyError == "" {
		t.Fatal("先要有原因，这个用例才有意义")
	}
	a.updateTest("n1", TestReal, false, measured{ok: true, ms: 120})
	v := a.Nodes()[0]
	if v.LatencyError != "" {
		t.Errorf("成功之后不该再挂着失败原因：%q", v.LatencyError)
	}
	if v.LatencyFailed {
		t.Error("成功之后不该再标记为失败")
	}
}

// TestLatencyReasonEmptyDoesNotWipePrevious 钉死"空原因不把上一次的原因抹掉"。
//
// 有些失败路径拿不到可读原因（例如调用方没给）。这时候写空的等于把用户唯一
// 能看的线索删掉 —— 而"上一次为什么失败"恰恰是他此刻要判断的依据。
func TestLatencyReasonEmptyDoesNotWipePrevious(t *testing.T) {
	a := newTestApp(t, []config.Node{testNode("n1")}, config.Front{})

	a.updateTest("n1", TestTCP, false, measured{errText: "超时：dial tcp: i/o timeout"})
	a.updateTest("n1", TestTCP, false, measured{}) // 这次没给原因
	if v := a.Nodes()[0]; !strings.Contains(v.LatencyError, "超时") {
		t.Errorf("空原因不该抹掉上一次的原因，实际 %q", v.LatencyError)
	}
}

// TestSpeedAndLatencyReasonsAreIndependent 钉死两列的原因互不覆盖。
//
// 【为什么值得一个用例】两列共用同一套"空原因不清旧值"的规则，很容易在实现里
// 被写进同一个 map —— 那样测速失败会把延迟的原因顶掉，反之亦然。
func TestSpeedAndLatencyReasonsAreIndependent(t *testing.T) {
	a := newTestApp(t, []config.Node{testNode("n1")}, config.Front{})

	a.updateTest("n1", TestReal, false, measured{errText: "延迟的原因"})
	a.updateTest("n1", TestSpeed, false, measured{errText: "测速的原因"})

	v := a.Nodes()[0]
	if !strings.Contains(v.LatencyError, "延迟的原因") {
		t.Errorf("延迟原因被顶掉了：%q", v.LatencyError)
	}
	if !strings.Contains(v.SpeedError, "测速的原因") {
		t.Errorf("测速原因不对：%q", v.SpeedError)
	}
}

// TestRunOneTestWritesLatencyReason 是端到端的一条：真的跑一次 runOneTest（真连接），
// 目标节点根本连不上，界面拿到的那句话里必须有分类。
//
// 【为什么要跑 runOneTest 而不是直接调 updateTest】中间还隔着 writeTestResult、
// measured.errText 的传递、以及"取消后不写"那道闸门 —— 只调 updateTest 验不到它们。
func TestRunOneTestWritesLatencyReason(t *testing.T) {
	node := testNode("n1")
	// 节点服务器指向一个确定没人监听的地址（测试链路会在这里失败）。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("起临时监听失败：%v", err)
	}
	node.Server = strings.Split(ln.Addr().String(), ":")[0]
	node.Port = ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	a := newTestApp(t, []config.Node{node}, config.Front{})
	a.runOneTest(context.Background(), node, TestTCP)

	v := a.Nodes()[0]
	if !v.LatencyFailed {
		t.Fatal("连不上应当标记延迟列失败")
	}
	if !strings.Contains(v.LatencyError, "连接被拒绝") {
		t.Errorf("延迟失败原因应当能区分出「连接被拒绝」，实际 %q", v.LatencyError)
	}
}
