package app

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
	"github.com/murongruolan/picohop/internal/proxy"
)

// ---------------------------------------------------------------------------
// 假上游：一个最小的 SOCKS5 服务端
//
// 【为什么用它，而不是去打真实服务器】「全局节点端口」要证明的是"从这个口
// 进来的流量真的经全局节点出去了"。用一个本机假上游当节点，就能把整条链路
// （客户端 → 全局端口 → 前置(直连) → 假上游）走完，并断言**请求真的到达了**
// ——不依赖任何外部网络，也不碰真实 data\。
// ---------------------------------------------------------------------------

// fakeSocks5Upstream 起一个"只做 CONNECT 握手"的最小 SOCKS5 服务端。
//
// 握手成功后会往链路里写一句握手语（handshake）：调用方读到它就足以证明
// "整条链路是真的通到了这里"，而不需要再实现双向转发。
//
// targets 非 nil 时，每读到一个请求目标就往里塞一条（丢弃式、带缓冲，
// 理由见 rulesport_test.go 的 fakeUpstreamWithTargets）。它同时也是"这个
// 服务端被当成一跳前置用"时的记录点 —— 那时收到的是**节点服务器地址**。
func fakeSocks5Upstream(t *testing.T, targets chan string) (addr string, conns *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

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
				host, port, err := readFakeSocksAddr(c, head[3])
				if err != nil {
					return
				}
				if targets != nil {
					select {
					case targets <- net.JoinHostPort(host, strconv.Itoa(port)):
					default:
					}
				}
				// 成功应答
				if _, err := c.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
					return
				}
				// 说一句话再挂着：调用方读到它 = "链路真的通到假上游了"
				_, _ = io.WriteString(c, fakeUpstreamGreeting)
				_, _ = io.Copy(io.Discard, c)
			}(c)
		}
	}()
	return ln.Addr().String(), conns
}

// fakeUpstreamGreeting 是假上游握手成功后回的那句话。
const fakeUpstreamGreeting = "upstream-reached"

// fakeSocks5Forwarder 是一个**真的会转发字节**的最小 SOCKS5 前置。
//
// 【为什么需要它（而不是上面那个假上游）】上面那个假上游握手完只说一句话就
// 把后续字节丢掉；它当"出口上游"用正好（我们只关心"到没到"），但当"节点的前置"
// 用时就不行了：节点还要在前置隧道里再做一次 SOCKS5 握手，而那次握手会打给
// 假上游、被丢掉 —— 于是节点永远建不起来。
//
// 这个替身把 CONNECT 之后的两条流对接起来，于是"经前置 → 到节点服务器"这条
// 链路真的能跑通；同时它记下自己**被拨了几次**、以及它替客户端连了哪个地址。
// 域名分流那几条用例靠这两个记录区分"走了节点"与"真的直连"。
func fakeSocks5Forwarder(t *testing.T) (addr string, dials *atomic.Int64, targets chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var count atomic.Int64
	dials = &count
	targets = make(chan string, 16)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			count.Add(1)
			go func(client net.Conn) {
				defer client.Close()
				if _, err := io.ReadFull(client, make([]byte, 3)); err != nil {
					return
				}
				if _, err := client.Write([]byte{0x05, 0x00}); err != nil {
					return
				}
				head := make([]byte, 4)
				if _, err := io.ReadFull(client, head); err != nil {
					return
				}
				host, port, err := readFakeSocksAddr(client, head[3])
				if err != nil {
					return
				}
				upstream, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 3*time.Second)
				if err != nil {
					_, _ = client.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
					return
				}
				defer upstream.Close()
				if _, err := client.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
					return
				}
				select {
				case targets <- net.JoinHostPort(host, strconv.Itoa(port)):
				default:
				}
				done := make(chan struct{}, 2)
				go func() { _, _ = io.Copy(upstream, client); done <- struct{}{} }()
				go func() { _, _ = io.Copy(client, upstream); done <- struct{}{} }()
				<-done
			}(c)
		}
	}()
	return ln.Addr().String(), dials, targets
}

// readFakeSocksAddr 读一个 SOCKS5 地址并返回 (host, port)。
//
// 与 skipSocksAddr 是同一段解析，只是把值留下来 —— 域名分流那几条用例要靠它
// 断言"上游收到的目标就是我们请求的那个"。
func readFakeSocksAddr(c net.Conn, atyp byte) (string, int, error) {
	var host string
	switch atyp {
	case 0x01:
		b := make([]byte, 4)
		if _, err := io.ReadFull(c, b); err != nil {
			return "", 0, err
		}
		host = net.IP(b).String()
	case 0x03:
		var l [1]byte
		if _, err := io.ReadFull(c, l[:]); err != nil {
			return "", 0, err
		}
		b := make([]byte, int(l[0]))
		if _, err := io.ReadFull(c, b); err != nil {
			return "", 0, err
		}
		host = string(b)
	case 0x04:
		b := make([]byte, 16)
		if _, err := io.ReadFull(c, b); err != nil {
			return "", 0, err
		}
		host = net.IP(b).String()
	default:
		return "", 0, fmt.Errorf("未知的地址类型 %d", atyp)
	}
	p := make([]byte, 2)
	if _, err := io.ReadFull(c, p); err != nil {
		return "", 0, err
	}
	return host, int(p[0])<<8 | int(p[1]), nil
}

func skipSocksAddr(c net.Conn, atyp byte) error {
	switch atyp {
	case 0x01:
		_, err := io.ReadFull(c, make([]byte, 4))
		return err
	case 0x03:
		var l [1]byte
		if _, err := io.ReadFull(c, l[:]); err != nil {
			return err
		}
		_, err := io.ReadFull(c, make([]byte, int(l[0])))
		return err
	case 0x04:
		_, err := io.ReadFull(c, make([]byte, 16))
		return err
	default:
		return fmt.Errorf("未知的地址类型 %d", atyp)
	}
}

// waitGlobalPortRunning 等「全局节点端口」真的在监听，返回当时的状态。
//
// 【为什么不在这里判失败】"没起来"有的用例要当成结论（端口被占那条），
// 所以这里只负责等"结论出来了"（起来了、或者记下了失败原因），
// 判据留给调用方 —— 它才知道自己期望哪一种。
//
// 【为什么要看状态而不是直接拨端口】状态里带着原因：等超时的时候
// 把它打出来，比"连不上"三个字有用得多。
func waitGlobalPortRunning(t *testing.T, a *App, port int) proxyServerAddr {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := a.GlobalNodePortStatus()
		if st.Running {
			return proxyServerAddr{addr: st.Addr, port: st.Port}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("等不到全局节点端口 %d 开始监听：%+v", port, a.GlobalNodePortStatus())
	return proxyServerAddr{}
}

type proxyServerAddr struct {
	addr string
	port int
}

// waitGlobalPortStopped 等这个端口上不再有人监听（该停的时候真的停了）。
//
// 判据用"能不能 bind 上"而不是读状态：状态说停了、端口却还占着，
// 正是这类功能最容易出的错（用户随后改回同一个端口会失败）。
func waitGlobalPortStopped(t *testing.T, port int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err == nil {
			_ = ln.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("端口 %d 一直被别人占着：监听器没有真的关掉", port)
}

// globalPortTestApp 造一个测试用 App：一个指向假上游的节点 + 全局节点端口。
//
// nodeActive 控制这个节点有没有被激活 —— 本功能的核心就是"没激活也能用"。
// globalPort <= 0 表示不设置（保持默认的 0 = 关闭）。
func globalPortTestApp(t *testing.T, upAddr string, nodeActive bool, globalPort int) (*App, int) {
	t.Helper()
	host, portStr, err := net.SplitHostPort(upAddr)
	if err != nil {
		t.Fatal(err)
	}
	upPort, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}

	base := freeBase(t, 17800, 3)
	node := config.Node{
		ID: "gn", Name: "全局", Protocol: config.ProtocolSOCKS5,
		ListenHost: "127.0.0.1", ListenPort: base,
		Server: host, Port: upPort, Front: config.FrontDirect,
	}
	a := newTestApp(t, []config.Node{node}, config.Front{Type: config.FrontTypeDirect})

	s := a.Settings()
	s.GlobalNodeID = "gn"
	if globalPort > 0 {
		s.GlobalNodePort = globalPort
	}
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	if nodeActive {
		if err := a.Activate([]string{"gn"}); err != nil {
			t.Fatalf("激活全局节点失败：%v", err)
		}
	}
	// SetSettings 里已经对齐过一次，这里再对齐一次，保证"无论走哪条路"都一样
	a.reconcileGlobalNodePort()
	return a, base
}

// ---------------------------------------------------------------------------
// 一、核心：全局节点**未激活**时，从这个端口也能出去
// ---------------------------------------------------------------------------

// TestGlobalNodePortWorksWithoutActiveNode 是本功能最重要的一条。
//
// 【它证明的是什么】节点没有被激活（它自己的 listenPort 上没有任何人在监听），
// 但从「全局节点端口」拨进去，流量经全局节点真的到达了远端。
// 换句话说：这个口是一条**独立**链路，不依赖节点的激活状态、也不占用它的端口。
func TestGlobalNodePortWorksWithoutActiveNode(t *testing.T) {
	upAddr, upstreamConns := fakeSocks5Upstream(t, nil)
	gp := freeBase(t, 17600, 1)
	a, nodePort := globalPortTestApp(t, upAddr, false, gp)

	// 前提：节点确实没有被激活 —— 否则这条测试证明不了"未激活也能用"。
	if srv := a.serverOf("gn"); srv != nil && srv.Running() {
		t.Fatal("测试前提不成立：全局节点不该是激活状态")
	}
	if n, _ := a.GetNode("gn"); n.Active {
		t.Fatal("测试前提不成立：全局节点不该是 Active")
	}
	// 节点自己的端口上不该有人监听
	if st := a.PortStatus(nodePort, ""); st.Busy {
		t.Fatalf("节点端口 %d 有人监听，说明这条测试走的不是「独立链路」", nodePort)
	}

	got := waitGlobalPortRunning(t, a, gp)
	if got.port != gp {
		t.Fatalf("应当监听设置里的 %d，实际 %+v", gp, got)
	}

	// 从全局端口拨一次 SOCKS5：能拨通 + 假上游真的被连上 = 链路成立
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := proxy.DialSOCKS5(ctx, got.addr, "example.com:80", 5*time.Second)
	if err != nil {
		t.Fatalf("从全局节点端口拨号失败：%v", err)
	}
	defer conn.Close()

	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, len(fakeUpstreamGreeting))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("读不到假上游的握手语（流量没到远端）：%v", err)
	}
	if string(buf) != fakeUpstreamGreeting {
		t.Fatalf("收到的不是上游握手语：%q", buf)
	}
	if upstreamConns.Load() == 0 {
		t.Fatal("假上游一次都没被连过：流量根本没走全局节点出去")
	}
}

// TestGlobalNodePortSpeaksMixedProtocol 锁死"与节点端口一致的形态"（SOCKS5 + HTTP）。
//
// 【为什么值得单测】最容易出的错是"这个口只支持 SOCKS5"——而使用者拿到的
// 体验与节点端口不一致（浏览器配成 HTTP 代理就连不上），却很难看出原因。
func TestGlobalNodePortSpeaksMixedProtocol(t *testing.T) {
	upAddr, _ := fakeSocks5Upstream(t, nil)
	gp := freeBase(t, 17650, 1)
	a, _ := globalPortTestApp(t, upAddr, false, gp)
	got := waitGlobalPortRunning(t, a, gp)

	// HTTP 那条路：CONNECT 目标:端口，期望 200
	conn, err := net.DialTimeout("tcp", got.addr, 3*time.Second)
	if err != nil {
		t.Fatalf("连不上全局节点端口：%v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(conn, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("读不到 HTTP 代理应答：%v", err)
	}
	if !strings.Contains(line, "200") {
		t.Fatalf("HTTP 代理路径没有打通，应答是 %q", strings.TrimSpace(line))
	}
}

// ---------------------------------------------------------------------------
// 二、不该监听的时候就不监听
// ---------------------------------------------------------------------------

// TestGlobalNodePortZeroMeansOff 端口 = 0 → 不监听（默认值就是关闭）。
func TestGlobalNodePortZeroMeansOff(t *testing.T) {
	upAddr, _ := fakeSocks5Upstream(t, nil)
	a, _ := globalPortTestApp(t, upAddr, false, 0)

	st := a.GlobalNodePortStatus()
	if st.Enabled || st.Running || st.Port != 0 {
		t.Fatalf("端口为 0 时不该有任何监听：%+v", st)
	}
	if st.Error != "" {
		t.Fatalf("「关闭」不是错误，不该有错误提示：%+v", st)
	}
}

// TestGlobalNodePortNeedsGlobalNode 端口 > 0 但没有全局节点 → 不监听，且说明原因。
func TestGlobalNodePortNeedsGlobalNode(t *testing.T) {
	upAddr, _ := fakeSocks5Upstream(t, nil)
	host, portStr, _ := net.SplitHostPort(upAddr)
	upPort, _ := strconv.Atoi(portStr)
	base := freeBase(t, 17900, 1)
	a := newTestApp(t, []config.Node{{
		ID: "gn", Name: "全局", Protocol: config.ProtocolSOCKS5,
		ListenHost: "127.0.0.1", ListenPort: base, Server: host, Port: upPort,
		Front: config.FrontDirect,
	}}, config.Front{Type: config.FrontTypeDirect})

	gp := freeBase(t, 17920, 1)
	s := a.Settings()
	// 故意只设端口、不设全局节点
	s.GlobalNodeID = ""
	s.GlobalNodePort = gp
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	a.reconcileGlobalNodePort()

	st := a.GlobalNodePortStatus()
	if st.Running {
		t.Fatalf("没有全局节点时不该监听：%+v", st)
	}
	if !st.Enabled {
		t.Fatal("端口 > 0 就应当报告「用户开着它」")
	}
	if st.Error == "" {
		t.Fatal("没有全局节点时必须给出原因（使用者明确要求日志里说明）")
	}
	// 端口上确实没人监听
	waitGlobalPortStopped(t, gp)
}

// TestGlobalNodePortSurvivesPortInUse 端口被别的程序占着 → 不崩、状态里说得清。
//
// 【怎么造出"被本机其它程序占着"】先自己起一个监听器占住某个端口，**但不登记
// 进本项目**：于是 a.Check() 会把它判成"本机其它程序占用"（不是配置冲突，
// 配置冲突那条路归 Validate）。占用者用 127.0.0.1 而不是 0.0.0.0 ——
// Windows 上"0.0.0.0:port"实际等于"[::]:port"，它与"127.0.0.1:port"
// 是**可以共存**的（实测），拿它当占用者根本挡不住后面那次 bind。
func TestGlobalNodePortSurvivesPortInUse(t *testing.T) {
	peer, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("起不了占用用的监听器（%v），跳过", err)
	}
	defer peer.Close()
	_, busyStr, _ := net.SplitHostPort(peer.Addr().String())
	busyPort, _ := strconv.Atoi(busyStr)

	upAddr, _ := fakeSocks5Upstream(t, nil)
	a, _ := globalPortTestApp(t, upAddr, false, busyPort)

	st := waitGlobalPortUnavailable(t, a, busyPort)
	if st.Running {
		t.Fatalf("端口已被占用，不该报告成功：%+v", st)
	}
	if st.Error == "" {
		t.Fatal("端口被占用时必须留下原因（含端口号的明确日志）")
	}

	// 【关键】不能影响别的功能：节点照样能激活、别的口照样能用
	if err := a.Activate([]string{"gn"}); err != nil {
		t.Fatalf("全局端口启动失败不该影响节点激活：%v", err)
	}
	if srv := a.serverOf("gn"); srv == nil || !srv.Running() {
		t.Fatal("节点没有起来")
	}

	// 【"下次再试"用一个确定的场景来验：改端口】不去赌"把一个活着的监听器关掉
	// 之后端口立刻能重新 bind"—— 那多半是 TIME_WAIT 之类由操作系统决定的事，
	// 与本功能无关。这里改成换一个空闲端口（一次真实的"条件变化"），
	// 状态机必须自己在新端口上起来。
	free := freeBase(t, 24000, 1)
	s := a.Settings()
	s.GlobalNodePort = free
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	a.reconcileGlobalNodePort()
	waitGlobalPortRunning(t, a, free)
}

// waitGlobalPortUnavailable 等状态机把"这个口起不来"这一步走完，返回最终状态。
//
// 【为什么不在这里 t.Fatal】"起不来"正是有的用例（端口被占）想要的结果，
// 把判据留给调用方：这里只负责等"结论出来了"（真失败了、或者反而起来了）。
//
// 判据是"状态里有错误原因"，而不是"永远不 Running"：进程被抢占的时序下
// 也可能晚一点才绑上（那种情况调用方会看到 Running 为真，然后自己断言失败）。
func waitGlobalPortUnavailable(t *testing.T, a *App, port int) GlobalNodePortStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := a.GlobalNodePortStatus()
		if st.Running {
			return st // 调用方自己判：这个场合它不该是 Running
		}
		if st.Error != "" && st.Error != "尚未开始监听" {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("等不到端口 %d 的失败结论：%+v", port, a.GlobalNodePortStatus())
	return GlobalNodePortStatus{}
}

// ---------------------------------------------------------------------------
// 三、运行中变更：改端口 / 换全局节点 / 删全局节点
// ---------------------------------------------------------------------------

// TestGlobalNodePortFollowsPortChange 改端口 → 旧监听关掉、新监听生效。
func TestGlobalNodePortFollowsPortChange(t *testing.T) {
	upAddr, _ := fakeSocks5Upstream(t, nil)
	first := freeBase(t, 18000, 1)
	second := first + 1
	a, _ := globalPortTestApp(t, upAddr, false, first)
	waitGlobalPortRunning(t, a, first)

	// 改端口
	s := a.Settings()
	s.GlobalNodePort = second
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	a.reconcileGlobalNodePort()
	waitGlobalPortRunning(t, a, second)
	// 旧口必须真的关掉（"该停就停"）—— 否则用户的新端口看着生效了、旧端口还开着
	waitGlobalPortStopped(t, first)

	// 再改成 0：全局关闭，两个口都不该有人监听
	s = a.Settings()
	s.GlobalNodePort = 0
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	a.reconcileGlobalNodePort()
	waitGlobalPortStopped(t, second)
	if st := a.GlobalNodePortStatus(); st.Running {
		t.Fatalf("改成 0 之后不该还在监听：%+v", st)
	}
}

// TestGlobalNodePortRebuildsOnNodeChange 换全局节点 → 旧链路关掉、新链路指向新节点。
//
// 【为什么必须重建】链路是在构造时按节点配置建好的（出口、前置都定了），
// 换节点之后继续用旧对象就是"设置里写着 B、实际从 A 出去"。
func TestGlobalNodePortRebuildsOnNodeChange(t *testing.T) {
	upA, connsA := fakeSocks5Upstream(t, nil)
	upB, connsB := fakeSocks5Upstream(t, nil)
	hostA, portAStr, _ := net.SplitHostPort(upA)
	pa, _ := strconv.Atoi(portAStr)
	hostB, portBStr, _ := net.SplitHostPort(upB)
	pb, _ := strconv.Atoi(portBStr)

	base := freeBase(t, 18100, 2)
	a := newTestApp(t, []config.Node{
		{ID: "a", Name: "A", Protocol: config.ProtocolSOCKS5, ListenHost: "127.0.0.1", ListenPort: base, Server: hostA, Port: pa, Front: config.FrontDirect},
		{ID: "b", Name: "B", Protocol: config.ProtocolSOCKS5, ListenHost: "127.0.0.1", ListenPort: base + 1, Server: hostB, Port: pb, Front: config.FrontDirect},
	}, config.Front{Type: config.FrontTypeDirect})

	gp := freeBase(t, 18120, 1)
	s := a.Settings()
	s.GlobalNodeID = "a"
	s.GlobalNodePort = gp
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	a.reconcileGlobalNodePort()
	waitGlobalPortRunning(t, a, gp)

	dialOnce := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, err := proxy.DialSOCKS5(ctx, a.GlobalNodePortStatus().Addr, "example.com:80", 5*time.Second)
		if err != nil {
			t.Fatalf("拨号失败：%v", err)
		}
		defer c.Close()
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		buf := make([]byte, len(fakeUpstreamGreeting))
		if _, err := io.ReadFull(c, buf); err != nil {
			t.Fatalf("读不到上游握手语：%v", err)
		}
	}
	dialOnce()
	if connsA.Load() == 0 {
		t.Fatal("第一次应当走节点 A 的假上游")
	}

	// 换成 B
	s = a.Settings()
	s.GlobalNodeID = "b"
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	// SetSettings → RestartAll → syncGlobalNodePort 是后台跑的，这里直接对齐一次
	a.reconcileGlobalNodePort()
	waitGlobalPortRunning(t, a, gp)
	if st := a.GlobalNodePortStatus(); st.NodeID != "b" || st.NodeName != "B" {
		t.Fatalf("状态里应当已经指向 B：%+v", st)
	}

	before := connsB.Load()
	dialOnce()
	if connsB.Load() <= before {
		t.Fatal("换全局节点之后，流量仍然没走到新节点 B —— 链路没有被重建")
	}
}

// TestGlobalNodePortStopsWhenGlobalNodeDeleted 删掉全局节点 → 端口跟着停。
func TestGlobalNodePortStopsWhenGlobalNodeDeleted(t *testing.T) {
	upAddr, _ := fakeSocks5Upstream(t, nil)
	gp := freeBase(t, 18200, 1)
	a, _ := globalPortTestApp(t, upAddr, false, gp)
	waitGlobalPortRunning(t, a, gp)

	if err := a.DeleteNodes([]string{"gn"}); err != nil {
		t.Fatal(err)
	}
	// DeleteNodes 末尾会通知状态机；再对齐一次保证时序确定
	a.reconcileGlobalNodePort()
	waitGlobalPortStopped(t, gp)

	st := a.GlobalNodePortStatus()
	if st.Running {
		t.Fatalf("全局节点已被删除，端口不该还在监听：%+v", st)
	}
	if st.Error == "" {
		t.Fatal("全局节点不存在时必须给出原因")
	}
}

// ---------------------------------------------------------------------------
// 四、首次设置全局节点时自动分配端口
// ---------------------------------------------------------------------------

// globalPortAllocTestApp 造一个 App：节点已有本地端口，全局节点尚未设置。
//
// 走的是真实的"写配置 → New 载入"这条路，所以"JSON 里有没有 globalNodePort
// 这个键"这件事是真的（而不是内存里凭空构造的 Config）—— 自动分配的判据
// 恰恰依赖它。
func globalPortAllocTestApp(t *testing.T, portStart int, frontPort int) (*App, []config.Node) {
	t.Helper()
	base := freeBase(t, 21000, 3)
	nodes := []config.Node{
		{ID: "a", Name: "A", Protocol: config.ProtocolSOCKS5, ListenHost: "127.0.0.1", ListenPort: base, Server: "127.0.0.1", Port: 9, Front: config.FrontDirect},
		{ID: "b", Name: "B", Protocol: config.ProtocolSOCKS5, ListenHost: "127.0.0.1", ListenPort: base + 1, Server: "127.0.0.1", Port: 9, Front: config.FrontDirect},
		{ID: "c", Name: "C", Protocol: config.ProtocolSOCKS5, ListenHost: "127.0.0.1", ListenPort: base + 2, Server: "127.0.0.1", Port: 9, Front: config.FrontDirect},
	}
	a := newTestApp(t, nodes, config.Front{Type: config.FrontTypeSocks5, Host: "127.0.0.1", Port: frontPort})
	s := a.Settings()
	s.PortStart = portStart
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	return a, nodes
}

// TestEnsureGlobalNodePortAllocsOnFirstSet 首次设置全局节点 → 自动分配一个端口。
func TestEnsureGlobalNodePortAllocsOnFirstSet(t *testing.T) {
	const frontPort = 49999
	start := freeBase(t, 21200, 8)
	a, nodes := globalPortAllocTestApp(t, start, frontPort)

	// 起点之一被节点占着：分配器必须跳过它（复用 ports.Allocator 的全部意义）
	a2, _ := globalPortAllocTestApp(t, nodes[0].ListenPort, frontPort)

	for _, app := range []*App{a, a2} {
		before := app.Settings()
		if before.GlobalNodePort != 0 {
			t.Fatalf("前提不成立：初始端口应当是 0，实际 %d", before.GlobalNodePort)
		}
		if before.GlobalNodePortExplicit {
			t.Fatal("前提不成立：从没设过时不该是「显式设置过」")
		}

		port, allocated, err := app.EnsureGlobalNodePort("a")
		if err != nil {
			t.Fatalf("自动分配失败：%v", err)
		}
		if !allocated {
			t.Fatal("首次设置全局节点应当自动分配一个端口")
		}
		if port < 1 || port > 65535 {
			t.Fatalf("分配出来的端口非法：%d", port)
		}

		// 落盘了（重启之后还在），而且被标记成"显式设置过"：
		// 从此这个端口属于用户，换全局节点也不动它。
		got := app.Settings()
		if got.GlobalNodePort != port {
			t.Fatalf("端口没有写回配置：期望 %d，实际 %d", port, got.GlobalNodePort)
		}
		if !got.GlobalNodePortExplicit {
			t.Fatal("自动分配之后应当标记成「显式设置过」")
		}
	}
}

// TestEnsureGlobalNodePortSkipsOccupiedPorts 分配出来的端口不能撞上任何本地监听口。
func TestEnsureGlobalNodePortSkipsOccupiedPorts(t *testing.T) {
	const frontPort = 49998
	// 起点直接落在第一个节点的端口上：分配器必须往后顺延
	base := freeBase(t, 21400, 6)
	nodes := []config.Node{
		{ID: "a", Name: "A", Protocol: config.ProtocolSOCKS5, ListenHost: "127.0.0.1", ListenPort: base, Server: "127.0.0.1", Port: 9, Front: config.FrontDirect},
		{ID: "b", Name: "B", Protocol: config.ProtocolSOCKS5, ListenHost: "127.0.0.1", ListenPort: base + 1, Server: "127.0.0.1", Port: 9, Front: config.FrontDirect},
	}
	a := newTestApp(t, nodes, config.Front{Type: config.FrontTypeSocks5, Host: "127.0.0.1", Port: frontPort})
	s := a.Settings()
	s.PortStart = base
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}

	port, allocated, err := a.EnsureGlobalNodePort("a")
	if err != nil || !allocated {
		t.Fatalf("自动分配失败：allocated=%v err=%v", allocated, err)
	}
	for _, n := range nodes {
		if port == n.ListenPort {
			t.Fatalf("自动分配撞上了节点端口 %d", port)
		}
	}
	if port == frontPort {
		t.Fatalf("自动分配撞上了前置代理端口 %d", port)
	}
	// 配置校验也必须干净（它就是冲突的权威判据）
	s = a.Settings()
	s.GlobalNodeID = "a"
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	for _, is := range a.Validate() {
		if is.Field == "globalNodePort" {
			t.Fatalf("自动分配之后不该有端口冲突：%+v", is)
		}
	}
}

// TestEnsureGlobalNodePortKeepsManualValue 手动填过的端口 → 不随机、不改。
func TestEnsureGlobalNodePortKeepsManualValue(t *testing.T) {
	const frontPort = 49997
	start := freeBase(t, 21600, 6)
	a, _ := globalPortAllocTestApp(t, start, frontPort)

	manual := start + 4
	s := a.Settings()
	s.GlobalNodePort = manual
	s.GlobalNodePortExplicit = true
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}

	port, allocated, err := a.EnsureGlobalNodePort("a")
	if err != nil {
		t.Fatal(err)
	}
	if allocated {
		t.Fatalf("已经手动填过端口 %d，不该再分配（实际给了 %d）", manual, port)
	}
	if got := a.Settings().GlobalNodePort; got != manual {
		t.Fatalf("手动填的端口被改掉了：期望 %d，实际 %d", manual, got)
	}
}

// TestEnsureGlobalNodePortKeepsGlobalNodeSwap 换全局节点 → 端口不变。
func TestEnsureGlobalNodePortKeepsGlobalNodeSwap(t *testing.T) {
	const frontPort = 49996
	start := freeBase(t, 21800, 6)
	a, _ := globalPortAllocTestApp(t, start, frontPort)

	port, allocated, err := a.EnsureGlobalNodePort("a")
	if err != nil || !allocated {
		t.Fatalf("首次设置应当分配：allocated=%v err=%v", allocated, err)
	}
	s := a.Settings()
	s.GlobalNodeID = "a"
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}

	// 换成另一个节点：端口属于"全局节点这个槽位"，不跟着节点走
	if p, again, err := a.EnsureGlobalNodePort("b"); err != nil || again {
		t.Fatalf("换全局节点不该再分配：again=%v err=%v port=%d", again, err, p)
	}
	if got := a.Settings().GlobalNodePort; got != port {
		t.Fatalf("换全局节点之后端口变了：期望 %d，实际 %d", port, got)
	}
	// 取消全局节点（传空串）同样不该动端口
	if _, again, err := a.EnsureGlobalNodePort(""); err != nil || again {
		t.Fatalf("取消全局节点不该分配：again=%v err=%v", again, err)
	}
}

// TestEnsureGlobalNodePortRespectsExplicitZero 用户显式设成 0（关闭）→ 不再自动分配。
//
// 【为什么这条必须覆盖】"显式 0"是最容易被写坏的一种：0 同时也是"没设过"的
// 默认值，一旦判据退回"看值不看键"，用户明确关掉的端口就会在下次设置
// 全局节点时自己长回来。
func TestEnsureGlobalNodePortRespectsExplicitZero(t *testing.T) {
	const frontPort = 49995
	start := freeBase(t, 22000, 6)
	a, _ := globalPortAllocTestApp(t, start, frontPort)

	// 用户打开过设置、把端口设成 0（关闭）并保存
	s := a.Settings()
	s.GlobalNodePort = 0
	s.GlobalNodePortExplicit = true
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	if got := a.Settings(); !got.GlobalNodePortExplicit || got.GlobalNodePort != 0 {
		t.Fatalf("前提不成立：应当已标记为显式 0，实际 %+v", got)
	}

	if port, allocated, err := a.EnsureGlobalNodePort("a"); err != nil || allocated {
		t.Fatalf("用户显式设成 0 之后不该再自动分配：allocated=%v port=%d err=%v", allocated, port, err)
	}
	if got := a.Settings().GlobalNodePort; got != 0 {
		t.Fatalf("端口应当保持 0，实际 %d", got)
	}
}

// TestExplicitZeroSurvivesRestart 显式设成 0 这件事必须能扛过一次重启。
//
// 【为什么单独一条】"显式 0"与"从没设过"在内存里都是 0，只能靠配置文件里
// 那个键在不在区分（见 config.Settings.GlobalNodePortExplicit）。
// 只测内存里的字段是测不到这条的 —— 必须真的落盘、再真的载入一次。
func TestExplicitZeroSurvivesRestart(t *testing.T) {
	const frontPort = 49994
	start := freeBase(t, 22200, 6)
	a, _ := globalPortAllocTestApp(t, start, frontPort)
	path := a.ConfigPath()

	// 先自动分配一次（模拟"首次设置全局节点"），确认这一位确实会落盘
	if _, allocated, err := a.EnsureGlobalNodePort("a"); err != nil || !allocated {
		t.Fatalf("首次设置应当分配：allocated=%v err=%v", allocated, err)
	}
	// 再按用户的意思改成 0（关闭）
	s := a.Settings()
	s.GlobalNodeID = "a"
	s.GlobalNodePort = 0
	s.GlobalNodePortExplicit = true
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}

	// 重启：重新载入同一份配置
	b, err := New(path)
	if err != nil {
		t.Fatalf("重新载入配置失败：%v", err)
	}
	t.Cleanup(b.Close)
	got := b.Settings()
	if !got.GlobalNodePortExplicit {
		t.Fatal("重启之后丢了「用户显式设过」这个事实 —— 那个被关掉的端口会在下次设置全局节点时自己长回来")
	}
	if got.GlobalNodePort != 0 {
		t.Fatalf("重启之后端口应当是 0，实际 %d", got.GlobalNodePort)
	}
	if port, allocated, err := b.EnsureGlobalNodePort("b"); err != nil || allocated {
		t.Fatalf("重启之后仍然不该自动分配：allocated=%v port=%d err=%v", allocated, port, err)
	}
}

// TestNeedsGlobalNodePortAlloc 把四条判据一次性钉死（纯函数，不起任何监听器）。
func TestNeedsGlobalNodePortAlloc(t *testing.T) {
	cases := []struct {
		name string
		s    config.Settings
		id   string
		want bool
	}{
		{"从没设过 + 首次设置 → 分配", config.Settings{GlobalNodeID: ""}, "a", true},
		{"端口已有值 → 不动", config.Settings{GlobalNodeID: "", GlobalNodePort: 10820}, "a", false},
		{"已有值且本来就是它 → 不动", config.Settings{GlobalNodeID: "a", GlobalNodePort: 10820}, "a", false},
		{"显式设过 0 → 不分配", config.Settings{GlobalNodeID: "", GlobalNodePortExplicit: true}, "a", false},
		{"换节点但已经有端口 → 不动", config.Settings{GlobalNodeID: "a", GlobalNodePort: 10820, GlobalNodePortExplicit: true}, "b", false},
		{"传空串（取消）→ 不分配", config.Settings{GlobalNodeID: "a"}, "", false},
		{"同一个节点重复设置 → 不分配", config.Settings{GlobalNodeID: "a"}, "a", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := needsGlobalNodePortAlloc(c.s, c.id); got != c.want {
				t.Fatalf("needsGlobalNodePortAlloc = %v，期望 %v", got, c.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// 五、状态机本身（纯函数那一半）
// ---------------------------------------------------------------------------

// TestResolveGlobalPortSpec 把"该不该监听、监听哪儿"的判据钉死。
//
// 【为什么要单独测纯函数】这段规则会在七八个调用点被反复问到；
// 直接测它，就不必为了验证每条分支都去起一个真监听器。
func TestResolveGlobalPortSpec(t *testing.T) {
	node := config.Node{ID: "gn", Name: "全局"}
	lookupHit := func(id string) (config.Node, bool) {
		if id == "gn" {
			return node, true
		}
		return config.Node{}, false
	}

	cases := []struct {
		name         string
		s            config.Settings
		wantEnabled  bool
		wantLookupOK bool
		wantNodeID   string
		wantPort     int
		wantHost     string
	}{
		{
			name:     "端口为 0：关闭，连节点都不查",
			s:        config.Settings{GlobalNodeID: "gn", GlobalNodePort: 0},
			wantPort: 0,
		},
		{
			name:     "端口为负：按 0 处理（负数由 Validate 报出来）",
			s:        config.Settings{GlobalNodeID: "gn", GlobalNodePort: -1},
			wantPort: 0,
		}, {
			name:         "端口 > 0 且有全局节点：监听回环",
			s:            config.Settings{GlobalNodeID: "gn", GlobalNodePort: 10820},
			wantEnabled:  true,
			wantLookupOK: true,
			wantNodeID:   "gn",
			wantPort:     10820,
			wantHost:     "127.0.0.1",
		},
		{
			name:         "允许局域网：监听地址跟着变（与节点端口同一套规则）",
			s:            config.Settings{GlobalNodeID: "gn", GlobalNodePort: 10820, AllowLan: true},
			wantEnabled:  true,
			wantLookupOK: true,
			wantNodeID:   "gn",
			wantPort:     10820,
			wantHost:     "0.0.0.0",
		},
		{
			name:         "端口 > 0 但没设全局节点：开着、但查不到节点",
			s:            config.Settings{GlobalNodeID: "", GlobalNodePort: 10820},
			wantEnabled:  true,
			wantLookupOK: false,
			wantPort:     10820,
			wantHost:     "127.0.0.1",
		},
		{
			name:         "端口 > 0 但全局节点已被删掉：同样是查不到",
			s:            config.Settings{GlobalNodeID: "gone", GlobalNodePort: 10820},
			wantEnabled:  true,
			wantLookupOK: false,
			wantNodeID:   "gone",
			wantPort:     10820,
			wantHost:     "127.0.0.1",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := resolveGlobalPortSpec(c.s, lookupHit)
			if got.Enabled != c.wantEnabled {
				t.Fatalf("Enabled 应为 %v，实际 %v", c.wantEnabled, got.Enabled)
			}
			if got.LookupOK != c.wantLookupOK {
				t.Fatalf("LookupOK 应为 %v，实际 %v", c.wantLookupOK, got.LookupOK)
			}
			if got.NodeID != c.wantNodeID {
				t.Fatalf("NodeID 应为 %q，实际 %q", c.wantNodeID, got.NodeID)
			}
			if got.Port != c.wantPort {
				t.Fatalf("Port 应为 %d，实际 %d", c.wantPort, got.Port)
			}
			if got.Host != c.wantHost {
				t.Fatalf("Host 应为 %q，实际 %q", c.wantHost, got.Host)
			}
		})
	}
}

// TestReconcileIsIdempotent 重复对齐不做无用功（不会把已经在跑的监听器换掉）。
//
// 【为什么要这条】每个调用点都调一次对齐；若它每次都重建监听器，
// "保存一次设置"就会把正在用的连接全部打断。
func TestReconcileIsIdempotent(t *testing.T) {
	upAddr, _ := fakeSocks5Upstream(t, nil)
	gp := freeBase(t, 18300, 1)
	a, _ := globalPortTestApp(t, upAddr, false, gp)
	waitGlobalPortRunning(t, a, gp)

	a.mu.RLock()
	first := a.globalPort.srv
	a.mu.RUnlock()
	if first == nil {
		t.Fatal("应当已经有一个监听器")
	}
	for i := 0; i < 3; i++ {
		a.reconcileGlobalNodePort()
	}
	a.mu.RLock()
	second := a.globalPort.srv
	a.mu.RUnlock()
	if first != second {
		t.Fatal("目标状态没变时不该重建监听器（会打断正在用的连接）")
	}
	if !second.Running() {
		t.Fatal("监听器应当还在跑")
	}
}

// ---------------------------------------------------------------------------
// 六、今日流量归属
// ---------------------------------------------------------------------------

// TestGlobalNodePortCountsTrafficToGlobalNode 从全局端口走的流量算到全局节点头上。
//
// 【为什么要单独测】这条口是一条独立链路，它的计数不在 a.servers 里 ——
// 如果统计那条循环只遍历 a.servers，这个口的流量就会凭空消失，
// 界面上"今日流量"永远不动。
func TestGlobalNodePortCountsTrafficToGlobalNode(t *testing.T) {
	upAddr, _ := fakeSocks5Upstream(t, nil)
	gp := freeBase(t, 18400, 1)
	a, _ := globalPortTestApp(t, upAddr, false, gp)
	got := waitGlobalPortRunning(t, a, gp)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := proxy.DialSOCKS5(ctx, got.addr, "example.com:80", 5*time.Second)
	if err != nil {
		t.Fatalf("拨号失败：%v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, len(fakeUpstreamGreeting))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("读不到上游握手语：%v", err)
	}
	_ = conn.Close()

	// 等一次每秒采样，把增量折进"今日统计"
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		n, _ := a.GetNode("gn")
		if n.DownBytes > 0 {
			return // 拿到了：下行至少记下了那句握手语
		}
		time.Sleep(50 * time.Millisecond)
	}
	n, _ := a.GetNode("gn")
	t.Fatalf("从全局端口走的流量没有记到全局节点头上：%+v", n)
}

// TestGlobalNodePortClosedWithApp 程序退出时这个口要干净退出。
func TestGlobalNodePortClosedWithApp(t *testing.T) {
	upAddr, _ := fakeSocks5Upstream(t, nil)
	gp := freeBase(t, 18500, 1)
	a, _ := globalPortTestApp(t, upAddr, false, gp)
	waitGlobalPortRunning(t, a, gp)

	a.mu.RLock()
	srv := a.globalPort.srv
	a.mu.RUnlock()
	if srv == nil {
		t.Fatal("前提不成立：应当已经有一个监听器")
	}

	a.Close()

	// 主判据：那个监听器对象确实停了、状态也清了（这是"我们有没有关掉"的答案）。
	if srv.Running() {
		t.Fatal("Close 之后监听器还在跑")
	}
	if st := a.GlobalNodePortStatus(); st.Running {
		t.Fatalf("退出之后不该还在监听：%+v", st)
	}
	if state := func() globalPortState { a.mu.RLock(); defer a.mu.RUnlock(); return *a.globalPort }(); state.srv != nil {
		t.Fatalf("退出之后状态里不该还留着服务：%+v", state)
	}
	// 副判据：端口真的还回去了。留一点点余量给操作系统的收尾
	// （监听套接字刚关时，内核可能还在处理它的收件箱）。
	time.Sleep(200 * time.Millisecond)
	waitGlobalPortStopped(t, gp)
}
