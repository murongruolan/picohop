package proxy

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

// Auth 是我们自己的 mixed 端口上的可选鉴权。
// 默认监听 127.0.0.1 且不鉴权，保持"省事"。
type Auth struct {
	Username string
	Password string
}

// Handler 负责一条"链路"的全部协议处理：
// 客户端协议（SOCKS5 或 HTTP）→ 前置代理 → 住宅上游 → 目标。
type Handler struct {
	Name     string
	Front    Front
	Upstream Upstream
	Listen   *Auth

	// Router 是**可选**的规则钩子，只有「分流端口」上的监听器会给它赋值。
	//
	// 【nil = 行为与没有这个功能时逐字节一致（硬要求）】节点端口与全局节点端口
	// 上它是 nil，于是所有拨号都走上面的 Upstream + Front，一个分支都不多走。
	// 为什么必须在拨号时求值、为什么直连要走显式出口，见 router.go 顶部。
	Router Router

	Idle     time.Duration
	AllowUDP bool
	Stats    *Stats
	Logf     func(format string, args ...any)

	// ExemptLoopback 为真时，来自回环（127.0.0.1/::1）的连接跳过账密校验。
	//
	// 【为什么要这个开关】Windows 系统代理写在注册表里，只有 host:port，
	// **没有地方放账号密码**：节点一旦配了本地端口鉴权，本机系统代理立刻不可用，
	// 而且不是"用户忘了填"，是根本填不了。这个开关就是给这种场景的出口，
	// 由用户在界面显式打开（默认关）。
	//
	// 【只影响回环】判断在每条连接上做（isLoopbackConn），非回环来源永远照旧校验。
	ExemptLoopback bool

	closeOnce sync.Once
	done      chan struct{}
}

func (h *Handler) logf(format string, args ...any) {
	if h.Logf != nil {
		h.Logf("[%s] "+format, append([]any{h.Name}, args...)...)
	}
}

func (h *Handler) fail(format string, args ...any) {
	h.Stats.Errors.Add(1)
	h.logf("失败: "+format, args...)
}

// exitFor 求出这条连接该走哪条出口（"出口"= Upstream + 它的第一跳 Front）。
//
// 【为什么收成一个函数，而不是在三个拨号点各写一遍】SOCKS5 CONNECT、
// HTTP CONNECT、HTTP 转发三条路都必须问**同一条规则**、用**同一个兜底**；
// 三份重复的判据迟早会漂移（例如某一条忘了问规则，那条路就永远走默认出口）。
//
// 【Router 为 nil 时做什么】原样返回 h.Upstream / h.Front —— 与没有这个功能
// 时完全一样。这是"显式端口 > 规则"的落点：节点端口上根本没有规则可言。
//
// 【为什么出错不兜底直连】规则指向的节点不存在时，正确的做法是让这条连接
// **失败**并说清原因。退回直连会让流量从本机 IP 出去，而用户明明配了节点 ——
// 那是本项目最不能接受的失败方式。
func (h *Handler) exitFor(ctx context.Context, target string) (Upstream, Front, error) {
	if h.Router == nil {
		return h.Upstream, h.Front, nil
	}
	d, err := h.Router.Route(ctx, target)
	if err != nil {
		return nil, nil, err
	}
	up, front := d.Upstream, d.Front
	if d.Direct || up == nil {
		// 显式直连：出口与第一跳都换成直连，**连前置都不经**。
		up, front = newDirectUpstream(), NewFront(config.Front{Type: config.FrontTypeDirect})
	}
	// 【为什么 Front 为空要兜回 h.Front】正常的路由实现一定会给出前置；
	// 这里只是防止"路由器返回了出口却忘了前置"导致 dial 时对 nil 接口调方法
	// 而 panic（那会让整条连接路径崩掉，而不是这条连接失败）。
	if front == nil {
		front = h.Front
	}
	if up == nil {
		return nil, nil, fmt.Errorf("规则选出的出口不可用（目标 %s）", target)
	}
	return up, front, nil
}

// bufConn 把已经预读了字节的 bufio.Reader 与底层连接缝在一起。
type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// WriteTo 保留 TCP 的 splice/sendfile 优化：先把缓冲区排空，再交还给底层 TCPConn。
func (c *bufConn) WriteTo(w io.Writer) (int64, error) {
	n, err := io.Copy(w, c.r)
	if err != nil {
		return n, err
	}
	if wt, ok := c.Conn.(io.WriterTo); ok {
		m, err2 := wt.WriteTo(w)
		return n + m, err2
	}
	m, err2 := io.Copy(w, c.Conn)
	return n + m, err2
}

// ServeClient 处理一条已建立的客户端连接。
// 通过首字节判断客户端说的是 SOCKS5（0x05）还是 HTTP（ASCII 文本）。
func (h *Handler) ServeClient(client net.Conn) {
	defer client.Close()

	br := bufio.NewReaderSize(client, 16*1024)
	first, err := br.Peek(1)
	if err != nil {
		return
	}
	if first[0] == socks5Version {
		h.serveSOCKS5(client, br)
		return
	}
	h.serveHTTP(client, br)
}

// hasSocksMethod 判断客户端的 greeting 方法列表里有没有某一种。
func hasSocksMethod(methods []byte, want byte) bool {
	for _, m := range methods {
		if m == want {
			return true
		}
	}
	return false
}

// isLoopbackConn 判断这条**已建立的连接**是不是来自本机回环。
//
// 【为什么按 RemoteAddr 判，而不是按监听地址】"监听在 0.0.0.0"不等于"这条连接
// 来自局域网"：同一次监听既服务本机软件/系统代理，也服务局域网设备。免密必须
// 落在"来源"上，落错到"监听地址"上就等于整个局域网免密。
//
// 【为什么用 netip 而不是 net.IP.IsLoopback】net.IP 的 16 字节表示有 v4-in-v6
// 两种写法（::ffff:127.0.0.1），而 netip.Addr.IsLoopback 对 127.0.0.0/8 与 ::1
// 的判定是明确的；解析失败一律按"不是回环"处理（fail-closed）。
func isLoopbackConn(c net.Conn) bool {
	if c == nil {
		return false
	}
	ra := c.RemoteAddr()
	if ra == nil {
		return false
	}
	host, _, err := net.SplitHostPort(ra.String())
	if err != nil {
		host = ra.String()
	}
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return false
	}
	return addr.IsLoopback()
}

// ------------------------------------------------------------------
// SOCKS5 服务端
// ------------------------------------------------------------------
func (h *Handler) serveSOCKS5(client net.Conn, br *bufio.Reader) {
	// --- 方法协商 ---
	head := make([]byte, 2)
	if _, err := io.ReadFull(br, head); err != nil || head[0] != socks5Version {
		h.fail("SOCKS5 握手首包异常")
		return
	}
	nMethods := int(head[1])
	if nMethods == 0 {
		h.fail("SOCKS5 greeting 未给出可用方法")
		return
	}
	methods := make([]byte, nMethods)
	if _, err := io.ReadFull(br, methods); err != nil {
		h.fail("SOCKS5 方法列表读取失败: %v", err)
		return
	}

	want := byte(authNone)
	switch {
	case h.Listen == nil:
		// 没配账密：无论开关如何都是 NoAuth（行为与改动前一致）。
		want = authNone
	case h.ExemptLoopback && isLoopbackConn(client):
		// 【本机免密，但不能误伤已经填了账密的客户端】
		// 常见客户端（curl、浏览器扩展、系统代理）在 greeting 里会同时发 0x00 与 0x02；
		// 只认 0x00 的那部分客户端本来就能连；只发 0x02 的老客户端仍然按它自己选的走
		// RFC1929 校验 —— 它既然带了账密，就继续校，不会因为"本机免密"反而连不上。
		switch {
		case hasSocksMethod(methods, authNone):
			want = authNone
		case hasSocksMethod(methods, authUserPass):
			want = authUserPass
		default:
			// 两个都没有：保持 authNone，下面 supported 判定会回 0xFF。
			want = authNone
		}
	default:
		want = authUserPass
	}
	supported := false
	for _, m := range methods {
		if m == want {
			supported = true
			break
		}
	}
	if !supported {
		_, _ = client.Write([]byte{socks5Version, authNoAcceptable})
		h.fail("客户端不支持我们要求的 SOCKS5 认证方式 0x%02x", want)
		return
	}
	if _, err := client.Write([]byte{socks5Version, want}); err != nil {
		return
	}

	// --- 用户名密码认证（RFC 1929）---
	if want == authUserPass {
		ok := func() bool {
			hdr := make([]byte, 2)
			if _, err := io.ReadFull(br, hdr); err != nil {
				return false
			}
			u := make([]byte, hdr[1])
			if _, err := io.ReadFull(br, u); err != nil {
				return false
			}
			plen := make([]byte, 1)
			if _, err := io.ReadFull(br, plen); err != nil {
				return false
			}
			p := make([]byte, plen[0])
			if _, err := io.ReadFull(br, p); err != nil {
				return false
			}
			okUser := constantTimeEq(string(u), h.Listen.Username)
			okPass := constantTimeEq(string(p), h.Listen.Password)
			if okUser && okPass {
				_, _ = client.Write([]byte{0x01, 0x00})
				return true
			}
			_, _ = client.Write([]byte{0x01, 0x01})
			return false
		}()
		if !ok {
			h.fail("客户端鉴权失败")
			return
		}
	}

	// --- 请求 ---
	// 请求头共 3 字节：VER CMD RSV；ATYP+ADDR+PORT 交给 readSocks5Addr。
	reqHead := make([]byte, 3)
	if _, err := io.ReadFull(br, reqHead); err != nil || reqHead[0] != socks5Version {
		h.fail("SOCKS5 请求头异常")
		return
	}
	cmd := reqHead[1]
	targetHost, targetPort, err := readSocks5Addr(br)
	if err != nil {
		writeSocksReply(client, repAddressNotSupported)
		h.fail("SOCKS5 请求地址解析失败: %v", err)
		return
	}

	switch cmd {
	case cmdConnect:
		h.socksConnect(client, br, targetHost, targetPort)
	case cmdUDPAssociate:
		h.socksUDPAssociate(client, br)
	default:
		writeSocksReply(client, repCommandNotSupported)
		h.fail("SOCKS5 不支持的命令 0x%02x", cmd)
	}
}

func (h *Handler) socksConnect(client net.Conn, br *bufio.Reader, host string, port int) {
	target := net.JoinHostPort(host, strconv.Itoa(port))
	// 【规则在**这里**求值，不在 Accept 时】域名要读完 SOCKS5 请求头才知道，
	// 所以问规则的时刻就是"马上要拨号"的这一刻。见 router.go 顶部。
	ctx, cancel := context.WithTimeout(context.Background(), h.Upstream.DialTimeout())
	defer cancel()

	dialUp, dialFront, err := h.exitFor(ctx, target)
	if err != nil {
		writeSocksReply(client, repHostUnreachable)
		h.fail("规则选出口失败（目标 %s）: %v", target, err)
		return
	}

	remote, err := dialUp.Dial(ctx, dialFront, target)
	if err != nil {
		writeSocksReply(client, repHostUnreachable)
		h.fail("建立到 %s 的链路失败: %v", target, err)
		return
	}
	if err := writeSocksReply(client, repSuccess); err != nil {
		remote.Close()
		return
	}
	// 已停写：这是"每条连接一行"的调试信息，实测占日志总量的 43%；连接信息看底部「连接」面板
	counter, finish := h.trackConn("socks5", target, client, client, remote)
	up, down := Relay(&bufConn{Conn: client, r: br}, remote, h.Stats, h.Idle, counter)
	finish(up, down, nil)
}

// maxUDPSessions 是**进程内**同时存活的 UDP ASSOCIATE 会话数上限。
//
// 【为什么必须有上界】每个 UDP ASSOCIATE 会话都要额外占：1 个本地 UDP 中继口、
// 1 条上游 UDP 通道（socks5 出口是"TCP 控制连接 + UDP socket"两条）、外加 3 个常驻
// goroutine —— 而这条路径原来**一个上界都没有**：客户端（或一段脚本）可以反复
// UDP ASSOCIATE 之后把控制连接挂着不放，几秒内就能把进程的句柄/内存吃光，
// 之后连 TCP 代理都建不起来。所以这里按进程封顶，超了**直接拒绝**（fail-closed），
// 而不是"先接下来再说"。
//
// 【为什么是常量而不是设置项】上界只是为了兜住失控的客户端：256 个会话
// （≈ 800 个句柄）远超单机代理的正常用量。真要调，改这一处即可，
// 不必让用户多背一个旋钮。
const maxUDPSessions = 256

// udpSessionCount 是当前存活的 UDP 会话数（进程级，所有节点共用）。
var udpSessionCount atomic.Int64

// acquireUDPSession 认领一个 UDP 会话名额；超出上限返回 false 且不占名额。
func acquireUDPSession() bool {
	if udpSessionCount.Add(1) > maxUDPSessions {
		udpSessionCount.Add(-1)
		return false
	}
	return true
}

// releaseUDPSession 归还名额，必须与成功的 acquireUDPSession 一一配对。
func releaseUDPSession() { udpSessionCount.Add(-1) }

// exitForUDP 求出这条 UDP 会话该用哪条出口 + 第一跳。
//
// 与 exitFor 的分工：UDP ASSOCIATE 的请求里**没有目标域名**（目标在之后每个
// 数据报的头部里，一条会话可以发往任意目标），所以这里只能问一次"这个监听器
// 整体走谁"：
//
//	Router == nil（节点端口 / 全局节点端口）→ 原来的 h.Upstream + h.Front，一字不改；
//	规则入口                                → 第一期的语义是**不做 UDP 分流**：
//	                                          一律用默认动作那条出口（默认动作是
//	                                          直连时就是直连）。理由见下面注释。
//
// 【为什么第一期不做 UDP 域名分流，而不是"顺手按第一个数据报分流"】
// 一条 SOCKS5 UDP 会话是**一个**上游通道，而它的目标可以是任意多个域名；
// 按第一个数据报选定出口意味着后续去别的域名也走同一个出口 —— 那不是分流，
// 是一个更难解释的行为。真要做，得让每条会话按目标拆成多个上游通道，
// 那属于下一期（连同 DNS 分流一起）。
//
// 【为什么默认动作是节点时这里要报错，而不是"那就退回节点自己的出口"】
// 规则入口没有"自己的节点"这种东西 —— 它的出口完全由规则表决定。
// 用一个没说清的出口转发 UDP 等于悄悄改变了用户的意图，所以直接拒绝
// （writeSocksReply 会回 repCommandNotSupported），并在日志里说明。
func (h *Handler) exitForUDP(ctx context.Context) (Upstream, Front, error) {
	if h.Router == nil {
		return h.Upstream, h.Front, nil
	}
	d, err := h.Router.Route(ctx, "")
	if err != nil {
		return nil, nil, err
	}
	if !d.Direct {
		return nil, nil, fmt.Errorf("规则入口暂不支持 UDP（默认动作不是直连；UDP 域名分流见下一期）")
	}
	return newDirectUpstream(), NewFront(config.Front{Type: config.FrontTypeDirect}), nil
}

func (h *Handler) socksUDPAssociate(tcp net.Conn, br *bufio.Reader) {
	// 先看"这个监听器整体走谁"，再判它支不支持 UDP：第二条判据依赖第一条的结果
	// （节点出口与直连出口的 SupportsUDP 不一样）。
	udpUp, udpFront, uerr := func() (Upstream, Front, error) {
		ctx, cancel := context.WithTimeout(context.Background(), h.Upstream.DialTimeout())
		defer cancel()
		return h.exitForUDP(ctx)
	}()
	if uerr != nil {
		writeSocksReply(tcp, repCommandNotSupported)
		h.fail("该链路不支持 UDP 转发：%v", uerr)
		return
	}
	if !h.AllowUDP || !udpUp.SupportsUDP() {
		writeSocksReply(tcp, repCommandNotSupported)
		h.fail("该链路不支持 UDP 转发")
		return
	}

	// 先占名额再动手：名额不够时连本地 UDP 口都不申请、上游也不拨号，直接拒绝。
	if !acquireUDPSession() {
		writeSocksReply(tcp, repGeneralFailure)
		h.fail("UDP 会话数已达上限 %d，拒绝新的 UDP ASSOCIATE", maxUDPSessions)
		return
	}
	defer releaseUDPSession()

	// 在客户端来源 IP 上开一个 UDP 中继口，端口由系统分配。
	clientIP := hostOf(tcp.RemoteAddr())
	var bindIP net.IP
	if ip := net.ParseIP(clientIP); ip != nil {
		bindIP = ip
	}
	pc, err := net.ListenUDP("udp", &net.UDPAddr{IP: bindIP, Port: 0})
	if err != nil {
		writeSocksReply(tcp, repGeneralFailure)
		h.fail("UDP 中继端口申请失败: %v", err)
		return
	}
	defer pc.Close()

	ctx, cancel := context.WithTimeout(context.Background(), h.Upstream.DialTimeout())
	up, err := udpUp.DialUDP(ctx, udpFront)
	cancel()
	if err != nil {
		writeSocksReply(tcp, repGeneralFailure)
		h.fail("上游 UDP 通道建立失败: %v", err)
		return
	}
	defer up.Close()

	relayIP := pc.LocalAddr().(*net.UDPAddr).IP
	if relayIP == nil || relayIP.IsUnspecified() {
		relayIP = net.ParseIP(hostOf(tcp.LocalAddr()))
	}
	relayAddr := describeAddrUDP(relayIP.String(), pc.LocalAddr().(*net.UDPAddr).Port)
	if err := writeSocksUDPReply(tcp, relayIP.String(), pc.LocalAddr().(*net.UDPAddr).Port); err != nil {
		return
	}
	h.logf("UDP ASSOCIATE 已建立，中继 %s", relayAddr)

	// 登记进"活动连接表"，并在会话结束时补一条 close 事件。
	//
	// 【原来错在哪】这里曾经是手工发一条 open 事件（ID 还是自己 new 出来的）：
	// 既没有登记 closers，会话结束时也没有 close 事件。后果有两层：
	//  1. 界面上那一行永远是 active —— 控制连接早断了、UDP 口也关了，连接表里
	//     却一直挂着一条幽灵记录，越攒越多；
	//  2. 「关闭全部」只能遍历 activeConns，而这个 ID 从来没进过那张表，
	//     所以按钮既关不掉这条会话、也清不掉那行幽灵记录。
	// 现在统一交给 trackConn 登记：tcp 控制连接 / 本地中继口 / 上游 UDP 通道都是
	// 这条会话的参与者（任一被关都会把会话带走），结束时 finish 上报 close。
	//
	// 【为什么现在可以登记字节数】当初"不登记"的理由是 UDP 没有 Relay 那样的
	// 双向字节统计，登记进去会显示假的上下行。那个理由现在不成立：下面两个中继
	// 循环按数据报 payload 长度累加 ConnCounter，界面看到的是真实字节数。
	// 别再改回"只发 open、不登记"。
	counter, finish := h.trackConn("udp", relayAddr, tcp, tcp, pc, up)
	defer func() { finish(counter.Up(), counter.Down(), nil) }()

	done := make(chan struct{})
	var closeOnce sync.Once
	shutdown := func() { closeOnce.Do(func() { close(done) }) }

	// lastAct 是"最近一次真正转发出去 / 收回来的数据报"的时间（Unix 毫秒），
	// 空闲回收用它判断。刻意按"成功转发的数据报"算，而不是"收到过任何字节"：
	// 一直灌垃圾包的客户端不该被算成活跃。
	var lastAct atomic.Int64
	lastAct.Store(time.Now().UnixMilli())

	// TCP 控制连接断开 => 结束整个 UDP 会话
	go func() {
		_, _ = io.Copy(io.Discard, &bufConn{Conn: tcp, r: br})
		shutdown()
	}()

	// 空闲回收：控制连接一直挂着不动的会话（客户端崩了 / NAT 映射没了 / 脚本忘了关）
	// 原来会永远占着本地 UDP 口和上游通道。这里按 TCP 中继**同一套**「空闲自动断开」
	// 设置（h.Idle，来源是 Settings.IdleTimeoutSec）回收 —— 用户只需要理解一个旋钮，
	// 也不必为 UDP 再发明一套默认值。h.Idle <= 0 表示不设空闲超时，与 Relay 一致。
	if h.Idle > 0 {
		go func() {
			// 检查间隔取阈值的 1/4（下限 100ms）：既不会在超时后拖很久才发现，
			// 也不至于为一条几乎不动的会话每秒醒来几十次。
			interval := h.Idle / 4
			if interval < 100*time.Millisecond {
				interval = 100 * time.Millisecond
			}
			tick := time.NewTicker(interval)
			defer tick.Stop()
			for {
				select {
				case <-done:
					return
				case <-tick.C:
					idleFor := time.Duration(time.Now().UnixMilli()-lastAct.Load()) * time.Millisecond
					if idleFor >= h.Idle {
						h.logf("UDP 会话空闲 %v 无数据报（阈值 %v），自动回收",
							idleFor.Round(time.Millisecond), h.Idle)
						shutdown()
						return
					}
				}
			}
		}()
	}

	// clientUDP 是"回程往哪儿写"：SOCKS5 UDP ASSOCIATE 靠客户端的**第一份**数据报
	// 确定客户端是从哪个地址发来的，之后所有回包都写回那里。写入方是下面
	// 「客户端 -> 上游」的 goroutine，读取方是「上游 -> 客户端」的 goroutine。
	//
	// 【为什么必须是 atomic.Pointer，而不是裸变量 + sync.Once】sync.Once 只在**调用过
	// Do 的** goroutine 之间建立先后关系（它保证的是"只执行一次"，不是"对谁都可见"）。
	// 读取方从来没调用过 Do，于是这一读一写之间**没有任何 happens-before 边**：
	// 这既是 data race（Go 内存模型下属 UB），也让读取方可以一直读到 nil、或者拿到一个
	// 还没被完整发布的地址对象 —— 回程包会被静静丢掉，界面上表现为"客户端发得出去、
	// 永远收不到回包"，而且只在弱内存序机器或激进优化下才现形。
	// （-race 抓得到：WARNING: DATA RACE，读在「上游 -> 客户端」的循环里，
	// 写侧原来在 sync.Once 里；连它指向的 IP/Port 字段一起报。）
	// 改成 atomic.Pointer 后，Load 与 CompareAndSwap 之间自带 happens-before：
	// 要么读到 nil（客户端还没发过数据报，此时丢掉回包本来就是对的），
	// 要么读到一个**完整发布**的地址。
	//
	// 【为什么写侧用 CompareAndSwap(nil, ...) 而不是 Store】要保持旧实现"只认第一份
	// 数据报"的语义：换成 Store 就成了"最后一份说了算"，任何能往本地中继口发包的人
	// 都能把这条会话的回程劫走。别改回去。
	var clientUDP atomic.Pointer[net.UDPAddr]

	// 客户端 -> 上游
	go func() {
		buf := make([]byte, 64*1024+512)
		for {
			select {
			case <-done:
				return
			default:
			}
			_ = pc.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
			n, from, err := pc.ReadFromUDP(buf)
			if err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					continue
				}
				shutdown()
				return
			}
			// 只认第一份：CAS 失败说明回程地址已经定过了（见上面 clientUDP 的注释）。
			clientUDP.CompareAndSwap(nil, from)
			dh, dp, payload, perr := parseUDPHeader(buf[:n])
			if perr != nil {
				continue
			}
			if err := up.SendToUDP(payload, dh, dp); err != nil {
				select {
				case <-done:
					return
				default:
				}
			} else {
				// 只记**真正转发出去**的 payload 字节（不含 SOCKS5 UDP 头），
				// 界面上的"上传"才是诚实的。
				counter.AddUp(int64(len(payload)))
				lastAct.Store(time.Now().UnixMilli())
			}
		}
	}()

	// 上游 -> 客户端
	go func() {
		buf := make([]byte, 64*1024)
		for {
			n, sh, sp, err := up.ReceiveFromUDP(done, buf)
			if err != nil {
				shutdown()
				return
			}
			// 原子读：与写入方之间的 happens-before 由原子操作本身建立
			// （见上面 clientUDP 的注释，别再改回裸变量）。
			dst := clientUDP.Load()
			if dst == nil {
				continue // 还没收到过客户端数据报，无法确定回程地址
			}
			frame, ferr := appendUDPHeader(make([]byte, 0, n+300), sh, sp, buf[:n])
			if ferr != nil {
				continue
			}
			if _, werr := pc.WriteToUDP(frame, dst); werr == nil {
				// 与上行对称：只记真正写回客户端的 payload 字节。
				counter.AddDown(int64(n))
				lastAct.Store(time.Now().UnixMilli())
			}
		}
	}()

	<-done
	h.logf("UDP 会话结束")
}

func writeSocksReply(w io.Writer, code byte) error {
	// BND.ADDR/BND.PORT 用 0.0.0.0:0 占位（客户端只关心 code）。
	_, err := w.Write([]byte{socks5Version, code, 0x00, atypIPv4, 0, 0, 0, 0, 0, 0})
	return err
}

func writeSocksUDPReply(w io.Writer, host string, port int) error {
	buf := []byte{socks5Version, repSuccess, 0x00}
	buf, err := appendSocks5Addr(buf, host, port)
	if err != nil {
		return err
	}
	_, err = w.Write(buf)
	return err
}

// ------------------------------------------------------------------
// HTTP 代理服务端
// ------------------------------------------------------------------

func (h *Handler) serveHTTP(client net.Conn, br *bufio.Reader) {
	head, err := readHTTPHead(br)
	if err != nil {
		h.fail("HTTP 请求头解析失败: %v", err)
		return
	}
	if h.Listen != nil {
		if h.ExemptLoopback && isLoopbackConn(client) {
			// 【回环免密放行，但先把凭据头剥掉】免密意味着这条连接没有被验证过，
			// 它带来的 Proxy-Authorization 可能是任意伪造值；原样转发给上游就是
			// 把本机可能存在的凭据/伪造串漏出去。httpForward 的逐跳清理里本来就
			// 会丢这个头，这里显式再删一次，是为了让"免密"这条路径独立成立，
			// 不依赖下游另一个函数有没有记得清。
			head.Del("Proxy-Authorization")
		} else if !h.checkProxyAuth(head) {
			h.fail("HTTP 客户端鉴权失败")
			writeHTTPStatus(client, 407, "Proxy Authentication Required")
			return
		}
	}

	if strings.EqualFold(head.method, "CONNECT") {
		h.httpConnect(client, br, head)
		return
	}
	h.httpForward(client, br, head)
}

func (h *Handler) checkProxyAuth(head *httpHead) bool {
	raw := head.Get("Proxy-Authorization")
	const prefix = "Basic "
	if len(raw) <= len(prefix) || !strings.EqualFold(raw[:len(prefix)], prefix) {
		return false
	}
	dec, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw[len(prefix):]))
	if err != nil {
		return false
	}
	user, pass, _ := strings.Cut(string(dec), ":")
	return constantTimeEq(user, h.Listen.Username) && constantTimeEq(pass, h.Listen.Password)
}

func (h *Handler) httpConnect(client net.Conn, br *bufio.Reader, head *httpHead) {
	targetHost, targetPort, err := SplitHostPort(head.target, 443)
	if err != nil {
		writeHTTPStatus(client, 400, "Bad Request")
		h.fail("CONNECT 目标地址非法: %q", head.target)
		return
	}
	target := net.JoinHostPort(targetHost, strconv.Itoa(targetPort))

	ctx, cancel := context.WithTimeout(context.Background(), h.Upstream.DialTimeout())
	defer cancel()
	// HTTP CONNECT 的域名在请求行里（head.target），解析完才问规则 —— 与 SOCKS5
	// 那条路是同一个时刻、同一份判据（见 router.go 顶部）。
	dialUp, dialFront, err := h.exitFor(ctx, target)
	if err != nil {
		writeHTTPStatus(client, 502, "Bad Gateway")
		h.fail("规则选出口失败（目标 %s）: %v", target, err)
		return
	}
	remote, err := dialUp.Dial(ctx, dialFront, target)
	if err != nil {
		writeHTTPStatus(client, 502, "Bad Gateway")
		h.fail("建立到 %s 的链路失败: %v", target, err)
		return
	}
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection established\r\nProxy-Agent: PicoHop\r\n\r\n"); err != nil {
		remote.Close()
		return
	}
	// 已停写：同上，逐条刷屏没意义；连接信息看底部「连接」面板
	counter, finish := h.trackConn("http", target, client, client, remote)
	up, down := Relay(&bufConn{Conn: client, r: br}, remote, h.Stats, h.Idle, counter)
	finish(up, down, nil)
}

// httpForwardWriteTimeout 是 httpForward 每次"写回客户端"的兜底写超时。
//
// 【为什么必须是 var 而不是 const】回归测试要复现的场景是"客户端发了请求就再也不读，
// 写回被内核缓冲堵死"，而真等满 60 秒的用例没人会跑 —— 所以留一个测试接缝，
// 让用例把它临时压到几百毫秒（与 idle_test.go 里替换 mihomoFactory 是同一类做法）。
// 生产代码不许改它。
var httpForwardWriteTimeout = writeTimeout

// writeBackToClient 给一次"写回客户端"套上与 Relay 同款的兜底写超时。
//
// 【为什么不直接调 client.Write】SetWriteDeadline 设的是**一次性绝对时刻**，
// 写一次就得重设一次；包一层既不会漏设，也免得把下面那段理由抄两遍。
//
// 【这个坑是什么】httpForward 原来对客户端只写不设任何超时（同文件的 CONNECT 路径走
// Relay，那里每次写之前都会 SetWriteDeadline，这条路径漏了）。客户端只要"发了请求就
// 挂着不读"（脚本连上就睡、下载中途停住、故意不读走人），内核发送缓冲 + 客户端接收
// 缓冲填满后 client.Write 就会**永久阻塞**：写回的 goroutine、已建立的上游连接、
// 以及成对的 socket 句柄全部钉死，反复来几次就能把进程的句柄耗光 —— 而这不是理论
// 风险，任何能连上代理端口的人（AllowLan 打开时包括整个局域网）都能触发。
// 加上超时后，写不动就报错返回，defer 会把上游连接关掉，句柄立刻回收。
func writeBackToClient(c net.Conn, p []byte) error {
	_ = c.SetWriteDeadline(time.Now().Add(httpForwardWriteTimeout))
	_, err := c.Write(p)
	return err
}

// httpForward 处理普通（非隧道）HTTP 代理请求：GET http://host/path HTTP/1.1
//
// 刻意取舍：本路径**每条客户端连接只处理一个请求**，转发时对上游声明 Connection: close。
// 原因是浏览器绝大多数流量都是 HTTPS→CONNECT（已走全双工隧道），
// 明文 HTTP 代理场景对 keep-alive 的收益很小，却会显著增加状态机复杂度与出错面。
//
// 【为什么要和 CONNECT 那条路一样登记连接】这条路径以前从头到尾**没有调过 trackConn**：
// 于是任何明文 HTTP 请求（包括 `text/event-stream` 的 SSE over http、chunked 长响应、
// 大文件 GET）在底部「连接」面板里**完全不存在** —— 不是"数字不动"，而是连一行都没有，
// 而同一时刻走 CONNECT 的流量却看得到。使用者遇到的正是这种"两条路表现不一致"。
// 现在登记点与 CONNECT 完全对齐：解析出目标之后就 trackConn，函数返回时 finish。
// 字节数本来就在下面按块累加（h.Stats.Up/Down），登记进活动表之后界面读的是
// ConnCounter 的实时值，因此传输过程中就能看到它在涨。
func (h *Handler) httpForward(client net.Conn, br *bufio.Reader, head *httpHead) {
	host, port, path, err := parseAbsoluteTarget(head.target, 80)
	if err != nil {
		writeHTTPStatus(client, 400, "Bad Request")
		h.fail("HTTP 目标解析失败: %v", err)
		return
	}
	target := net.JoinHostPort(host, strconv.Itoa(port))

	if head.Has("transfer-encoding") {
		writeHTTPStatus(client, 501, "Not Implemented")
		h.fail("暂不支持 chunked 请求体")
		return
	}

	bodyLen := 0
	if cl := head.Get("content-length"); cl != "" {
		bodyLen, _ = strconv.Atoi(cl)
		if bodyLen < 0 || bodyLen > 32*1024*1024 {
			writeHTTPStatus(client, 413, "Payload Too Large")
			return
		}
	}
	var body []byte
	if bodyLen > 0 {
		body = make([]byte, bodyLen)
		if _, err := io.ReadFull(br, body); err != nil {
			writeHTTPStatus(client, 400, "Bad Request")
			return
		}
	}

	// 组装转发给上游的请求头：删掉逐跳头与代理鉴权头。
	fwd := map[string][]string{}
	for k, v := range head.header {
		switch k {
		case "proxy-authorization", "proxy-connection", "connection", "keep-alive", "upgrade":
			continue
		}
		fwd[k] = append([]string(nil), v...)
	}
	fwd["host"] = []string{net.JoinHostPort(host, strconv.Itoa(port))}
	fwd["connection"] = []string{"close"}
	if bodyLen > 0 {
		fwd["content-length"] = []string{strconv.Itoa(bodyLen)}
	}
	order := []string{"host", "user-agent", "accept", "accept-encoding", "accept-language",
		"cache-control", "pragma", "content-type", "content-length", "cookie", "referer",
		"origin", "connection"}

	// 登记点选在"协议层已经放行、马上要拨上游"这一刻，与 CONNECT 那条路对齐
	// （那边也是在链路建好之后才 trackConn）。放在更早的位置会让 400/413/501
	// 这类**根本不会建立目标连接**的协议层拒绝也留下一条马上变 closed 的记录。
	//
	// 【为什么必须是 defer】这条路径的出口分支很多（上游建链失败、写请求头失败、
	// 读应答失败、写回失败、正常 EOF）。漏掉任何一条，activeConns 里就会永远挂着
	// 一条幽灵记录：界面上那行永远 active、字节永远不动、「关闭全部」也清不掉
	// （close 事件只在 finish 里发）。defer 是唯一"所有路径都覆盖"的写法。
	counter, finish := h.trackConn("http", target, client, client)
	defer func() { finish(counter.Up(), counter.Down(), nil) }()

	ctx, cancel := context.WithTimeout(context.Background(), h.Upstream.DialTimeout())
	defer cancel()
	// 绝对 URI（GET http://host/path）解析出来的域名同样在"要拨号"这一刻问规则。
	dialUp, dialFront, err := h.exitFor(ctx, target)
	if err != nil {
		writeHTTPStatus(client, 502, "Bad Gateway")
		h.fail("规则选出口失败（目标 %s）: %v", target, err)
		return
	}
	remote, err := dialUp.Dial(ctx, dialFront, target)
	if err != nil {
		writeHTTPStatus(client, 502, "Bad Gateway")
		h.fail("建立到 %s 的链路失败: %v", target, err)
		return
	}
	defer remote.Close()

	if err := writeRequestHead(remote, head.method, path, "HTTP/1.1", fwd, order); err != nil {
		writeHTTPStatus(client, 502, "Bad Gateway")
		h.fail("转发请求头失败: %v", err)
		return
	}
	if len(body) > 0 {
		if _, err := remote.Write(body); err != nil {
			writeHTTPStatus(client, 502, "Bad Gateway")
			h.fail("转发请求体失败: %v", err)
			return
		}
		// 请求体只在这里记一次，而且与 Relay 一样"写出去就记"：
		// 写失败时未计入的那部分才是真的没发出去。
		counter.AddUp(int64(len(body)))
		if h.Stats != nil {
			h.Stats.Up.Add(int64(len(body)))
		}
	}

	// 把上游应答原样回给客户端（前端写超时的理由见 writeBackToClient）。
	rbr := bufio.NewReaderSize(remote, 16*1024)
	respHead, err := readHTTPHead(rbr)
	if err != nil {
		h.fail("读取上游应答失败: %v", err)
		return
	}
	if err := writeBackToClient(client, respHead.raw); err != nil {
		return
	}

	if respHead.Get("connection") != "close" && !hasCloseToken(respHead.Get("connection")) {
		// 上游没关连接时，我们主动把剩余字节读到 EOF 后关闭。
		// 用 30s 的整体截止，避免挂死。
		_ = remote.SetReadDeadline(time.Now().Add(30 * time.Second))
	}
	buf := make([]byte, relayBuffers)
	for {
		n, rerr := rbr.Read(buf)
		if n > 0 {
			// 与 Relay 的下行同一口径、同一位置：读出来就记（不等写成功）。
			// 这条路径是 SSE over http 的主路径，chunked 分块会一块一块地
			// 推进这两个计数器，于是「连接」面板与今日流量在传输期间就在涨。
			counter.AddDown(int64(n))
			if h.Stats != nil {
				h.Stats.Down.Add(int64(n))
			}
			if err := writeBackToClient(client, buf[:n]); err != nil {
				return
			}
		}
		if rerr != nil {
			return
		}
	}
}

func hasCloseToken(v string) bool {
	for _, tok := range strings.Split(v, ",") {
		if strings.EqualFold(strings.TrimSpace(tok), "close") {
			return true
		}
	}
	return false
}

func writeHTTPStatus(w io.Writer, code int, reason string) {
	if reason == "" {
		reason = statusText(code)
	}
	_, _ = fmt.Fprintf(w, "HTTP/1.1 %d %s\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", code, reason)
}

func statusText(code int) string {
	switch code {
	case 400:
		return "Bad Request"
	case 407:
		return "Proxy Authentication Required"
	case 413:
		return "Payload Too Large"
	case 501:
		return "Not Implemented"
	case 502:
		return "Bad Gateway"
	default:
		return "Error"
	}
}

// ------------------------------------------------------------------
// 小工具
// ------------------------------------------------------------------

func hostOf(a net.Addr) string {
	switch v := a.(type) {
	case *net.TCPAddr:
		return v.IP.String()
	case *net.UDPAddr:
		return v.IP.String()
	case nil:
		return ""
	default:
		s := v.String()
		if h, _, err := net.SplitHostPort(s); err == nil {
			return h
		}
		return s
	}
}

// constantTimeEq 做定长比较，避免用户名密码比较的时序侧信道。
func constantTimeEq(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := 0; i < len(a); i++ {
		v |= a[i] ^ b[i]
	}
	return v == 0
}
