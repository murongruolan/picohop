package proxy

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

// Server 是一个节点的本地监听服务：绑定一个端口，处理所有客户端连接。
//
// 它同时暴露 mixed 协议（SOCKS5 + HTTP），并把流量经"前置 → 出口"转发出去。
type Server struct {
	mu       sync.Mutex
	node     config.Node
	frontCfg config.Front
	front    Front
	upstream Upstream
	handler  *Handler
	ln       net.Listener
	stats    *Stats
	lastErr  atomic.Value // string
	conns    map[net.Conn]struct{}
	closing  atomic.Bool
	started  atomic.Bool
}

// Options 是构造监听器时的**运行时开关**（来自全局 Settings，不进 config.Node）。
//
// 【为什么不往 config.Node 里加字段】Node 是用户的持久化资产（会写进
// data\config.json、会被分享链接导入导出）。把"这一轮进程的安全策略"塞进去，
// 等于每台机器的 config 里都多出几个与节点本身无关的键，且老配置迁移时
// 还要判断"这个键是用户设的、还是程序写进去的"。运行时开关只活在这个进程里。
type Options struct {
	// AllowLanAnonymous：允许非回环监听 + 无鉴权（用户在界面里显式点开）。
	AllowLanAnonymous bool
	// ExemptLoopback：来自回环的连接跳过账号密码校验（本机系统代理没法填账密）。
	ExemptLoopback bool
}

// NewServer 构造监听服务（此时尚未绑定端口）。
//
// 等价于 NewServerWithOptions(..., Options{}) —— 两个开关都为假时，
// 行为与加 Options 之前**逐字节一致**（既有调用点与测试不必改）。
func NewServer(node config.Node, frontCfg config.Front, idle time.Duration, logf func(string, ...any)) (*Server, error) {
	return NewServerWithOptions(node, frontCfg, idle, logf, Options{})
}

// NewServerWithOptions 是同名构造函数带运行时开关的版本。
//
// idle 是"链路空闲多久自动断开"，由调用方从全局设置
// Settings.IdleTimeoutSec 换算后传进来（见 config.Settings.IdleTimeout）。
//
// 【为什么空闲超时必须由外面传进来，而不是在这里用 node.Timeout()】
// node.Timeout() 是**拨号**超时（目前固定 15s，语义是"连上游最多等多久"），
// 和"链路空闲多久断开"是两件毫不相干的事。这里曾经直接拿它顶替空闲超时，
// 后果有两层：Settings.IdleTimeoutSec（默认 300s，界面「网络设置 → 空闲自动断开」）
// 全仓没人读，用户改成多少都不生效；而所有链路只要 15 秒没有字节流动就被掐断 ——
// 长轮询 / SSE / 大文件下载中途最容易中招，表现为"用着用着就断"。
// 修法：空闲超时成了显式参数，来源只有一个（全局设置）。别再改回 node.Timeout()。
//
// node.ListenHost 应当是**已经解析好的**实际监听地址
// （见 config.Config.ListenHostEffective）——这里不再做 AllowLan 判断，
// 免得同一套规则散落在两个包里。
//
// 唯一的例外是下面那条与 AllowLan 无关的兜底：地址**非回环** = 对局域网开放，
// 此时必须有本地端口鉴权，否则拒绝构造（审查 #22）。
func NewServerWithOptions(node config.Node, frontCfg config.Front, idle time.Duration, logf func(string, ...any), opts Options) (*Server, error) {
	// 【审查 #22：对局域网开放的监听必须配齐鉴权，否则拒绝构造】
	// 不鉴权（ListenUsername/ListenPassword 都为空 → Handler.Listen == nil）
	// 的含义是"完全不校验"：SOCKS5 会协商成 0x00（无需认证），HTTP 那条路径
	// 也不看 Proxy-Authorization（见 handler.go 里 h.Listen == nil 的两个分支）。
	// 而 node.ListenHost 到这里已经是**解析好的实际监听地址** —— 用户在设置里
	// 打开「允许局域网」时它就是 0.0.0.0。两者一叠加，这台机器就成了整条局域网
	// 的匿名开放代理：同网段任何人（邻居、被入侵的 IoT 设备、别人的脚本）都能
	// 借它出去，流量与额度全算用户的，日志里也看不出是谁。
	//
	// 所以这里 fail-closed：宁可不启动，也不静默地匿名暴露。判据用
	// !IsLoopbackListenHost（而不是"等于 0.0.0.0"）是为了把具体网卡地址、::、
	// 主机名一起盖住；凭据要求"配齐"（HasListenAuth）而不是"填了一个"，
	// 理由见那个方法的注释。空 ListenHost 按 Start() 的规则回落到回环，
	// 所以老调用方（含测试）不受影响。
	//
	// opts.AllowLanAnonymous（默认 false）是用户**显式**打开的例外：他自己选了
	// "允许匿名"，那就放行 —— 但已配齐账密的节点仍然照旧鉴权（下面 auth 那一段
	// 不受这个开关影响），两种用法可以混在同一份配置里。
	//
	// 别再改成"静默拉回回环"或"只在日志里警告"：前者让用户以为局域网已经通了
	// （比报错更难查），后者等于没修。
	if host := listenHost(node.ListenHost); !config.IsLoopbackListenHost(host) && !node.HasListenAuth() && !opts.AllowLanAnonymous {
		return nil, fmt.Errorf(
			"监听地址 %s 对局域网开放，但该节点没有配齐本地端口鉴权：局域网内任何人都能匿名借用这台机器上网。"+
				"请在「编辑节点 → 高级 → 本地端口鉴权」填写用户名和密码，或在「网络设置」里显式打开「允许局域网免密访问」",
			host)
	}

	front := NewFront(frontCfg)
	up, err := NewUpstream(node, frontCfg, logf)
	if err != nil {
		return nil, err
	}

	var auth *Auth
	if node.ListenUsername != "" || node.ListenPassword != "" {
		auth = &Auth{Username: node.ListenUsername, Password: node.ListenPassword}
	}

	idle = idleTimeoutOrDefault(idle)

	s := &Server{
		node:     node,
		frontCfg: frontCfg,
		front:    front,
		upstream: up,
		stats:    &Stats{},
		conns:    make(map[net.Conn]struct{}),
	}
	s.handler = &Handler{
		Name:     node.Name,
		Front:    front,
		Upstream: up,
		Listen:   auth,
		Idle:     idle,
		AllowUDP: true,
		Stats:    s.stats,
		Logf:     logf,
		// 回环免密是"连接级"的判断（见 handler.go 的 isLoopbackConn），
		// 在构造期只把这个开关搬进 handler，不预判任何来源。
		ExemptLoopback: opts.ExemptLoopback,
	}
	return s, nil
}

// idleTimeoutOrDefault 把非正的空闲超时拉回默认值。
//
// 【为什么不能把 <=0 原样交给中继】Relay 里 idle <= 0 表示"不设空闲超时"
// （永不超时）。参数漏传或传 0 时如果原样透传，就从"15 秒就断"变成"永远不断"，
// 死连接再也回收不了。这里的默认值统一取 config 里的定义，避免两处 300 分叉。
func idleTimeoutOrDefault(idle time.Duration) time.Duration {
	if idle <= 0 {
		return time.Duration(config.DefaultIdleTimeoutSec) * time.Second
	}
	return idle
}

// NewRoutedServer 在 NewServer 之上给 handler 挂上**规则钩子**（域名分流的
// 规则入口端口专用）。
//
// 【为什么不给 NewServer 直接加一个 router 参数】那样每一个调用点（节点端口、
// 全局节点端口、一堆测试）都要显式传一个 nil —— 而"nil Router = 行为与改动前
// 逐字节一致"这条硬要求，最稳的保证就是**让默认路径根本碰不到这个字段**：
// 只有这一个函数会去写 handler.Router，别的构造路径连提都不用提它。
//
// router 为 nil 时等价于 NewServer（调用方不必自己判）。
func NewRoutedServer(node config.Node, frontCfg config.Front, idle time.Duration, router Router, logf func(string, ...any)) (*Server, error) {
	return NewRoutedServerWithOptions(node, frontCfg, idle, router, logf, Options{})
}

// NewRoutedServerWithOptions 是分流端口带运行时开关的版本（匿名/回环免密）。
//
// 【为什么分流端口也要这两个开关】分流端口是一个**独立的监听口**：
// 打开「允许局域网」后它同样绑 0.0.0.0、同样匿名（虚拟节点没有鉴权字段，
// 见 rulesport.go）。不给它传开关，就会出现"节点端口能开、分流端口被拒"的
// 半截状态；反过来，用户显式选了匿名，分流端口也必须跟着放行。
func NewRoutedServerWithOptions(node config.Node, frontCfg config.Front, idle time.Duration, router Router, logf func(string, ...any), opts Options) (*Server, error) {
	s, err := NewServerWithOptions(node, frontCfg, idle, logf, opts)
	if err != nil {
		return nil, err
	}
	s.handler.Router = router
	return s, nil
}

// listenHost 返回节点**实际会 bind** 的地址：空值回落到回环。
//
// 【为什么要有这个小函数】Start() 与 NewServer() 的空值兜底必须是同一条规则：
// NewServer 用它判断"这次监听是否对局域网开放"（不鉴权就拒绝，审查 #22），
// Start 用它决定 bind 到哪儿。两份各写一遍的话，日后只改一处就会出现
// "检查的是回环、绑的是 0.0.0.0"这种最危险的缝。
func listenHost(h string) string {
	if s := strings.TrimSpace(h); s != "" {
		return s
	}
	return "127.0.0.1"
}

// Start 绑定端口、启动出口、开始接受连接。
func (s *Server) Start() error {
	return s.StartContext(context.Background())
}

// StartContext limits startup only. The listener lives until Stop.
func (s *Server) StartContext(parent context.Context) error {
	if s.started.Load() {
		return nil
	}
	host := listenHost(s.node.ListenHost)
	addr := net.JoinHostPort(host, fmt.Sprint(s.node.ListenPort))

	// 先启动出口（WireGuard 需要在这里握手、sing-box 要在这里拉实例），再绑定端口。
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	if err := s.upstream.Start(ctx, s.front); err != nil {
		s.setErr(err)
		return fmt.Errorf("出口启动失败: %w", err)
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		s.setErr(err)
		// 端口没绑上就把已经起来的出口关掉，避免留下后台实例
		_ = s.upstream.Stop()
		return fmt.Errorf("端口 %d 绑定失败: %w", s.node.ListenPort, err)
	}

	s.mu.Lock()
	s.ln = ln
	s.mu.Unlock()
	s.started.Store(true)
	s.lastErr.Store("")

	go s.acceptLoop(ln)
	return nil
}

func (s *Server) acceptLoop(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if s.closing.Load() {
				return
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			s.setErr(err)
			return
		}
		if tcp, ok := conn.(*net.TCPConn); ok {
			_ = tcp.SetKeepAlive(true)
			_ = tcp.SetKeepAlivePeriod(30 * time.Second)
			_ = tcp.SetNoDelay(true)
		}

		s.mu.Lock()
		if s.closing.Load() {
			s.mu.Unlock()
			conn.Close()
			return
		}
		s.conns[conn] = struct{}{}
		s.mu.Unlock()

		go func(c net.Conn) {
			defer func() {
				// 任何客户端异常都不允许拖垮服务
				if r := recover(); r != nil {
					s.handler.fail("客户端处理 panic: %v", r)
				}
				s.mu.Lock()
				delete(s.conns, c)
				s.mu.Unlock()
				_ = c.Close()
			}()
			s.handler.ServeClient(c)
		}(conn)
	}
}

// Stop 停止监听并断开所有活动连接，从而**释放端口**。
func (s *Server) Stop() error {
	if !s.started.Swap(false) {
		return nil
	}
	s.closing.Store(true)

	s.mu.Lock()
	ln := s.ln
	s.ln = nil
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.conns = make(map[net.Conn]struct{})
	s.mu.Unlock()

	if ln != nil {
		_ = ln.Close()
	}
	for _, c := range conns {
		_ = c.Close()
	}
	return s.upstream.Stop()
}

// Addr 返回实际监听地址（Start 之后有效）。
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return net.JoinHostPort(s.node.ListenHost, fmt.Sprint(s.node.ListenPort))
	}
	return s.ln.Addr().String()
}

// Name 返回节点别名。
func (s *Server) Name() string { return s.node.Name }

// ListenPort 返回配置中的端口号。
func (s *Server) ListenPort() int { return s.node.ListenPort }

// Stats 返回流量统计。
func (s *Server) Stats() *Stats { return s.stats }

// ActiveConns 返回当前活动连接数。
func (s *Server) ActiveConns() int64 { return s.stats.Conns.Load() }

// Running 返回服务是否正在运行。
func (s *Server) Running() bool { return s.started.Load() }

// LastError 返回最近一次错误描述。
func (s *Server) LastError() string {
	if v, ok := s.lastErr.Load().(string); ok {
		return v
	}
	return ""
}

func (s *Server) setErr(err error) {
	if err == nil {
		s.lastErr.Store("")
		return
	}
	s.lastErr.Store(err.Error())
}
