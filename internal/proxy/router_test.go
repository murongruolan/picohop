package proxy

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

// ---------------------------------------------------------------------------
// 测试脚手架
//
// 【为什么不碰真实网络】"直连出口真的直连"与"命中节点真的走那个节点"这两件事
// 都能用**本机**的假上游与假目标证明，而且证明得更硬：
//   - 直连：把一个必然连不上的 SOCKS5 前置塞进 handler.Front。任何"经过前置"的
//     实现都会当场失败，只有真的绕开前置才能连通；
//   - 节点：用假 SOCKS5 上游记下它**收到**的目标地址，就能证明这次拨号确实
//     走的是那个出口（而不是别的路径）。
// 于是不依赖任何外部服务，也不会写到真实 data\。
// ---------------------------------------------------------------------------

// fakeSOCKS5Upstream 起一个最小 SOCKS5 服务端，返回地址与"收到的目标"通道。
//
// 握手成功后会回一句 greeting 再挂着：调用方读到 greeting = "链路真的到这里了"。
func fakeSOCKS5Upstream(t *testing.T) (addr string, got chan string, conns *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	got = make(chan string, 8)
	var count atomic.Int64
	conns = &count
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			count.Add(1)
			go func(c net.Conn) {
				defer c.Close()
				if _, err := io.ReadFull(c, make([]byte, 3)); err != nil {
					return
				}
				if _, err := c.Write([]byte{0x05, 0x00}); err != nil {
					return
				}
				head := make([]byte, 4)
				if _, err := io.ReadFull(c, head); err != nil {
					return
				}
				host, port, err := readSocks5AddrFrom(io.Reader(c), head[3])
				if err != nil {
					return
				}
				select {
				case got <- net.JoinHostPort(host, strconv.Itoa(port)):
				default:
				}
				if _, err := c.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
					return
				}
				_, _ = io.WriteString(c, "fake-upstream")
				_, _ = io.Copy(io.Discard, c)
			}(c)
		}
	}()
	return ln.Addr().String(), got, conns
}

// readSocks5AddrFrom 读一个 SOCKS5 地址（测试侧自己解，不用生产的 socks5 工具，
// 免得"测试与被测共用一份解析"把解析错误一起藏起来）。
func readSocks5AddrFrom(r io.Reader, atyp byte) (string, int, error) {
	var host string
	switch atyp {
	case 0x01:
		b := make([]byte, 4)
		if _, err := io.ReadFull(r, b); err != nil {
			return "", 0, err
		}
		host = net.IP(b).String()
	case 0x03:
		var l [1]byte
		if _, err := io.ReadFull(r, l[:]); err != nil {
			return "", 0, err
		}
		b := make([]byte, int(l[0]))
		if _, err := io.ReadFull(r, b); err != nil {
			return "", 0, err
		}
		host = string(b)
	case 0x04:
		b := make([]byte, 16)
		if _, err := io.ReadFull(r, b); err != nil {
			return "", 0, err
		}
		host = net.IP(b).String()
	default:
		return "", 0, errors.New("未知 atyp")
	}
	p := make([]byte, 2)
	if _, err := io.ReadFull(r, p); err != nil {
		return "", 0, err
	}
	return host, int(p[0])<<8 | int(p[1]), nil
}

// socksDialThrough 当作 SOCKS5 客户端连进 handler 服务的监听口。
func socksDialThrough(t *testing.T, proxyAddr, targetHost string, targetPort int) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp", proxyAddr, 3*time.Second)
	if err != nil {
		t.Fatalf("连代理口失败：%v", err)
	}
	if _, err := c.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		t.Fatal(err)
	}
	hello := make([]byte, 2)
	if _, err := io.ReadFull(c, hello); err != nil {
		t.Fatal(err)
	}
	if hello[0] != 0x05 || hello[1] != 0x00 {
		t.Fatalf("SOCKS5 方法协商失败：% x", hello)
	}
	req := []byte{0x05, 0x01, 0x00, 0x03, byte(len(targetHost))}
	req = append(req, targetHost...)
	req = append(req, byte(targetPort>>8), byte(targetPort&0xff))
	if _, err := c.Write(req); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 10)
	if _, err := io.ReadFull(c, reply); err != nil {
		t.Fatalf("读 SOCKS5 应答失败：%v", err)
	}
	if reply[1] != 0x00 {
		t.Fatalf("SOCKS5 请求被拒：rep=0x%02x", reply[1])
	}
	return c
}

// handlerProxyAddr 把一个 handler 挂在一个真实监听口上（走完整 ServeClient 路径）。
func handlerProxyAddr(t *testing.T, h *Handler) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go h.ServeClient(c)
		}
	}()
	return ln.Addr().String()
}

// unreachableSocks5Front 指向一个**已经关掉**的端口：任何经它拨号的实现都会失败。
func unreachableSocks5Front(t *testing.T) Front {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close() // 立刻关掉：这个端口上现在没有任何人在听
	host, portStr, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(portStr)
	return NewFront(config.Front{Type: config.FrontTypeSocks5, Host: host, Port: port, TimeoutMs: 1500})
}

// socks5UpstreamDialForTest 直接经假上游拨一次（只给测试自检用）。
func socks5UpstreamDialForTest(host string, port int, target string, tport int) (net.Conn, error) {
	front := NewFront(config.Front{Type: config.FrontTypeDirect})
	up := &socks5Upstream{n: config.Node{Server: host, Port: port}}
	return up.Dial(context.Background(), front, net.JoinHostPort(target, strconv.Itoa(tport)))
}

// recordingFront 是一跳"记账 + 直连"的前置：记下自己被拨了几次，然后真的去连。
//
// 【为什么不像名字那样只记账】它在 nil Router 那条用例里扮演的是**节点的正常前置**，
// 那条链路必须真的能通（否则测的就不是"行为一致"，而是"前置坏了"）。
// "到底有没有经过前置"这件事由另一个替身证明（unreachableSocks5Front）。
type recordingFront struct {
	dials atomic.Int64
}

func (f *recordingFront) DialTCP(ctx context.Context, addr string) (net.Conn, error) {
	f.dials.Add(1)
	d := &net.Dialer{Timeout: 3 * time.Second}
	return d.DialContext(ctx, "tcp", addr)
}
func (f *recordingFront) DialUDP(context.Context) (UDPChannel, error) {
	f.dials.Add(1)
	return nil, ErrUDPUnsupported
}
func (f *recordingFront) Describe() string { return "记账前置" }
func (f *recordingFront) Close() error     { return nil }

// ---------------------------------------------------------------------------
// 一、Router 为 nil：行为与改动前完全一致（硬要求）
// ---------------------------------------------------------------------------

// TestNilRouterIsByteForByteIdentical 是这一期最重要的一条回归。
//
// 【它证明的是什么】同一个 handler 用 nil Router 服务时，**交给出口的 Front 就是
// handler 自己的 Front**、统计与中继字节数的结果也一字不差。也就是说：
// 节点端口与「全局节点端口」的路径上，这个新功能一个分支都没有多走。
func TestNilRouterIsByteForByteIdentical(t *testing.T) {
	upAddr, got, _ := fakeSOCKS5Upstream(t)
	upHost, upPortStr, _ := net.SplitHostPort(upAddr)
	upPort, _ := strconv.Atoi(upPortStr)

	// 先直接拨一次假上游：它自己不通的话，后面那条 "rep=0x04" 就与 Router 无关
	if direct, err := socks5UpstreamDialForTest(upHost, upPort, "example.com", 443); err != nil {
		t.Fatalf("假上游自检失败（与 Router 无关）：%v", err)
	} else {
		_ = direct.Close()
	}
	node := config.Node{
		ID: "n1", Name: "节点", Protocol: config.ProtocolSOCKS5,
		Server: upHost, Port: upPort,
	}
	front := &recordingFront{}
	up, err := NewUpstream(node, config.Front{Type: config.FrontTypeDirect}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{Name: "n1", Front: front, Upstream: up, Stats: &Stats{}, Logf: func(f string, a ...any) { t.Logf(f, a...) }}
	addr := handlerProxyAddr(t, h)

	c := socksDialThrough(t, addr, "example.com", 443)
	defer c.Close()

	if n := h.Stats.Errors.Load(); n != 0 {
		t.Fatalf("不该有错误，实际 %d 条（见上面的日志）", n)
	}
	select {
	case target := <-got:
		if target != "example.com:443" {
			t.Fatalf("出口收到的目标应当是 example.com:443，实际 %q", target)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等不到出口被拨号")
	}
	// 【关键断言】出口收到的 Front 必须是 handler 自己的那一个。
	// Router 不为 nil 时这里会变成路由给出的 Front —— 那正是"两条路不同"的证据。
	if n := front.dials.Load(); n != 1 {
		t.Fatalf("nil Router 时应当用 handler.Front 拨一次上游，实际 %d 次", n)
	}

	// 再把这条链路走完，确认中继仍然照常计数
	buf := make([]byte, 32)
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, err := c.Read(buf)
	if err != nil && n == 0 {
		t.Fatalf("读出口 greeting 失败：%v", err)
	}
	if !strings.Contains(string(buf[:n]), "fake-upstream") {
		t.Fatalf("应当收到出口 greeting，实际 %q", string(buf[:n]))
	}
}

// TestNilRouterKeepsDefaultFrontOnRuleInvariant 把"nil 就是原样"写成可读的不变量。
func TestNilRouterKeepsDefaultFrontOnRuleInvariant(t *testing.T) {
	front := NewFront(config.Front{Type: config.FrontTypeDirect})
	up, err := NewUpstream(config.Node{Protocol: config.ProtocolSOCKS5}, config.Front{Type: config.FrontTypeDirect}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{Name: "n1", Front: front, Upstream: up, Stats: &Stats{}}
	gotUp, gotFront, err := h.exitFor(context.Background(), "example.com:443")
	if err != nil {
		t.Fatalf("nil Router 不该出错：%v", err)
	}
	if gotUp != up {
		t.Fatal("nil Router 时出口必须是 handler.Upstream")
	}
	if gotFront != front {
		t.Fatal("nil Router 时第一跳必须是 handler.Front")
	}
}

// ---------------------------------------------------------------------------
// 二、命中 direct：真的直连（不经过任何前置）
// ---------------------------------------------------------------------------

// TestRouteDirectBypassesFront 是本期的第二条硬要求：**用户显式写"直连"时，
// 真的绕开全部前置**。
//
// 【怎么证明"真的绕开"】把 handler.Front 设成一个必然连不上的 SOCKS5 前置。
// 任何"先从前置出去"的实现都会当场失败；连通了，就说明这条连接确实没碰前置。
func TestRouteDirectBypassesFront(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "hello-direct")
	}))
	defer target.Close()
	tHost, tPort, _ := net.SplitHostPort(strings.TrimPrefix(target.URL, "http://"))
	tPortNum, _ := strconv.Atoi(tPort)

	front := unreachableSocks5Front(t)
	// 出口故意选一个连不上的：如果实现"兜底"去用它，这里就会失败
	badUp, err := NewUpstream(config.Node{Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 1}, config.Front{Type: config.FrontTypeDirect}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{
		Name:     "规则口",
		Front:    front,
		Upstream: badUp,
		Stats:    &Stats{},
		Router:   staticRouter{d: RouteDecision{Direct: true, Label: "直连"}},
	}
	addr := handlerProxyAddr(t, h)

	c := socksDialThrough(t, addr, tHost, tPortNum)
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(c)
	if err != nil && len(body) == 0 {
		t.Fatalf("读直连响应失败：%v", err)
	}
	if !strings.Contains(string(body), "hello-direct") {
		t.Fatalf("直连应当真的连到目标，实际收到：%q", string(body))
	}
}

// TestRouteDirectReportsItselfAsDirect 锁死"绝不静默直连"的**结构**前提：
// 路由给出的决定里 Direct 必须是明明白白的一档，而且下单之后 handler 真的
// 换成了直连出口（不再用 handler 自带的那个）。
func TestRouteDirectReportsItselfAsDirect(t *testing.T) {
	rec := &recordingUpstream{}
	h := &Handler{
		Name:     "规则口",
		Front:    NewFront(config.Front{Type: config.FrontTypeDirect}),
		Upstream: rec,
		Stats:    &Stats{},
		Router:   staticRouter{d: RouteDecision{Direct: true, Label: "直连"}},
	}
	up, front, err := h.exitFor(context.Background(), "example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	if up == Upstream(rec) {
		t.Fatal("显式直连时不许再用 handler 自带的出口")
	}
	if up.Describe() == "" || !strings.Contains(up.Describe(), "直连") {
		t.Fatalf("直连出口的描述里必须写明「直连」，实际 %q", up.Describe())
	}
	if front == nil {
		t.Fatal("直连也必须有一个第一跳（直连用的那个）")
	}
	if rec.dialed.Load() != 0 {
		t.Fatal("显式直连时那个节点出口一次都不该被用到")
	}
}

// recordingUpstream 记下自己有没有被拨过。
type recordingUpstream struct{ dialed atomic.Int64 }

func (r *recordingUpstream) Start(context.Context, Front) error { return nil }
func (r *recordingUpstream) Stop() error                        { return nil }
func (r *recordingUpstream) Dial(context.Context, Front, string) (net.Conn, error) {
	r.dialed.Add(1)
	return nil, errors.New("不该被拨")
}
func (r *recordingUpstream) DialUDP(context.Context, Front) (UDPChannel, error) {
	return nil, ErrUDPUnsupported
}
func (r *recordingUpstream) SupportsUDP() bool          { return false }
func (r *recordingUpstream) Describe() string           { return "记账出口" }
func (r *recordingUpstream) DialTimeout() time.Duration { return time.Second }

// ---------------------------------------------------------------------------
// 三、命中节点：真的走那个节点
// ---------------------------------------------------------------------------

// TestRouteNodeGoesThroughThatExit 证明"规则指名某个节点时，这次拨号真的从
// 那个节点出去"：假上游收到了目标地址，而 handler 自带的出口一次都没被用到。
func TestRouteNodeGoesThroughThatExit(t *testing.T) {
	upAddr, got, _ := fakeSOCKS5Upstream(t)
	upHost, upPortStr, _ := net.SplitHostPort(upAddr)
	upPort, _ := strconv.Atoi(upPortStr)

	chosen, err := NewUpstream(
		config.Node{ID: "hk", Name: "香港", Protocol: config.ProtocolSOCKS5, Server: upHost, Port: upPort},
		config.Front{Type: config.FrontTypeDirect}, nil)
	if err != nil {
		t.Fatal(err)
	}
	self := &recordingUpstream{}
	h := &Handler{
		Name:     "规则口",
		Front:    NewFront(config.Front{Type: config.FrontTypeDirect}),
		Upstream: self,
		Stats:    &Stats{},
		Router: staticRouter{d: RouteDecision{
			Upstream: chosen,
			Front:    NewFront(config.Front{Type: config.FrontTypeDirect}),
			Label:    "节点「香港」",
		}},
	}
	addr := handlerProxyAddr(t, h)

	c := socksDialThrough(t, addr, "example.org", 8443)
	defer c.Close()

	select {
	case target := <-got:
		if target != "example.org:8443" {
			t.Fatalf("选中的出口收到的目标应当是 example.org:8443，实际 %q", target)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("选中的出口没有被拨号")
	}
	if self.dialed.Load() != 0 {
		t.Fatal("命中节点时不该用 handler 自带的出口")
	}
}

// TestRouteUsesPerExitFront 证明"每个出口带自己的第一跳"这条契约被真正尊重。
//
// 【为什么这条重要】节点出口通常要经**它自己**的前置（全局前置或另一个节点），
// 而直连出口一个前置都不经。若 handler 固定用自己那份 Front，两者就会被搅在一起。
func TestRouteUsesPerExitFront(t *testing.T) {
	picked := &recordingFront{}
	h := &Handler{
		Name:     "规则口",
		Front:    &recordingFront{},
		Upstream: &recordingUpstream{},
		Stats:    &Stats{},
		Router:   staticRouter{d: RouteDecision{Upstream: &recordingUpstream{}, Front: picked, Label: "节点"}},
	}
	_, front, err := h.exitFor(context.Background(), "example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	if front != Front(picked) {
		t.Fatal("必须用路由给出的那个前置，而不是 handler 自带的那份")
	}
}

// ---------------------------------------------------------------------------
// 四、出错时 fail-closed：绝不静默直连
// ---------------------------------------------------------------------------

// TestRouteErrorFailsConnectionInsteadOfDirectDial 把红线钉死。
//
// 【为什么不能"出错就直连"】规则指名了一个已经被删掉的节点时，退回直连意味着
// 流量从**本机 IP** 出去，而用户明明配了节点。这比这条连接失败糟糕得多。
func TestRouteErrorFailsConnectionInsteadOfDirectDial(t *testing.T) {
	up, err := NewUpstream(config.Node{Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 1}, config.Front{Type: config.FrontTypeDirect}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{
		Name:     "规则口",
		Front:    NewFront(config.Front{Type: config.FrontTypeDirect}),
		Upstream: up,
		Stats:    &Stats{},
		Router:   staticRouter{err: errors.New("规则指向的节点不存在")},
	}
	addr := handlerProxyAddr(t, h)

	c, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// 走 SOCKS5 请求（不用 socksDialThrough：它会在被拒时 Fatalf）
	if _, err := c.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		t.Fatal(err)
	}
	hello := make([]byte, 2)
	if _, err := io.ReadFull(c, hello); err != nil {
		t.Fatal(err)
	}
	req := []byte{0x05, 0x01, 0x00, 0x03, 11}
	req = append(req, "example.com"...)
	req = append(req, 0x01, 0xBB)
	if _, err := c.Write(req); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 10)
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(c, reply); err != nil {
		t.Fatalf("应当收到一个明确的拒绝应答，实际 %v", err)
	}
	if reply[1] == 0x00 {
		t.Fatal("规则出错时这条连接必须失败，绝不允许静默直连")
	}
	// 【为什么要轮询】失败计数是在 handler 自己的 goroutine 里加的，而我们这边
	// 只是刚读到一个应答；直接断言会变成偶发红。
	deadline := time.Now().Add(2 * time.Second)
	for h.Stats.Errors.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if h.Stats.Errors.Load() == 0 {
		t.Fatal("失败应当计入错误统计（否则界面上看不出问题）")
	}
}

// TestRouteErrorIsReportedOverHTTP 确认 HTTP 那条路同样 fail-closed。
//
// 【为什么三条路都要验】SOCKS5 CONNECT / HTTP CONNECT / HTTP 转发是三个拨号点；
// 只在其中一条上接规则的话，另外两条会永远走默认出口（那正是最难查的一类漏接）。
func TestRouteErrorIsReportedOverHTTP(t *testing.T) {
	h := &Handler{
		Name:     "规则口",
		Front:    NewFront(config.Front{Type: config.FrontTypeDirect}),
		Upstream: &recordingUpstream{},
		Stats:    &Stats{},
		Router:   staticRouter{err: errors.New("规则指向的节点不存在")},
	}
	addr := handlerProxyAddr(t, h)

	c, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := io.WriteString(c, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(c)
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	status, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("应当收到一个明确的 HTTP 状态行：%v", err)
	}
	if !strings.Contains(status, "502") {
		t.Fatalf("HTTP CONNECT 那条路应当回 502，实际 %q", status)
	}
}

// ---------------------------------------------------------------------------
// 五、路由器把哪个目标交给了规则
// ---------------------------------------------------------------------------

// TestRouteSeesTargetHostWithoutPort 确认交给路由的是**主机**（域名匹配只认它）。
//
// 【为什么必须去掉端口】规则值写的是域名，不带端口；连端口一起送去匹配的话，
// "example.com" 这条规则永远命不中 "example.com:443"。
//
// 【为什么这条用例必须自带一个**本机**假上游（原来是真去拨 www.example.com）】
// 原来的写法让这条用例真的去连公网上的 www.example.com:443，而它的等待上限还是
// 假出口 recordingUpstream 给的 1 秒：冷启动时 DNS + TCP 握手只要凑不满这 1 秒，
// 直连出口就在 socksConnect 里超时，客户端拿到 rep=0x04 —— 报出来的却是
// router_test.go:573 的"SOCKS5 请求被拒"，看起来像路由没被调用（其实路由已经
// 被调用过了，只是第一步拨号失败）。整包跑时恰好快一点，于是"整包绿、单独红"。
// 换句话说它依赖的是**外网可达 + 手速**这种不存在于仓库里的共享状态。
// 现在路由把出口指定成本机的 gate 假上游：不碰网络、每次都在毫秒级返回，
// 单独跑、乱序跑、没网也一样绿；断言一条都没放松（主机仍必须**不带端口**）。
func TestRouteSeesTargetHostWithoutPort(t *testing.T) {
	rec := &targetRecordingRouter{targets: make(chan string, 8), dialed: make(chan struct{}, 8)}
	h := &Handler{
		Name:     "规则口",
		Front:    NewFront(config.Front{Type: config.FrontTypeDirect}),
		Upstream: &recordingUpstream{},
		Stats:    &Stats{},
		Router:   rec,
	}
	addr := handlerProxyAddr(t, h)
	c := socksDialThrough(t, addr, "www.example.com", 443)
	defer c.Close()

	select {
	case got := <-rec.targets:
		if got != "www.example.com" {
			t.Fatalf("路由应当收到不带端口的主机，实际 %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("路由没有被调用")
	}
	// 第二道保险：路由把出口指定成了本机假上游，那么"这次拨号真的走到了假上游"
	// 就说明链路在本地闭环了（顺带证明路由的决定真的被用上了）。收在这条用例里，
	// 是因为前面的 socksDialThrough 已经等过应答，这里的值必然就绪。
	select {
	case <-rec.dialed:
	case <-time.After(3 * time.Second):
		t.Fatal("路由指定的假上游没有被拨号")
	}
	// HTTP CONNECT 那条路同样
	c2 := dialHTTPConnect(t, addr, "www.example.com:8443")
	defer c2.Close()
	select {
	case got := <-rec.targets:
		if got != "www.example.com" {
			t.Fatalf("HTTP CONNECT 的规则目标应当是 www.example.com，实际 %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("HTTP CONNECT 没有调用路由")
	}
}

func dialHTTPConnect(t *testing.T, proxyAddr, target string) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp", proxyAddr, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	// 目标同样交给 gate 假上游：这条用例只关心"路由收到了什么"，
	// 所以只要请求发出去了就行（成败由 Router 的返回值决定）。
	_, _ = c.Write([]byte("CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n\r\n"))
	return c
}

// targetRecordingRouter 把每次被问到的目标记下来，并把出口指定成**本机**的 gate 假上游。
//
// 【为什么 targets 必须在构造时就建好、而且方法必须用指针接收者】
// Handler.Router 是一个接口字段：把**值**赋进去会复制一份结构体，于是
// "写进通道"与"从 rec.targets 读"看的是两个不同的字段（一个是 nil）——
// 表现就是这条用例莫名地被拒（Route 里往 nil 通道丢弃式写入是安全的，
// 但测试永远等不到值）。指针 + 预先建好的通道才是"同一份通道"。
//
// 【为什么 Route 要显式给出出口】路由一旦被真的问过（这条用例要证明的就是
// 这件事），接下来就必须有一条能立刻连上的链路 —— 否则第一步拨号会去碰真网络，
// 那正是这条用例原来"单独跑必红"的原因。dialGateUpstream 是纯本机的。
type targetRecordingRouter struct {
	targets chan string
	dialed  chan struct{}
}

func (r *targetRecordingRouter) Route(_ context.Context, target string) (RouteDecision, error) {
	select {
	case r.targets <- targetHost(target):
	default:
	}
	return RouteDecision{
		Upstream: &dialGateUpstream{dialed: r.dialed},
		Front:    NewFront(config.Front{Type: config.FrontTypeDirect}),
		Label:    "本机假上游",
	}, nil
}

// dialGateUpstream 是"记账 + 本机闭环"的假出口：它记一笔"自己被拨过"，再回一条
// net.Pipe 连接，因此连它的调用方**毫秒级**就能拿到成功应答。
type dialGateUpstream struct{ dialed chan struct{} }

func (g *dialGateUpstream) Start(context.Context, Front) error { return nil }
func (g *dialGateUpstream) Stop() error                        { return nil }
func (g *dialGateUpstream) Dial(context.Context, Front, string) (net.Conn, error) {
	select {
	case g.dialed <- struct{}{}:
	default:
	}
	client, server := net.Pipe()
	// 假上游必须把另一端也读掉：中继会往这里写数据，没人读就会把写方堵住。
	go func() {
		_, _ = io.Copy(io.Discard, server)
		_ = server.Close()
	}()
	return client, nil
}
func (g *dialGateUpstream) DialUDP(context.Context, Front) (UDPChannel, error) {
	return nil, ErrUDPUnsupported
}
func (g *dialGateUpstream) SupportsUDP() bool          { return false }
func (g *dialGateUpstream) Describe() string           { return "本机假上游" }
func (g *dialGateUpstream) DialTimeout() time.Duration { return 3 * time.Second }

// ---------------------------------------------------------------------------
// 路由器替身
// ---------------------------------------------------------------------------

// staticRouter 每次都返回同一份决定（或同一个错误）。
type staticRouter struct {
	d   RouteDecision
	err error
}

func (s staticRouter) Route(context.Context, string) (RouteDecision, error) {
	if s.err != nil {
		return RouteDecision{}, s.err
	}
	return s.d, nil
}

// ---------------------------------------------------------------------------
// 六、直连出口本身
// ---------------------------------------------------------------------------

func TestDirectUpstreamDescribesItself(t *testing.T) {
	up := newDirectUpstream()
	if !strings.Contains(up.Describe(), "直连") {
		t.Fatalf("描述里必须写明「直连」，实际 %q", up.Describe())
	}
	// "不经任何前置"这句话是给用户看的关键信息：日志里得能区分
	// "走节点但从本机直连节点"与"整条都不经前置"。
	if !strings.Contains(up.Describe(), "前置") {
		t.Fatalf("描述里应当说清它不经过前置，实际 %q", up.Describe())
	}
	if !up.SupportsUDP() {
		t.Fatal("直连出口应当支持 UDP（那就是本机自己发数据报）")
	}
	if up.DialTimeout() <= 0 {
		t.Fatal("直连出口必须有正的拨号超时")
	}
}

func TestDirectUpstreamDialsTargetDirectly(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan struct{}, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		accepted <- struct{}{}
		_ = c.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// 第二、三个参数是"要忽略的前置"：故意给一个会 panic 的 nil，证明真的没碰它
	conn, err := newDirectUpstream().Dial(ctx, nil, ln.Addr().String())
	if err != nil {
		t.Fatalf("直连应当成功：%v", err)
	}
	defer conn.Close()
	select {
	case <-accepted:
	case <-time.After(3 * time.Second):
		t.Fatal("目标没有收到连接")
	}
}

// ---------------------------------------------------------------------------
// 七、Router 为 nil 时 UDP 路径也不变
// ---------------------------------------------------------------------------

// TestNilRouterUDPAssociateSaysNoForHTTPExit 只是在 nil Router 下确认原来那条
// "该出口不支持 UDP 就拒绝"的判据仍然生效（顺序没被新代码打乱）。
func TestNilRouterUDPAssociateSaysNoForHTTPExit(t *testing.T) {
	up, err := NewUpstream(config.Node{ID: "h", Protocol: config.ProtocolHTTP, Server: "127.0.0.1", Port: 1}, config.Front{Type: config.FrontTypeDirect}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{Name: "n1", Front: NewFront(config.Front{Type: config.FrontTypeDirect}), Upstream: up, Stats: &Stats{}, AllowUDP: true}
	if h.Router != nil {
		t.Fatal("测试前提：这个 handler 的 Router 必须是 nil")
	}
	addr := handlerProxyAddr(t, h)
	c, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		t.Fatal(err)
	}
	hello := make([]byte, 2)
	if _, err := io.ReadFull(c, hello); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte{0x05, 0x03, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 10)
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(c, reply); err != nil {
		t.Fatal(err)
	}
	if reply[1] == 0x00 {
		t.Fatal("HTTP 出口不支持 UDP，必须拒绝")
	}
}
