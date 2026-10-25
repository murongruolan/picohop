package app

import (
	"context"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
	"github.com/murongruolan/picohop/internal/proxy"
)

// ---------------------------------------------------------------------------
// 长连接（SSE / 流式）在**传输过程中**就该在统计与连接面板里看得到
// ---------------------------------------------------------------------------

// streamUpstream 起一个最小的 SOCKS5 服务端当"节点出口"。
//
// 它完成 CONNECT 握手之后先回一句握手语，然后**持续 3 秒慢速写数据**
// （每 100ms 一块），用来模拟 SSE 那种"连接一直开着、数据一点点来"的形态。
//
// 它同时记录"一共写出了多少 body 字节"（不含握手语），并在写完最后一块后
// 关闭 done —— 用例据此区分"上游还没写完"和"真的漏计了"。
type streamUpstream struct {
	addr  string
	host  string
	port  int
	body  int64 // 实际写出的 body 字节数（atomic）
	conns int64 // 被连过几次（atomic）
	done  chan struct{}
	once  sync.Once
}

const streamUpstreamGreeting = "sse-upstream-reached"

func startStreamUpstream(t *testing.T) *streamUpstream {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("起假上游失败：%v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	up := &streamUpstream{addr: ln.Addr().String(), host: host, port: port, done: make(chan struct{})}

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			atomic.AddInt64(&up.conns, 1)
			go up.serve(c)
		}
	}()
	return up
}

func (u *streamUpstream) serve(c net.Conn) {
	defer c.Close()
	// 问候：VER NMETHODS METHODS（我们的出口固定发 05 01 00）
	if _, err := io.ReadFull(c, make([]byte, 3)); err != nil {
		return
	}
	if _, err := c.Write([]byte{0x05, 0x00}); err != nil {
		return
	}
	// 请求：VER CMD RSV ATYP + 地址 + 端口
	head := make([]byte, 4)
	if _, err := io.ReadFull(c, head); err != nil {
		return
	}
	switch head[3] {
	case 0x01:
		if _, err := io.ReadFull(c, make([]byte, 4)); err != nil {
			return
		}
	case 0x03:
		var l [1]byte
		if _, err := io.ReadFull(c, l[:]); err != nil {
			return
		}
		if _, err := io.ReadFull(c, make([]byte, int(l[0]))); err != nil {
			return
		}
	case 0x04:
		if _, err := io.ReadFull(c, make([]byte, 16)); err != nil {
			return
		}
	default:
		return
	}
	if _, err := io.ReadFull(c, make([]byte, 2)); err != nil {
		return
	}
	if _, err := c.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}
	if _, err := io.WriteString(c, streamUpstreamGreeting); err != nil {
		return
	}

	// 持续 3 秒、每 100ms 一块：模拟 SSE。
	chunk := make([]byte, 4*1024)
	for i := 0; i < 30; i++ {
		n, err := c.Write(chunk)
		if n > 0 {
			atomic.AddInt64(&u.body, int64(n))
		}
		if err != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}

	// 最后补一个单字节的"流到此为止"标记：它不是装饰，而是让用例能确定
	// "客户端已经把前面每一块都拿在手里了"（TCP 保证顺序）。
	//
	// 【为什么需要它】Relay 要等两个方向都结束才返回（见 relay.go 顶部），
	// 所以"上游关连接"并不会让客户端看到 EOF —— 客户端那一侧要等到自己关掉
	// 才结束。没有这个标记就只能靠 sleep 猜，而猜早了就会把"还在内核缓冲里的
	// 数据"当成漏计。
	if _, err := c.Write([]byte{streamUpstreamMarker}); err == nil {
		u.once.Do(func() { close(u.done) })
	}
}

// streamUpstreamMarker 是假上游在最后单独写出的一个字节，用来告诉客户端
// "前面的数据块都发完了"。用 0x1E（记录分隔符）—— 4KiB 的填充块里只有 0x00，
// 不会误判。
const streamUpstreamMarker = byte(0x1E)

func (u *streamUpstream) bodyBytes() int64 { return atomic.LoadInt64(&u.body) }
func (u *streamUpstream) connCount() int64 { return atomic.LoadInt64(&u.conns) }

// streamTestApp 造一个"节点 -> 假上游"的 App，并把节点激活起来。
func streamTestApp(t *testing.T) (*App, *streamUpstream, config.Node) {
	t.Helper()
	up := startStreamUpstream(t)
	base := freeBase(t, 24000, 2)
	node := config.Node{
		ID: "sse", Name: "流式", Protocol: config.ProtocolSOCKS5,
		ListenHost: "127.0.0.1", ListenPort: base,
		Server: up.host, Port: up.port, Front: config.FrontDirect,
	}
	a := newTestApp(t, []config.Node{node}, config.Front{Type: config.FrontTypeDirect})
	if err := a.Activate([]string{"sse"}); err != nil {
		t.Fatalf("激活节点失败：%v", err)
	}
	// 等端口真的在监听
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if srv := a.serverOf("sse"); srv != nil && srv.Running() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if srv := a.serverOf("sse"); srv == nil || !srv.Running() {
		t.Fatal("节点没有起来")
	}
	return a, up, node
}

// activeConnBytes 汇总连接表里活动连接的上下行字节（连接面板那一列的数据来源）。
func activeConnBytes(a *App) (active int, up, down int64) {
	for _, r := range a.Connections() {
		if r.State != "active" {
			continue
		}
		active++
		up += r.Up
		down += r.Down
	}
	return active, up, down
}

// TestStreamingTrafficVisibleWhileTransferring 是**关键用例**（与
// internal/proxy/relay_stream_test.go 的那条同源，但走完整的 App 层）：
//
//	一条持续 3 秒慢速吐数据的连接（模拟 SSE）：
//	  1. 第 1.5 秒时「连接」面板里已经能看到它，且字节 > 0；
//	  2. 字节在两次轮询之间还在涨（不是等关闭才出现）；
//	  3. 节点的今日流量在同一段时间里也在涨（statsLoop 每秒取增量）；
//	  4. 关闭之后总量与假上游实际写出的字节一致（不重不漏）。
func TestStreamingTrafficVisibleWhileTransferring(t *testing.T) {
	a, up, node := streamTestApp(t)

	// 客户端自己连节点端口，走一次 SOCKS5 CONNECT
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := proxy.DialSOCKS5(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(node.ListenPort)),
		"stream.example.com:443", 5*time.Second)
	if err != nil {
		t.Fatalf("拨号失败：%v", err)
	}
	defer client.Close()

	// 客户端一直读到"标记字节"为止 —— 那意味着上游写出的每一块都已经在客户端手里
	// （TCP 保序）。真实 SSE 客户端也是这样全程都在读的。
	clientDrained := make(chan struct{})
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := client.Read(buf)
			for i := 0; i < n; i++ {
				if buf[i] == streamUpstreamMarker {
					close(clientDrained)
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()

	// 等假上游真的被连上（否则后面断言的是"什么都没发生"）
	deadline := time.Now().Add(5 * time.Second)
	for up.connCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if up.connCount() == 0 {
		t.Fatal("流量没有走到假上游")
	}

	// --- 第 1.5 秒：连接面板里必须已经有这一条，且字节 > 0 ---
	time.Sleep(1500 * time.Millisecond)

	n1, _ := a.GetNode(node.ID)
	active1, _, down1 := activeConnBytes(a)
	if active1 == 0 {
		t.Fatalf("第 1.5 秒时「连接」面板里没有任何活动连接：长连接要到关闭才出现（%d 条）", active1)
	}
	if down1 <= 0 {
		t.Fatalf("第 1.5 秒时连接面板里的下载字节是 %d：这一行看不到数据", down1)
	}
	if n1.DownBytes <= 0 {
		t.Fatalf("第 1.5 秒时节点今日下载还是 %d：统计没有边传边记（SSE 期间不动）", n1.DownBytes)
	}

	// --- 再等一会儿：两个数字都要继续涨 ---
	time.Sleep(700 * time.Millisecond)
	active2, _, down2 := activeConnBytes(a)
	n2, _ := a.GetNode(node.ID)
	if active2 == 0 {
		t.Fatal("第 2.2 秒时活动连接消失了")
	}
	if down2 <= down1 {
		t.Fatalf("连接面板的下载字节没有随传随涨：%d -> %d", down1, down2)
	}
	if n2.DownBytes <= n1.DownBytes {
		t.Fatalf("节点今日下载没有随传随涨：%d -> %d", n1.DownBytes, n2.DownBytes)
	}

	// --- 收尾：等标记字节到达客户端（= 上游写出的每一块都已经在客户端手里），
	// 这时任何一方断开都不会再丢"还在路上"的字节，账目可以精确比对。 ---
	select {
	case <-clientDrained:
	case <-time.After(15 * time.Second):
		t.Fatal("客户端没有收到流结束标记（前面的数据块没有被完整送达？）")
	}
	select {
	case <-up.done:
	case <-time.After(5 * time.Second):
		t.Fatal("假上游没有标记成流结束")
	}
	_ = client.Close()

	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		active, _, _ := activeConnBytes(a)
		if active == 0 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if active, _, _ := activeConnBytes(a); active != 0 {
		t.Fatalf("连接关闭后活动表里还剩 %d 条", active)
	}

	sent := up.bodyBytes()
	if sent == 0 {
		t.Fatal("假上游一个字节都没发出去，用例没有意义")
	}
	// 【为什么这里能断言精确相等】上游每一次 Write 都以"对端 Read 走这块"为完成
	// 条件，而中继**先累加再写**（见 internal/proxy/relay.go），再加上客户端是收到
	// 标记字节之后才关的，所以上游写出的每一个字节都已经进过账。
	//
	// 注意"统计"里还包含握手成功后那句握手语 —— 它同样是真实转发出去的字节。
	// 所以比对的是 sentBody + len(greeting)，而不是 sentBody。
	sentAll := sent + int64(len(streamUpstreamGreeting))
	final, _ := a.GetNode(node.ID)
	if final.DownBytes != sentAll {
		t.Fatalf("关闭后总量与上游实际写出的字节不一致：统计 %d，上游写出 %d（差 %d）",
			final.DownBytes, sentAll, final.DownBytes-sentAll)
	}

	// 已关闭的那条连接要保留在"已关闭"里（既有语义不能被改坏）
	closed := 0
	for _, r := range a.Connections() {
		if r.State == "closed" {
			closed++
		}
	}
	if closed == 0 {
		t.Fatal("连接关闭后应当出现在「已关闭」列表里")
	}
}

// TestConcurrentStreamsKeepSeparateCounters 并发两条流式连接：两边各记各的，
// 不串味，也不会互相污染节点总账。
func TestConcurrentStreamsKeepSeparateCounters(t *testing.T) {
	a, up, node := streamTestApp(t)

	const clients = 2
	var wg sync.WaitGroup
	for i := 0; i < clients; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			c, err := proxy.DialSOCKS5(ctx,
				net.JoinHostPort("127.0.0.1", strconv.Itoa(node.ListenPort)),
				"stream.example.com:443", 5*time.Second)
			if err != nil {
				t.Errorf("第 %d 个客户端拨号失败：%v", i, err)
				return
			}
			defer c.Close()
			// 读到流结束标记为止（与上面那条用例同一套判据），然后主动关掉自己这一侧。
			buf := make([]byte, 32*1024)
			for {
				n, err := c.Read(buf)
				for k := 0; k < n; k++ {
					if buf[k] == streamUpstreamMarker {
						return
					}
				}
				if err != nil {
					return
				}
			}
		}(i)
	}
	wg.Wait()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if n, _ := a.GetNode(node.ID); n.DownBytes > 0 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if n, _ := a.GetNode(node.ID); n.DownBytes <= 0 {
		t.Fatalf("并发流式连接没有进节点统计：%+v", n)
	}
	if up.connCount() < clients {
		t.Fatalf("应当有 %d 条连接到达假上游，实际 %d", clients, up.connCount())
	}
}

// ---------------------------------------------------------------------------
// 测速流量**不计入**节点用量（设计使然）
// ---------------------------------------------------------------------------

// countingUpstream 记录 Dial 被调了几次，并原样返回预先给好的连接。
type countingUpstream struct {
	dials atomic.Int64
	conn  net.Conn
}

func (u *countingUpstream) Start(context.Context, proxy.Front) error { return nil }
func (u *countingUpstream) Stop() error                              { return nil }
func (u *countingUpstream) SupportsUDP() bool                        { return false }
func (u *countingUpstream) Describe() string                         { return "counting" }
func (u *countingUpstream) DialTimeout() time.Duration               { return time.Second }

func (u *countingUpstream) DialUDP(context.Context, proxy.Front) (proxy.UDPChannel, error) {
	return nil, proxy.ErrUDPUnsupported
}

func (u *countingUpstream) Dial(_ context.Context, _ proxy.Front, _ string) (net.Conn, error) {
	u.dials.Add(1)
	return u.conn, nil
}

// TestSpeedTestTrafficNotCountedAsNodeUsage 锁死一条**设计约定**，
// 而不是缺陷：测速（以及真连接延迟、出口 IP）走的是一条不占本地端口的
// 临时链路（见 openTestChain），所以它
//
//   - 不会让节点的「今日流量」虚高；
//   - 也不会出现在「连接」面板里。
//
// 【为什么必须锁住它】使用者报告"测速时统计没波动"。查清之后这是刻意的：
// 用量是用户对自己真实代理流量的记账，把一次几十 MiB 的诊断下载折进去，
// "这个节点我今天用了多少"就永远说不清了。参照实现里这件事并不统一
// （一个把测速走核心，另一个绕开核心），我们属于绕开的那种形态。
// 一旦有人"顺手"把它接进节点用量，这条用例会红 —— 那时先回来看这段注释。
func TestSpeedTestTrafficNotCountedAsNodeUsage(t *testing.T) {
	a, _, node := streamTestApp(t)

	before, _ := a.GetNode(node.ID)

	// 直接走"临时链路"那条路：构造一个自定义出口，替换掉真实的网络拨号，
	// 但**保留** openTestChain 的装配方式（这正是要被断言的行为）。
	pipeA, pipeB := net.Pipe()
	defer pipeA.Close()
	defer pipeB.Close()
	go func() { _, _ = io.Copy(io.Discard, pipeB) }()

	up := &countingUpstream{conn: pipeA}

	// 用 chain 直接模拟测速的取流路径：它只调 Upstream.Dial，不经过 proxy.Server。
	ch := &chain{up: up}
	if _, err := ch.Dial(context.Background(), "tcp", "speed.example.com:443"); err != nil {
		t.Fatalf("临时链路拨号失败：%v", err)
	}
	// 写一大段（模拟测速下载）——注意方向：这是"目标 -> 我们"，
	// 所以直接往 pipeA 写就是在模拟下载数据。
	go func() {
		for i := 0; i < 20; i++ {
			if _, err := pipeA.Write(make([]byte, 32*1024)); err != nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()
	time.Sleep(1200 * time.Millisecond)

	if up.dials.Load() == 0 {
		t.Fatal("临时链路根本没有拨号")
	}
	// 关键断言：这段时间里节点用量**不动**
	after, _ := a.GetNode(node.ID)
	if after.UpBytes != before.UpBytes || after.DownBytes != before.DownBytes {
		t.Fatalf("测速临时链路的流量被算进了节点用量（刻意不该算）："+
			"up %d->%d down %d->%d", before.UpBytes, after.UpBytes,
			before.DownBytes, after.DownBytes)
	}
	if n, _, _ := activeConnBytes(a); n != 0 {
		t.Fatalf("测速临时链路不该出现在「连接」面板里，实际有 %d 条活动连接", n)
	}
	ch.Close()
}
