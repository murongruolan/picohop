package proxy

import (
	"context"
	"fmt"
	"net"
	"time"
)

// ------------------------------------------------------------------
// 规则入口端口（域名分流）在 proxy 层的接缝
//
// 【为什么必须在"拨号时"求值，不能在 accept 时】
// 分流要按**目标域名**决定出口，而在 accept 那一刻我们还什么都不知道：
//
//	SOCKS5  要读完 greeting + 认证 + 请求头，拿到 ATYP/ADDR/PORT 才有域名；
//	HTTP    要解析完 CONNECT 的 host，或绝对 URI（GET http://host/path）才有域名。
//
// 所以判据不是"这条连接从哪个口进来"，而是"这次要连哪个目标"——一个端口上的
// 每条连接都可能去不同的出口。于是钩子挂在拨号点上：
//
//	ServeClient → serveSOCKS5/serveHTTP → Dial*ForTarget（这里问规则）→ Upstream.Dial
//
// 【为什么 Handler.Router 为 nil 是硬要求】节点端口与「全局节点端口」上的
// 行为**一个字都不许变**（优先级：显式端口 > 规则）。nil 表示"这个监听器没有
// 规则入口这回事"，于是所有拨号都走原来的 h.Upstream + h.Front。
// 这条路径上没有任何"默认分流"的余地 —— 一旦这里有了非 nil 的默认值，
// 每个节点端口都会变成规则入口，那就是把用户显式点过的端口语义改掉了。
// ------------------------------------------------------------------

// RouteDecision 是一次路由的结果：这条连接该从哪条出口出去。
type RouteDecision struct {
	// Upstream 是选中的出口。为 nil 表示"显式直连"（见下面 Direct 的说明）。
	Upstream Upstream
	// Front 是这条出口要用的第一跳。
	//
	// 【为什么它必须由路由给出，而不是固定用节点自己的前置】直连出口连前置
	// 都不该经（那是"绕过全部前置"），而节点出口要用**那个节点自己**的前置
	// （它可能是全局前置、也可能是另一个节点）。两者混用就会出现"本该直连的
	// 流量悄悄经过了一个前置"或反过来。
	Front Front
	// Direct 为真表示这次是**用户显式写了"直连"**（规则命中 direct，或默认动作
	// 就是直连）。
	//
	// 【为什么要一个独立的字段，而不是"Upstream == nil 就算直连"】这个标记要
	// 驱动三件事：绕过全部前置、日志里出现"直连"两个字、连接表里能看出这条
	// 连接没走节点。用 nil 去表达要靠推断，而这个项目有一条红线：
	// **绝不静默直连** —— 它必须是结构里明明白白的一档。
	Direct bool
	// Label 是一行可读的出口描述（"直连" / "节点「香港 01」"），只用于日志。
	Label string
}

// Router 是"每次要连一个目标时，问一次规则"的钩子。
//
// 返回 error 表示**这条连接必须失败**（例如规则指向的节点已经不存在）。
// 绝不允许"出错就退回直连"：那正是本项目最不能接受的失败方式
// （配了节点却从本机 IP 出去）。
type Router interface {
	Route(ctx context.Context, target string) (RouteDecision, error)
}

// targetHost 从 "host:port" / "host" 里取出主机部分（小写交给规则层去归一）。
//
// 【为什么容忍不带端口】SOCKS5 与 HTTP 两条路给出的都是带端口的地址，但
// 单测与将来的调用方可能只给域名；SplitHostPort 失败时按"整个字符串就是主机"
// 处理，而不是报错 —— 域名本身完全可能是 "a:b" 之外的任何东西。
func targetHost(target string) string {
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		return target
	}
	return host
}

// ------------------------------------------------------------------
// 显式直连出口
// ------------------------------------------------------------------

// directUpstream 是"绕过全部前置、直接连目标"的出口。
//
// 【为什么需要它】在这之前只有"前置 = 直连"（directFront）：那是**第一跳**
// 直连，但它仍然要求你选一个出口 —— 节点出口会先用 front.DialTCP 连到节点
// 服务器，再让节点替你去连目标。规则命中"直连"时要的是另一件事：
// **不经任何节点、不经任何前置，本机直接连目标**。两者差别很大
// （一个从节点出口出去、一个从本机 IP 出去），所以必须是独立的一档。
//
// 【为什么日志与界面必须能区分】"配了节点却从本机 IP 出去"是这个项目最不能
// 接受的失败方式。所以这个出口的 Describe 写的是「直连（显式选择）」，
// 路由给出的 Label 也是「直连」—— 在日志与连接表里都看得见，绝不静默发生。
type directUpstream struct{}

func (directUpstream) Describe() string {
	return "直连（显式选择，不经任何节点与前置）"
}

// Start 无需准备：直连没有隧道要建立。
func (directUpstream) Start(context.Context, Front) error { return nil }

func (directUpstream) Stop() error { return nil }

// SupportsUDP 为真：直连的 UDP 就是本机自己发数据报（见 DialUDP）。
func (directUpstream) SupportsUDP() bool { return true }

func (directUpstream) DialTimeout() time.Duration { return 15 * time.Second }

// Dial 直接连目标。
//
// 【注意忽略 front 这个参数】这是全部要点：直连出口**绝不**用前置。
// 参数保留是为了满足 Upstream 接口（同一个 dial 路径要能服务两类出口）。
func (directUpstream) Dial(ctx context.Context, _ Front, target string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 15 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", target)
	if err != nil {
		return nil, fmt.Errorf("直连 %s 失败: %w", target, err)
	}
	return conn, nil
}

// DialUDP 开一条不经前置的 UDP 通道（复用 directFront 用的那个实现）。
func (directUpstream) DialUDP(context.Context, Front) (UDPChannel, error) {
	return &plainUDPChannel{pkts: make(chan udpPacket, 256), done: make(chan struct{})}, nil
}

// newDirectUpstream 返回显式直连出口（无状态，可以共享）。
func newDirectUpstream() Upstream { return directUpstream{} }
