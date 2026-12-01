package app

import (
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

// 本文件钉死"逐条可见"：一个节点测完，它的结果必须**当场**广播出去，
// 而不是等整批测完才一起广播。
//
// 【为什么值得专门一条用例】使用者报告"多选/全选测 TCP 延迟、真连接延迟、速度时，
// 要等全部测完界面才更新"。整条链路上有两处会造出这个现象，其中后端这一处是
// **必须存在**的：internal/app/test.go 的 updateTest 在写回一个节点之后立刻广播
// EventTestDone（文本 "<id>\0<kind>"），界面靠它把那一行从"测试中"放出来。
// 在这条用例出现之前，没有任何测试盯着"它是逐条广播、不是批次末尾广播" —— 谁把
// 那条 emit 挪到派发循环之后（例如为了少刷几次整表），界面立刻退回"等全部测完"，
// 而当时所有测试一条都不会红。
//
// 【怎么做到不靠网络快慢、也不靠运气】
// 用订阅者在**慢节点**的结果日志上设卡：那行日志写在 write 之前（见 test.go 的
// TestTCP 分支），卡住它就等于这个节点永远测不完、整批也就永远不结束。此时另一个
// 节点（本机回环监听，握手必然立刻成功）已经测完，于是可以断言：整批还在跑、
// 慢节点连结论都还没有，而快节点的结果**已经广播出来了**。
// 卡点用的是 test_cancel_test.go 里同一手法（订阅者故意慢返回，把某个瞬间变成
// 可控的同步点，而不是去赌真实网络谁先谁后）。
func TestTestDoneIsBroadcastPerNodeBeforeBatchEnds(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("起本地监听失败：%v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	mk := func(id, name string) config.Node {
		return config.Node{
			ID: id, Name: name, Protocol: config.ProtocolSOCKS5,
			Server: "127.0.0.1", Port: port,
		}
	}
	a := newTestApp(t, []config.Node{mk("slow", "慢"), mk("fast", "快")}, config.Front{})

	// 并发 2：两个节点同时派发，快节点不必排队等慢节点。
	s := a.Settings()
	s.TestConcurrency = 2
	if err := a.SetSettings(s); err != nil {
		t.Fatalf("设置测试并发失败：%v", err)
	}

	var mu sync.Mutex
	var events []Event // 事件顺序：后面用它验"结果广播都排在批次结束之前"
	var gateOnce, fastOnce, batchOnce, releaseOnce sync.Once
	slowGated := make(chan struct{})
	fastDone := make(chan struct{})
	batchDone := make(chan struct{})
	releaseSlow := make(chan struct{})
	release := func() { releaseOnce.Do(func() { close(releaseSlow) }) }

	// 收尾（成功与中途 Fatal 两条路都走这里）：先放掉被卡住的节点，再等整批退出，
	// 免得 t.Cleanup 里的 Close 与仍在跑的测试协程抢同一把锁。
	defer func() {
		release()
		deadline := time.Now().Add(10 * time.Second)
		for a.Testing() && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
	}()

	unsub := a.Subscribe(func(e Event) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()

		// 「慢」的结果日志（成功与失败两条路都带"TCP 延迟"四个字）：它写在 write
		// 之前，卡住这里 = 这个节点不再往前走、整批不会结束。
		if e.Kind == EventLog && strings.Contains(e.Text, "「慢」") && strings.Contains(e.Text, "TCP 延迟") {
			gateOnce.Do(func() {
				close(slowGated)
				<-releaseSlow
			})
			return
		}
		if e.Kind == EventTestDone && e.Text == "fast\x00"+TestTCP {
			fastOnce.Do(func() { close(fastDone) })
		}
		if e.Kind == EventNodes {
			batchOnce.Do(func() { close(batchDone) })
		}
	})
	defer unsub()

	if err := a.TestNodes([]string{"slow", "fast"}, TestTCP); err != nil {
		t.Fatalf("启动测试失败：%v", err)
	}

	waitSignal(t, slowGated, "「慢」的结果日志（卡点没生效）")
	// 【本用例的核心断言】「慢」被卡住时整批不可能结束，所以只要这条广播到了，
	// 就证明它是**逐条**发出来的；反过来（批次末尾才广播）这里必然超时。
	waitSignal(t, fastDone, "「快」的结果广播（整批还被「慢」卡着，说明结果不是逐条广播的：界面只能等全部测完）")

	if !a.Testing() {
		t.Fatal("「慢」还卡在测试里，整批不该已经结束")
	}
	if got := testNodeByID(t, a, "slow"); !got.TestedAt.IsZero() || got.LatencyMs != 0 {
		t.Fatalf("「慢」还没测完，不该先有结论：testedAt=%v latencyMs=%d", got.TestedAt, got.LatencyMs)
	}
	if got := testNodeByID(t, a, "fast"); got.TestedAt.IsZero() || got.TestFailed {
		t.Fatalf("「快」的结论应当已经写回节点：testedAt=%v testFailed=%v", got.TestedAt, got.TestFailed)
	}

	// 放行「慢」，等整批结束。
	release()
	// Testing becomes false before persistence and the final nodes event.
	waitSignal(t, batchDone, "批次结束的 nodes 事件")

	mu.Lock()
	defer mu.Unlock()
	// 两个节点各有一条属于自己的 testDone（逐条，而不是末尾一次性汇总），
	// 且都排在批次结束的那条 nodes 事件之前。
	lastNodes := -1
	for i, e := range events {
		if e.Kind == EventNodes {
			lastNodes = i
		}
	}
	if lastNodes < 0 {
		t.Fatal("没有看到批次结束的 nodes 事件")
	}
	doneAt := map[string]int{}
	for i, e := range events {
		if e.Kind == EventTestDone {
			doneAt[e.Text] = i
		}
	}
	for _, want := range []string{"slow\x00" + TestTCP, "fast\x00" + TestTCP} {
		i, ok := doneAt[want]
		if !ok {
			t.Fatalf("缺少 %q 的逐条广播，实际收到 %v", want, doneAt)
		}
		if i > lastNodes {
			t.Fatalf("%q 的广播排在批次结束之后（位置 %d，批次结束在 %d）", want, i, lastNodes)
		}
	}
	// 反过来钉住"逐条广播"不等于"少测了节点"：整批结束后两个节点都必须有结论。
	for _, id := range []string{"slow", "fast"} {
		if got := testNodeByID(t, a, id); got.TestedAt.IsZero() {
			t.Fatalf("整批结束后「%s」应当有测试结论", id)
		}
	}
}

// waitSignal 等一个信号，超时就把"等的是什么"报出来。
func waitSignal(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("5 秒内没等到%s", what)
	}
}

// testNodeByID 取一个节点配置的当前副本（按 ID）。
func testNodeByID(t *testing.T, a *App, id string) config.Node {
	t.Helper()
	for _, n := range a.NodeConfigs() {
		if n.ID == id {
			return n
		}
	}
	t.Fatalf("节点 %q 不存在", id)
	return config.Node{}
}
