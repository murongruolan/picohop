package wgproxy

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
	"github.com/murongruolan/picohop/internal/proxy"
)

// dialFrontIfAvailable 返回一个连到本地主流客户端的前置代理；没有就跳过测试。
func dialFrontIfAvailable(t *testing.T) proxy.Front {
	t.Helper()
	return dialFrontAt(t, "127.0.0.1", 10808)
}

// dialFrontAt 与 dialFrontIfAvailable 同义，但把"前置地址"参数化：
// 这样"前置不可达必须 Skip（而且必须**很快** Skip）"这条行为也能被测试钉住，
// 不必依赖用户机器上那个端口此刻到底有没有在听。
func dialFrontAt(t *testing.T, host string, port int) proxy.Front {
	t.Helper()
	fc := config.Front{Type: config.FrontTypeSocks5, Host: host, Port: port, TimeoutMs: 8000}
	front := proxy.NewFront(fc)

	// 先用 TCP 连一下，确认前置在
	d := net.Dialer{Timeout: 2 * time.Second}
	c, err := d.Dial("tcp", fc.Address())
	if err != nil {
		t.Skipf("前置代理 %s 不可用（未启动前置代理？）：%v", fc.Address(), err)
	}
	_ = c.Close()
	return front
}

// TestSocksUDPAssociateThroughFront 验证整条 WireGuard 方案的地基：
// 前置代理必须支持 SOCKS5 UDP ASSOCIATE，
// 否则 WireGuard 的握手包根本发不出去。
//
// 这里直接通过 UDP 通道向公网 DNS 发一个查询，能收到应答即证明 UDP 往返正常。
func TestSocksUDPAssociateThroughFront(t *testing.T) {
	front := dialFrontIfAvailable(t)
	defer front.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ch, err := front.DialUDP(ctx)
	if err != nil {
		t.Fatalf("前置代理不支持 UDP（UDP ASSOCIATE 失败）：%v", err)
	}
	defer ch.Close()

	// 组一个最小 DNS A 查询：example.com
	var q []byte
	q = append(q, 0xAB, 0xCD) // id
	q = append(q, 0x01, 0x00) // 标准查询，递归
	q = append(q, 0x00, 0x01) // qdcount
	q = append(q, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00)
	q = append(q, 7, 'e', 'x', 'a', 'm', 'p', 'l', 'e')
	q = append(q, 3, 'c', 'o', 'm')
	q = append(q, 0x00)       // root label
	q = append(q, 0x00, 0x01) // A
	q = append(q, 0x00, 0x01) // IN

	// 目标可用环境变量覆盖，用来区分"公网 UDP"与"私有地址 UDP"：
	// 主流客户端之类的前置通常对 TCP 私有地址走直连，但 UDP 未必同样处理。
	//
	// 【为什么是一串目标而不是单个 1.1.1.1】前置/上游对**境外** DNS 的 UDP 常常是丢掉的
	// （真机实测：经前置发 1.1.1.1:53 与 8.8.8.8:53 一个回包都没有，但 223.5.5.5:53
	// 立刻回了。同一时刻经前置发往本机环回的回声也正常 → 中继通道本身是好的）。
	// 写死一个可能被过滤的目标，会把"环境"变成"红"，却证明不了任何产品行为。
	// 现在按顺序试，**任何一个**目标完成往返即通过 —— 断言没削弱：真·不转发 UDP 时
	// 三个目标都不会有回包，仍然会红。
	dstHosts := []string{envOr("PICOHOP_UDP_TEST_HOST", "223.5.5.5"), "1.1.1.1", "8.8.8.8"}
	dstPort := 53
	if pv := os.Getenv("PICOHOP_UDP_TEST_PORT"); pv != "" {
		if n, e := strconv.Atoi(pv); e == nil {
			dstPort = n
		}
	}

	buf := make([]byte, 1500)
	// 【为什么不是"循环 + 每次 ReceiveFromUDP(nil, ...)"】
	// 这里原来是 `for time.Now().Before(deadline) { ch.ReceiveFromUDP(nil, buf) }`，
	// 看起来有 8 秒上限，**其实一次都没生效**：ReceiveFromUDP 的第一个参数是 quit 通道，
	// 传 nil 等于 `<-nil`（永久阻塞），而 DialUDP 时传的 ctx 在实现里根本没被用到。
	// 于是"前置可达但 UDP 收不到应答"就变成永久阻塞 —— go test ./... 挂满 600 秒
	// 才以 panic: test timed out after 10m0s 收场（2026-10-25 的历史日志里这条是 ok，
	// 因为那时前置没在跑、这个测试被 Skip 掉了）。
	//
	// 现在每次等待都**显式**给一个到点就关的 quit 通道，总时长也自己封顶在 8 秒：
	// "等不到应答"从"永久阻塞"变成"有限时间内判失败"。断言一个都没削弱。
	const totalWait = 8 * time.Second
	const perWait = 2500 * time.Millisecond
	deadline := time.Now().Add(totalWait)

	for _, dstHost := range dstHosts {
		if !time.Now().Before(deadline) {
			break
		}
		left := time.Until(deadline)
		if left > perWait {
			left = perWait
		}
		t.Logf("UDP 测试目标 %s:%d（本次最多等 %v）", dstHost, dstPort, left)
		if err := ch.SendToUDP(q, dstHost, dstPort); err != nil {
			t.Fatalf("发送 DNS 查询失败：%v", err)
		}

		// 这一轮的等待窗口：到点关掉 quit，ReceiveFromUDP 必然在 left 附近返回。
		// 用内核计时器而不是靠实现内部超时，是为了不依赖任何实现细节 ——
		// 即便某个实现完全无视 quit，外层总时长也仍然封顶（循环条件 + 最后的 Fatalf）。
		quit, stopWait := boundedQuit(left)
		attemptEnd := time.Now().Add(left)
		answered := false
		func() {
			for time.Now().Before(deadline) && time.Now().Before(attemptEnd) {
				n, host, port, err := ch.ReceiveFromUDP(quit, buf)
				if err != nil {
					// 这一轮窗口用完：换下一个目标（通道本身没问题，只是这个目标没被转发）。
					break
				}
				if n < 12 {
					continue
				}
				if binary.BigEndian.Uint16(buf[0:2]) != 0xABCD {
					continue
				}
				if !isDNSAnswer(buf[:n]) {
					continue
				}
				answered = true
				t.Logf("✅ 前置代理 UDP 往返正常：来自 %s:%d 的 DNS 应答 %d 字节", host, port, n)
				break
			}
		}()
		stopWait()
		if answered {
			return
		}
	}

	t.Fatalf("8 秒内没有收到可用的 DNS 应答（已按顺序试 %v）——前置代理的 UDP 通道可能被墙/被限", dstHosts)
}

func isDNSAnswer(pkt []byte) bool {
	flags := binary.BigEndian.Uint16(pkt[2:4])
	return flags&0x8000 != 0 && flags&0x000F == 0
}

// boundedQuit 返回一个"到点就被关掉"的 quit 通道。
//
// 【为什么要有它】ReceiveFromUDP 只有在 quit 被关掉时才立刻返回，所以测试里
// 想要一个**真的**上限，就必须自己提供一个会到点关闭的通道；传 nil 会让调用方
// 永久阻塞（这就是本次事故的机制）。
//
// 关闭动作是幂等的：调用 stop()（或到点回调）都只会关一次，
// 不会出现 "close of closed channel" 的 panic。
func boundedQuit(d time.Duration) (quit <-chan struct{}, stop func()) {
	ch := make(chan struct{})
	var once sync.Once
	closeOnce := func() { once.Do(func() { close(ch) }) }
	// 读端只需要 <-chan；关闭由这里的闭包负责，避免多个关闭入口。
	quit = ch
	timer := time.AfterFunc(d, closeOnce)
	stop = func() {
		timer.Stop()
		closeOnce()
	}
	return quit, stop
}

// TestSocksUDPChannelReceiveFromUDPNilQuitIsBounded 钉住本缺陷的**产品侧契约**：
// ReceiveFromUDP 收到 nil quit（调用方没给取消信号）时，绝不可以在"没有数据报"
// 的情况下永久阻塞，必须在一个有限的窗口内返回。
//
// 【为什么这条是回归测试而不是装饰】`select` 对 nil channel 的收发是永久阻塞，
// 所以旧实现（裸 select + `case <-quit`）在这里会永远卡住，本测试会以超时失败。
// 覆盖的正是 SOCKS5 前置那条通道 —— 出问题的那个用例走的就是它。
//
// 这里起一个最小的假 SOCKS5 服务端并把 relay 指向一个**只绑不答**的 UDP 套接字，
// 于是"通道建得起来、但永远收不到数据报"这个状态是确定性构造出来的，
// 不依赖公网、也不依赖用户机器上的前置。
func TestSocks5UDPChannelReceiveFromUDPNilQuitIsBounded(t *testing.T) {
	front, relay := startNeverAnsweringUDPSocksFront(t)
	defer front.Close()

	ch, err := front.DialUDP(context.Background())
	if err != nil {
		t.Fatalf("建立 UDP 通道失败：%v", err)
	}
	defer ch.Close()
	_ = relay // relay 是被测通道的对端；本用例只要求它不回包

	// 窗口按契约取值，再加一倍余量：慢了就说明兜底没生效（比如又变回永久阻塞）。
	budget := proxy.ProxyUDPRecvTimeout*2 + 2*time.Second

	done := make(chan error, 1)
	start := time.Now()
	go func() {
		_, _, _, rerr := ch.ReceiveFromUDP(nil, make([]byte, 64))
		done <- rerr
	}()

	select {
	case rerr := <-done:
		if !errors.Is(rerr, proxy.ErrUDPReceiveTimeout) {
			t.Fatalf("nil quit 且没有数据报时应当返回 ErrUDPReceiveTimeout（通道没坏，调用方可重试），实际 %v", rerr)
		}
		if waited := time.Since(start); waited > budget {
			t.Fatalf("nil quit 的兜底窗口不该超过 %v，实际等了 %v", budget, waited)
		}
		t.Logf("✅ nil quit 在 %v 内返回（兜底窗口 %v）", time.Since(start), proxy.ProxyUDPRecvTimeout)
	case <-time.After(budget):
		t.Fatalf("ReceiveFromUDP(nil, …) 在 %v 内没有返回：这就是 go test ./... 挂满 600 秒的机制，"+
			"select 里对 nil channel 的收发是永久阻塞", budget)
	}
}

// startNeverAnsweringUDPSocksFront 起一个最小 SOCKS5 服务端（只握手 + UDP ASSOCIATE），
// relay 指向一个绑在环回上、没有任何人回包的 UDP 套接字，返回可用的前置与那个 relay。
func startNeverAnsweringUDPSocksFront(t *testing.T) (proxy.Front, *net.UDPConn) {
	t.Helper()

	// relay：绑定但不回包。"永远等不到数据报"由此确定。
	relay, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("建回环 relay 失败：%v", err)
	}
	t.Cleanup(func() { _ = relay.Close() })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("起假 SOCKS5 服务端失败：%v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	relayPort := relay.LocalAddr().(*net.UDPAddr).Port

	go func() {
		conn, aerr := ln.Accept()
		if aerr != nil {
			return
		}
		defer conn.Close()

		// greeting：VER NMETHODS METHOD（0x05 = SOCKS5，0x00 = 无需认证），回 0x05 0x00。
		head := make([]byte, 3)
		if _, rerr := io.ReadFull(conn, head); rerr != nil {
			return
		}
		if _, werr := conn.Write([]byte{0x05, 0x00}); werr != nil {
			return
		}

		// 请求：VER CMD RSV ATYP + ADDR + PORT（本客户端固定发 IPv4 通配，CMD=0x03 UDP ASSOCIATE）。
		req := make([]byte, 10)
		if _, rerr := io.ReadFull(conn, req); rerr != nil {
			return
		}
		if req[0] != 0x05 || req[1] != 0x03 || req[3] != 0x01 {
			return
		}
		// 应答：VER REP RSV ATYP=0x01 + 127.0.0.1 + relay 端口。
		resp := []byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, byte(relayPort >> 8), byte(relayPort)}
		if _, werr := conn.Write(resp); werr != nil {
			return
		}
		// 之后一直挂着，直到客户端关闭控制连接。
		_, _ = conn.Read(make([]byte, 1))
	}()

	fc := config.Front{Type: config.FrontTypeSocks5, Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, TimeoutMs: 3000}
	return proxy.NewFront(fc), relay
}

// TestDialFrontIfAvailableSkipsWhenFrontUnreachable 钉住测试侧的**跳过快路径**：
// 前置不可达时必须很快 Skip，而不是在探测阶段就耗满 TCP 超时、更不能挂住。
//
// 这里刻意写死一个"本机一定没人监听"的端口：它把"前置不可达"这件事变成
// 确定性输入，不依赖用户机器上 10808 此刻有没有在听（否则这条测试会随着
// 前置的启停时红时绿 —— 那正是这次事故的成因：前置在跑，用例从 Skip 变成真跑 UDP）。
func TestDialFrontIfAvailableSkipsWhenFrontUnreachable(t *testing.T) {
	// 127.0.0.1:10810：与本机主流客户端 10808 / 管理口 10809 都不同，且实测无人监听。
	start := time.Now()
	_ = dialFrontAt(t, "127.0.0.1", 10810)
	elapsed := time.Since(start)

	// 走到这里说明探测把"连不上"当成了"可用"——那正是本次事故的形态：
	// 用例不再 Skip，于是真的去跑网络往返，然后永久阻塞。
	t.Fatalf("前置 127.0.0.1:10810 不可达时必须 Skip（探测用时 %v）", elapsed)
}

var errNotImplemented = errors.New("not implemented")
