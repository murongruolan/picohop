package proxy

import (
	"bufio"
	"context"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// ------------------------------------------------------------------
// 长连接（SSE / chunked / 隧道）的**实时**字节统计
// ------------------------------------------------------------------

// stubUpstream 把一个预先给好的 net.Conn 当成"到目标的连接"交出去。
//
// 用 net.Pipe 当远端而不是真上游：它的写是同步的、没有内核缓冲，
// 用例写多少就一定能送达多少，"发送总字节"因此是个精确值，
// 可以拿来断言总量不重不漏。
type stubUpstream struct {
	conn   net.Conn
	dialed chan string
}

func (u *stubUpstream) Start(context.Context, Front) error { return nil }
func (u *stubUpstream) Stop() error                        { return nil }
func (u *stubUpstream) SupportsUDP() bool                  { return false }
func (u *stubUpstream) Describe() string                   { return "stub" }
func (u *stubUpstream) DialTimeout() time.Duration         { return time.Second }

func (u *stubUpstream) DialUDP(context.Context, Front) (UDPChannel, error) {
	return nil, ErrUDPUnsupported
}

func (u *stubUpstream) Dial(_ context.Context, _ Front, target string) (net.Conn, error) {
	if u.dialed != nil {
		select {
		case u.dialed <- target:
		default:
		}
	}
	return u.conn, nil
}

// clientConnPair 起一个真实的本地 TCP 监听，返回"客户端侧连接"与"服务端侧连接"。
//
// 客户端侧刻意走真 socket：net.Pipe 的写是同步的，用它当客户端会让
// 「客户端读得慢」直接变成中继阻塞，测不到我们想测的统计时序。
func clientConnPair(t *testing.T) (client, server net.Conn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败：%v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	client, err = net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("连本地监听失败：%v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	server, err = ln.Accept()
	if err != nil {
		t.Fatalf("接受连接失败：%v", err)
	}
	t.Cleanup(func() { _ = server.Close() })
	return client, server
}

// negotiateSOCKS5Connect 在 client 上走完 SOCKS5 CONNECT 握手。
func negotiateSOCKS5Connect(t *testing.T, client net.Conn, host string, port int) {
	t.Helper()
	if _, err := client.Write([]byte{socks5Version, 0x01, authNone}); err != nil {
		t.Fatalf("发 SOCKS5 问候失败：%v", err)
	}
	reply := make([]byte, 2)
	if _, err := readFull(client, reply); err != nil {
		t.Fatalf("读 SOCKS5 方法应答失败：%v", err)
	}
	if reply[0] != socks5Version || reply[1] != authNone {
		t.Fatalf("SOCKS5 方法协商失败：%v", reply)
	}
	req := []byte{socks5Version, cmdConnect, 0x00, atypDomain, byte(len(host))}
	req = append(req, []byte(host)...)
	req = append(req, byte(port>>8), byte(port))
	if _, err := client.Write(req); err != nil {
		t.Fatalf("发 SOCKS5 请求失败：%v", err)
	}
	resp := make([]byte, 10)
	if _, err := readFull(client, resp); err != nil {
		t.Fatalf("读 SOCKS5 应答失败：%v", err)
	}
	if resp[1] != repSuccess {
		t.Fatalf("SOCKS5 建链被拒绝：code=%d", resp[1])
	}
}

// sseWriter 是一条"每 interval 写一块、持续若干块"的假 SSE 源。
type sseWriter struct {
	sent func() int64
	stop func()
}

// startSSE 让 peer 每 interval 写一块 chunk，共 chunks 块。
//
// 【为什么"客户端持续读"必须由调用方保证】net.Pipe 的写是同步的：没人读，
// peer.Write 就会阻塞 —— 那不是"长连接在传输"，而是"对端不动了"。
// 真实 SSE 客户端是一直播的。
func startSSE(peer net.Conn, chunkSize, chunks int, interval time.Duration) *sseWriter {
	var mu sync.Mutex
	var sent int64
	done := make(chan struct{})
	var once sync.Once
	go func() {
		chunk := make([]byte, chunkSize)
		for i := 0; i < chunks; i++ {
			select {
			case <-done:
				return
			default:
			}
			n, err := peer.Write(chunk)
			if n > 0 {
				mu.Lock()
				sent += int64(n)
				mu.Unlock()
			}
			if err != nil {
				return
			}
			time.Sleep(interval)
		}
	}()
	return &sseWriter{
		sent: func() int64 { mu.Lock(); defer mu.Unlock(); return sent },
		stop: func() { once.Do(func() { close(done) }) },
	}
}

// waitActiveConnCount 等到进程级活动连接数精确等于 want。
//
// 【为什么不能直接断言 ActiveConnCount() == 1】活动连接表是**进程级**的
// （connlog.go 的 activeConns），登记与摘除分别发生在 handler 的 ServeClient
// 协程里。上一个用例即使已经等到 ServeClient 返回，它的摘除动作与下面这句断言
// 之间仍然隔着一次调度：乱序跑（-shuffle=on）时偶发地会把上一个用例还没摘掉的
// 登记项算进来，表现成"应当有 1 条，实际 3 条"、"结束时应当为空，实际 2 条"。
//
// 【为什么不改成 >= 1】>= 那种改法是**削弱断言**：它同时放过了"幽灵记录"
// （该摘的没摘）。这里改成"等到期望值"，调用方给出的是**基线 + 本用例应有的条数**，
// 断言强度不变（多一条、少一条都会红），而且不再依赖别的用例跑完了没有。
func waitActiveConnCount(t *testing.T, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if got := ActiveConnCount(); got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("活动连接数没到期望值：期望 %d，实际 %d", want, ActiveConnCount())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// activeConnBaseline 记下"本用例开始时进程级活动连接表里已有的条数"。
//
// 不能只读一次：如果上一个用例的登记项还差一次调度才摘掉，读到的就是虚高的基线，
// 后面的"基线 + 1"会永远等不到。所以先等计数在一段静默期内不再变化再定基线，
// 这样它要么已经把别人的残留算进去（后面也按同一基线比），要么等到它摘干净。
func activeConnBaseline(t *testing.T) int {
	t.Helper()
	const (
		quiet    = 50 * time.Millisecond
		maxWait  = 2 * time.Second
		pollEach = 5 * time.Millisecond
	)
	var last = ActiveConnCount()
	stableSince := time.Now()
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		time.Sleep(pollEach)
		now := ActiveConnCount()
		if now != last {
			last = now
			stableSince = time.Now()
			continue
		}
		if time.Since(stableSince) >= quiet {
			return last
		}
	}
	return ActiveConnCount()
}

// TestRelayCountsBytesWhileStreaming 是关键回归用例：
// 模拟 SSE（一条连接持续 3 秒、每 100ms 吐一小块），断言
//
//  1. **传输过程中**（约 0.4s / 0.8s / 1.2s）统计已经>0，而且是接着往上涨的
//     —— 而不是等连接关闭才一次性结算；
//  2. 关闭之后总量与"发送的总字节"**精确相等**（不重不漏）；
//  3. 这条连接在传输期间就已在活动连接表里、且连接分账已有字节
//     （底部「连接」面板那一行看得到数据）。
//
// 【为什么第 2 条的等号能成立】中继只在一处累加下行：`remote.Read` 成功之后。
// 每一次 Read 恰好消耗对端 Write 的那一块，所以累计值 == 对端写入总量。
func TestRelayCountsBytesWhileStreaming(t *testing.T) {
	// 【为什么记基线】活动连接表是进程级的；这条用例跑了整整 3 秒，中间任何
	// "上一个用例还没摘干净"的残留都会让下面的精确计数断言偶发变红（乱序跑时
	// 就抓到过）。断言写成"基线 + 本用例那 1 条"，强度与原来的 == 1 / == 0 相同。
	baseActive := activeConnBaseline(t)
	client, srv := clientConnPair(t)
	pipeRemote, peer := net.Pipe()
	t.Cleanup(func() { _ = pipeRemote.Close(); _ = peer.Close() })

	st := &Stats{}
	up := &stubUpstream{conn: pipeRemote, dialed: make(chan string, 1)}
	h := &Handler{Name: "n1", Upstream: up, Stats: st}

	served := make(chan struct{})
	go func() {
		h.ServeClient(srv)
		close(served)
	}()

	negotiateSOCKS5Connect(t, client, "example.com", 443)

	// 真实 SSE 客户端是一直播的，不能让它变成"对端不动了"。
	go func() { _, _ = io.Copy(io.Discard, client) }()

	const (
		chunkSize = 4 * 1024
		chunks    = 30
		interval  = 100 * time.Millisecond
	)
	w := startSSE(peer, chunkSize, chunks, interval)

	// 采样放在独立协程里，主协程只等它 —— 采样本身花掉的时间不会挤掉数据。
	// 采样点 0.5s/1.0s/1.5s：第 3 次（**第 1.5 秒**）是使用者要求的那条判据，
	// 全部远早于"3 秒结束"。
	var samples []int64
	sampled := make(chan struct{})
	go func() {
		defer close(sampled)
		for i := 0; i < 3; i++ {
			time.Sleep(500 * time.Millisecond)
			samples = append(samples, st.Down.Load())
		}
	}()
	select {
	case <-sampled:
	case <-time.After(10 * time.Second):
		t.Fatal("采样协程没有结束")
	}

	for i, v := range samples {
		if v <= 0 {
			t.Fatalf("第 %d 次采样（约 %.1fs）时下载统计还是 %d：长连接在传输期间没有账，"+
				"说明累加被放到了连接结束（SSE/流式响应期间统计不会动）",
				i+1, float64(i+1)*0.5, v)
		}
	}
	if samples[2] <= samples[0] {
		t.Fatalf("采样没有递增（%v）：统计不是随传随涨，而是一次性结算", samples)
	}

	// 让这次"流式响应"跑满 3 秒，再收尾 —— 用例本身要像真实 SSE 那样持续一段时间。
	rest := 3*time.Second - 3*500*time.Millisecond
	if rest > 0 {
		time.Sleep(rest)
	}

	// 连接面板：这条连接在传输期间就应当在活动表里，且已有字节。
	if n := ActiveConnCount(); n != baseActive+1 {
		t.Fatalf("传输期间活动连接表里应当有 %d 条（基线 %d + 本用例 1 条），实际 %d",
			baseActive+1, baseActive, n)
	}
	live := LiveConnStats()
	if len(live) != baseActive+1 {
		t.Fatalf("实时计数应当只有 %d 条连接（基线 %d + 本用例 1 条），实际 %d",
			baseActive+1, baseActive, len(live))
	}
	var liveUp, liveDown int64
	// 取下行字节最大的那一条 = 本用例这条正在吐数据的连接；基线上可能残留的
	// 空闲连接下行为 0，不会被误选。
	for _, v := range live {
		if v[1] >= liveDown {
			liveUp, liveDown = v[0], v[1]
		}
	}
	if liveUp != 0 {
		t.Fatalf("这是下行流，上行不应当有字节：%d", liveUp)
	}
	if liveDown <= 0 {
		t.Fatalf("活动连接表里的下载字节是 %d：连接面板在这一行上看不到数据", liveDown)
	}
	if liveDown != st.Down.Load() {
		t.Fatalf("连接分账（%d）与链路总账（%d）不一致：两边不在同一个位置累加",
			liveDown, st.Down.Load())
	}

	// 收尾：停掉写入、关闭对端，并像真实客户端那样关掉自己这一侧。
	//
	// 【为什么必须关客户端】Relay 要等**两个方向都结束**才返回；对端 EOF 只让
	// 下行退出，上行这时还阻塞在 client.Read 上（客户端不发东西了，但连接还开着）。
	// 真实 SSE 客户端在流结束时正是会关掉连接，所以这里就是在模拟它。
	w.stop()
	if err := peer.Close(); err != nil {
		t.Fatalf("关闭对端失败：%v", err)
	}
	_ = client.Close()
	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Fatal("连接结束不了：5s 内 ServeClient 仍未返回")
	}

	sent := w.sent()
	if got := st.Down.Load(); got != sent {
		t.Fatalf("关闭后总量与发送总字节不一致：统计 %d，发送 %d（差 %d）", got, sent, got-sent)
	}
	// 前面已经等过一个完整的 3 秒流，所以这里应当接近 chunks 块；
	// 留一点调度余量，但要求明显超过三分之一，否则这次断言没有意义。
	if min := int64(chunkSize * chunks / 3); sent < min {
		t.Fatalf("用例本身没跑够（只发了 %d 字节，至少应有 %d）：断言没有意义", sent, min)
	}
	// 【为什么用"增量回到 0"而不是直接 == 0】活动连接表是进程级的，这条断言
	// 原来的绝对写法在乱序跑时会把别的用例尚未摘掉的登记项算成自己的幽灵记录。
	waitActiveConnCount(t, baseActive, 2*time.Second)
}

// TestRelayCountsWholeBlockWhenWriteFails 锁死"连接中途出错时已传字节仍要计入"。
//
// 【缺陷原样】累加原先放在 `remote.Write` **成功之后**：写一失败就 break，
// 那一块**已经从上一步 Read 出来**的字节被整块丢掉。对"下到一半客户端跑了"
// 这种最常见的失败路径，整条连接会少计最后一块。
//
// 用例做法：让对端在客户端发出第一个字节之前就关闭 —— 于是上行第一次
// Read 读到了数据、紧接着 Write 必然失败。
func TestRelayCountsWholeBlockWhenWriteFails(t *testing.T) {
	client, srv := clientConnPair(t)
	pipeRemote, peer := net.Pipe()
	t.Cleanup(func() { _ = pipeRemote.Close() })

	st := &Stats{}
	up := &stubUpstream{conn: pipeRemote}
	h := &Handler{Name: "n1", Upstream: up, Stats: st}

	served := make(chan struct{})
	go func() {
		h.ServeClient(srv)
		close(served)
	}()

	negotiateSOCKS5Connect(t, client, "example.com", 443)

	// 对端立刻消失：下行 Read 拿到 EOF，上行 Write 拿到 ErrClosedPipe。
	_ = peer.Close()

	payload := "POST /v1/messages HTTP/1.1\r\nContent-Length: 11\r\n\r\nhello world"
	if _, err := client.Write([]byte(payload)); err != nil {
		t.Fatalf("写请求失败：%v", err)
	}

	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Fatal("连接结束不了：5s 内 ServeClient 仍未返回")
	}

	if got := st.Up.Load(); got != int64(len(payload)) {
		t.Fatalf("写失败路径下已读出的字节没有计全：统计上行 %d，实际发出 %d "+
			"（累加被放在了写成功之后）", got, len(payload))
	}
}

// TestRelayCountsUpstreamToClient 锁死上行（客户端 -> 目标）的实时累加。
//
// 与下行对称的另一半：客户端一边发、统计一边涨，而不是等连接结束。
func TestRelayCountsUpstreamToClient(t *testing.T) {
	client, srv := clientConnPair(t)
	pipeRemote, peer := net.Pipe()
	t.Cleanup(func() { _ = pipeRemote.Close(); _ = peer.Close() })

	st := &Stats{}
	up := &stubUpstream{conn: pipeRemote}
	h := &Handler{Name: "n1", Upstream: up, Stats: st}

	served := make(chan struct{})
	go func() {
		h.ServeClient(srv)
		close(served)
	}()
	negotiateSOCKS5Connect(t, client, "example.com", 443)

	// 对端一直读走，保证上行不会因为"对端不读"而阻塞（那样测的是死锁）。
	// drained 用来在收尾时确认"该读的都读到了"，否则关客户端可能抢在
	// 中继把最后一块写出去之前（那样断言的是一个假的少计）。
	drained := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, peer); close(drained) }()

	var sent int64
	const chunk = 3 * 1024
	for i := 0; i < 5; i++ {
		if _, err := client.Write(make([]byte, chunk)); err != nil {
			t.Fatalf("第 %d 块写失败：%v", i, err)
		}
		sent += chunk
		time.Sleep(150 * time.Millisecond)
		if got := st.Up.Load(); got == 0 {
			t.Fatalf("发了 %d 字节之后上行统计还是 0：上行也不是随传随涨", sent)
		}
	}

	// 收尾要**两侧都断**：Relay 等两个方向都结束才返回（见 Relay 顶部说明）。
	// 只关对端的话，上行还阻塞在 client.Read 上（客户端不发东西了、但连接还开着）。
	_ = client.Close()
	_ = peer.Close()
	select {
	case <-drained:
	case <-time.After(3 * time.Second):
	}
	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Fatal("连接结束不了")
	}
	if got := st.Up.Load(); got != sent {
		t.Fatalf("上行总量与发送量不一致：统计 %d，发送 %d", got, sent)
	}
}

// TestHTTPForwardRegistersConnectionAndCountsWhileStreaming 锁死另一半：
// **非 CONNECT** 的明文 HTTP 转发（SSE over http 走的就是这条）以前既不进
// 活动连接表、连接面板里也看不到 —— 表现为"流量统计在动、连接面板一行都没有"。
//
// 断言：传输期间这条连接已经登记在活动表里、且连接分账在涨；收尾后
// 下行总量 == 上游实际写出的响应体字节数。
func TestHTTPForwardRegistersConnectionAndCountsWhileStreaming(t *testing.T) {
	// 与 TestRelayCountsBytesWhileStreaming 同理：活动表是进程级的，记下基线
	// 再要求"基线 + 本用例那 1 条"的精确相等，既不受别的用例残留影响，
	// 也不放过自己的幽灵记录。
	baseActive := activeConnBaseline(t)
	// 假上游：handler 侧的连接交给我们，另一头当"响应慢慢吐的服务器"。
	upConn, srvConn := clientConnPair(t)
	st := &Stats{}
	up := &stubUpstream{conn: upConn, dialed: make(chan string, 1)}
	h := &Handler{Name: "n1", Upstream: up, Stats: st}

	client, srv := clientConnPair(t)
	served := make(chan struct{})
	go func() {
		h.ServeClient(srv)
		close(served)
	}()
	go func() { _, _ = io.Copy(io.Discard, client) }()

	// 假上游：先把转发的请求头读掉，再写响应头，**然后**才开始吐 SSE 分块。
	// 顺序不能乱：响应头必须完整出现在 body 之前。
	// 用 channel 把 writer 交出来而不是共享一个变量：不然用例读 writer.sent()
	// 与上游协程写它之间就是一次 data race。
	upStream := make(chan *sseWriter, 1)
	go func() {
		if _, err := readHTTPHead(bufio.NewReader(srvConn)); err != nil {
			return
		}
		if _, err := srvConn.Write([]byte("HTTP/1.1 200 OK\r\n" +
			"Content-Type: text/event-stream\r\nConnection: close\r\n\r\n")); err != nil {
			return
		}
		upStream <- startSSE(srvConn, 2*1024, 30, 100*time.Millisecond)
	}()

	if _, err := client.Write([]byte("GET http://example.com/v1/stream HTTP/1.1\r\n" +
		"Host: example.com\r\nAccept: text/event-stream\r\n\r\n")); err != nil {
		t.Fatalf("发代理请求失败：%v", err)
	}
	select {
	case target := <-up.dialed:
		if target != "example.com:80" {
			t.Fatalf("转发目标应为 example.com:80，实际 %q", target)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("没有拨号到上游：用例没走到 httpForward")
	}

	var writer *sseWriter
	select {
	case writer = <-upStream:
	case <-time.After(3 * time.Second):
		t.Fatal("假上游没有开始吐数据")
	}

	// 连接必须**在传输期间**就已经登记（trackConn 在进函数时就登记）。
	if n := ActiveConnCount(); n != baseActive+1 {
		t.Fatalf("HTTP 转发路径在传输期间应当登记 %d 条活动连接（基线 %d + 本用例 1 条），实际 %d "+
			"（这条路径以前从不调 trackConn，连接面板里完全没有它）", baseActive+1, baseActive, n)
	}

	// 等到分账真的涨起来
	var d1 int64
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, v := range LiveConnStats() {
			d1 = v[1]
		}
		if d1 > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if d1 <= 0 {
		t.Fatalf("活动连接表里的下载字节是 %d：连接面板这一行看不到数据", d1)
	}
	time.Sleep(400 * time.Millisecond)
	var d2 int64
	for _, v := range LiveConnStats() {
		d2 = v[1]
	}
	if d2 <= d1 {
		t.Fatalf("HTTP 转发路径的连接分账没有随传随涨：%d -> %d", d1, d2)
	}

	writer.stop()
	_ = srvConn.Close()
	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Fatal("连接结束不了")
	}
	if got := st.Down.Load(); got != writer.sent() {
		t.Fatalf("HTTP 转发下行总量与上游写出的字节不一致：统计 %d，上游写出 %d", got, writer.sent())
	}
	// 同理：只要求"本用例这一条摘干净了"，而不是要求整张进程级表恰好为空。
	waitActiveConnCount(t, baseActive, 2*time.Second)
}

// TestRelayConcurrentConnectionsKeepSeparateCounters 锁死并发多连接不串味：
// 每条连接的字节只算自己那一份（连接面板那一行不能拿到别条连接的数字），
// 同时也不会互相污染链路总账。
func TestRelayConcurrentConnectionsKeepSeparateCounters(t *testing.T) {
	const conns = 4
	// 【为什么记基线】活动连接表是进程级的：断言"全部结束后恰好为 0"在乱序跑时
	// 会把**别的用例**尚未摘掉的登记项算成自己的，表现成"应当为空，实际 2 条"。
	// 基线 + 增量仍然是精确相等，只是把"别人欠的账"排除在外。
	baseActive := activeConnBaseline(t)
	st := &Stats{}

	results := make([]int64, conns)

	var wg sync.WaitGroup
	for i := 0; i < conns; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()

			client, srv := clientConnPair(t)
			pipeRemote, peer := net.Pipe()
			defer pipeRemote.Close()
			defer peer.Close()

			up := &stubUpstream{conn: pipeRemote}
			h := &Handler{Name: "n1", Upstream: up, Stats: st}
			served := make(chan struct{})
			go func() {
				h.ServeClient(srv)
				close(served)
			}()
			negotiateSOCKS5Connect(t, client, "example.com", 443)
			go func() { _, _ = io.Copy(io.Discard, client) }()

			// 每条连接写不同字节数：串味的话总账与分账都会对不上
			n := (i + 1) * 4096
			if _, err := peer.Write(make([]byte, n)); err != nil {
				t.Errorf("第 %d 条连接写失败：%v", i, err)
				return
			}
			// 【断言分账】等自己的分账涨到与写入量相等 —— 这一步同时证明了两件事：
			// 这条连接的数字确实属于它自己（没串味），且它是在传输期间就出现的。
			// 轮询而不是立刻读：peer.Write 返回时中继那一次 Read/累加可能还差一条指令。
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				for _, v := range LiveConnStats() {
					if v[1] == int64(n) {
						results[i] = int64(n)
					}
				}
				if results[i] != 0 {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			if results[i] == 0 {
				t.Errorf("第 %d 条连接的分账没有涨到 %d", i, n)
			}
			// 两侧都要断，Relay 才会两个方向都退出（见 Relay 顶部说明）。
			_ = client.Close()
			_ = peer.Close()
			select {
			case <-served:
			case <-time.After(5 * time.Second):
				t.Errorf("第 %d 条连接结束不了", i)
			}
		}(i)
	}
	wg.Wait()

	var want int64
	for i, n := range results {
		if n == 0 {
			t.Errorf("第 %d 条连接的分账没拿到自己的字节数（期望 %d，拿到了别人的或 0）", i, (i+1)*4096)
		}
		want += n
	}
	if want == 0 {
		t.Fatal("用例本身没跑起来：一条连接都没发数据")
	}
	if got := st.Down.Load(); got != want {
		t.Fatalf("并发连接的总账对不上：统计 %d，各连接写出合计 %d", got, want)
	}
	if n := ActiveConnCount(); n != baseActive {
		t.Fatalf("全部结束后应当回到基线 %d 条（幽灵记录会留在这里），实际 %d 条", baseActive, n)
	}
}
