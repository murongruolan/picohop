package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"sort"
	"time"

	"github.com/murongruolan/picohop/internal/config"
	"github.com/murongruolan/picohop/internal/proxy"
)

// ------------------------------------------------------------------
// 分流端口（域名分流第一期）
//
// 【它是什么】一个**独立的规则入口端口**：从它进来的每条连接，在"马上要拨号"
// 的那一刻按域名规则表决定直连还是走某个节点。每节点端口与「全局节点端口」
// 一个字都不改（优先级：显式端口 > 规则）—— 它们仍然是"连哪个口就走哪个节点"。
//
// 【为什么状态机集中在一个方法里】与 globalport.go 完全同一个理由：需要"该起
// 就起、该停就停、该重建就重建"的触发点有七八个（保存设置、改动节点、删除节点、
// 允许局域网变化、程序启动与退出……）。调用点各写一行判断，任何一处漏掉或判反
// 都会留下"配置说开着、实际没监听"这种最难查的静默失效。所以调用点只做一件事：
// 调 syncRulesPort()，判断全在 reconcileRulesPort 里（幂等，重复调用无副作用）。
//
// 【与全局节点端口的第二个差别：这里的出口是"一组"】全局节点端口只服务一个
// 节点，所以它只需要一个 proxy.Server。规则表可以指向很多个节点，于是多出来
// 一件事：**出口池**（ruleRouter）。见下面那段注释。
// ------------------------------------------------------------------

// rulePortSpec 是分流端口**现在应该**是什么样（目标状态）。
type rulePortSpec struct {
	// Enabled 表示设置里确实要求这个口开着（RulePort > 0）。
	Enabled bool
	// Host/Port 是解析好的实际监听地址。
	Host string
	Port int
	// Digest 是"影响分流结果的一切"的指纹：规则表 + 默认动作 + 被引用节点的
	// 配置。它变了才重建出口池 —— 免得用户每改一次主题就把正在用的隧道推倒重来。
	Digest string
}

// rulePortState 是分流端口**现实**是什么样（现实状态）。
//
// 【字段与 rulePortSpec 一一对应】"现实是否已经等于目标"必须比**全部**影响结果
// 的字段（漏比一个就漏掉一整类变更，globalport.go 里记过这个坑），比较交给
// sameRulePortSpec 一处做。
//
// 【但"已经对齐"还有第三个条件：现实里真的有一个能用的监听器】见
// rulesPortAligned：上一次启动失败（端口被别的程序占着、鉴权没配齐）时
// Digest 一个字都没变，只看它就会永远不再重试 —— 用户把端口腾出来之后
// 那个口也永远起不来。
type rulePortState struct {
	Enabled bool
	Host    string
	Port    int
	Digest  string
	// srv 非空表示真的有一个监听器在（可能刚开始、也可能已经失败）。
	srv *proxy.Server
	// router 是这个监听器正在用的规则路由器（持有出口池）。换配置时它与 srv
	// 一起被替换掉，旧的那份在这里被收干净（见 closeRuleRouter）。
	router *ruleRouter
	// lastErr 是最近一次启动失败的原因；成功后清空。
	lastErr string
}

// RulesPortStatus 是分流端口给界面看的运行状态。
type RulesPortStatus struct {
	// Enabled 表示用户在设置里开着这个口（> 0）。
	Enabled bool `json:"enabled"`
	// Running 表示此刻真的在监听。
	Running bool `json:"running"`
	// Port 是配置里的端口号（0 = 关闭）。
	Port int `json:"port"`
	// Addr 是实际监听地址（Running 为真时有意义）。
	Addr string `json:"addr"`
	// RuleCount / ExitCount 让界面能一句话说清"现在有几条规则、用到几个出口"。
	RuleCount int `json:"ruleCount"`
	ExitCount int `json:"exitCount"`
	// DefaultAction 是"全不命中"时的动作（空 = 直连）。
	DefaultAction string `json:"defaultAction"`
	// Error 说明"为什么现在没在监听"或"为什么起不来"（正常时为「」）。
	//
	// 【为什么把它交给界面】这个口的失效原因（端口被别的程序占着、规则指向的
	// 节点已删除、允许局域网时没配齐鉴权）只在日志里的话，用户在设置里填完端口、
	// 点保存、发现程序连不上，就只能来问。原因直接显示在那个输入框下面最省事。
	Error string `json:"error"`
}

// specFromRulePortState 把现实状态还原成一份目标状态，供 sameRulePortSpec 比较。
func specFromRulePortState(st rulePortState) rulePortSpec {
	return rulePortSpec{Enabled: st.Enabled, Host: st.Host, Port: st.Port, Digest: st.Digest}
}

// sameRulePortSpec 判断两份目标状态是不是同一件事。
func sameRulePortSpec(a, b rulePortSpec) bool {
	return a.Enabled == b.Enabled && a.Host == b.Host && a.Port == b.Port && a.Digest == b.Digest
}

// rulesPortAligned 判断"现实已经就是目标，什么都不用做"。
//
// 【为什么不能只比 sameRulePortSpec】启动失败时（端口被别的程序占着、
// 允许局域网时没配齐鉴权）指纹一个字都没变 —— 只看它就会把"上次失败了"
// 记成"已经对齐"，之后再也没人重试：用户把端口腾出来、程序重启，那个口
// 也永远不起来。所以"已经对齐"还要求现实里真的有一个**在跑**的监听器，
// 且没有留下失败原因。任何一条不满足都重新走一遍"停旧、起新"（安全且幂等）。
func rulesPortAligned(cur rulePortState, spec rulePortSpec) bool {
	if !sameRulePortSpec(specFromRulePortState(cur), spec) {
		return false
	}
	if !spec.Enabled {
		// 关着：现实里确实什么都没起，就算对齐
		return cur.srv == nil && cur.router == nil
	}
	return cur.srv != nil && cur.srv.Running() && cur.lastErr == ""
}

// resolveRulePortSpec 把当前配置算成分流端口的目标状态（纯数据，不碰锁）。
func resolveRulePortSpec(s config.Settings, digest string) rulePortSpec {
	if !s.RulePortEnabled() {
		// 【关闭时把端口清掉】与现实状态里的"关着"对齐：留着端口号会让
		// "目标没变就不动手"的判据把端口算进去，界面也会显示一个"关着的口
		// 指向某个端口号"的混合态。
		return rulePortSpec{}
	}
	return rulePortSpec{
		Enabled: true,
		Host:    s.RulePortHost(),
		Port:    s.RulePort,
		Digest:  digest,
	}
}

// rulePortDigest 算出"影响分流结果的一切"的指纹。
//
// 【为什么需要它，而不是每次设置变更都无条件重建】SetSettings 会在保存任何设置
// 时被调用（主题、日志上限、快捷键……都被它一并写回）。无条件重建出口池意味着
// 用户改一次主题就要把正在用的 mihomo 实例与 WireGuard 隧道全部推倒重来 ——
// 正在跑的连接会被打断，而他什么都没改。所以只有指纹变了才动。
//
// 【指纹里放什么】规则表、默认动作、分流端口本身，以及**被规则引用的那些节点**
// 的配置指纹。节点的名字/备注/本地端口**不进指纹**：它们不影响出口的行为，
// 放进来的话"改个别名"就会重建隧道（那正是要避免的）。
func rulePortDigest(s config.Settings, lookup func(id string) (config.Node, bool)) string {
	h := sha256.New()
	fmt.Fprintf(h, "port=%d\n", s.RulePort)
	fmt.Fprintf(h, "localOnly=%v\n", s.RulePortLocalOnly)
	fmt.Fprintf(h, "default=%s\n", s.RuleDefaultAction())
	// 账密也要进指纹：改密码不会改变监听地址，但必须重建监听器才能让新凭据生效
	// （Handler 的 Auth 是构造期定死的）。密码只进哈希，不落日志、不进状态。
	fmt.Fprintf(h, "auth=%v|%s|%x\n", s.RulePortHasAuth(), s.RuleListenUsername, sha256.Sum256([]byte(s.RuleListenPassword)))
	// 规则表按**顺序**进指纹（顺序敏感，只是重排也是一次真的变更）。
	for _, r := range s.Rules {
		fmt.Fprintf(h, "rule=%v|%s|%s|%s\n", r.Enabled, r.Type, config.NormalizeRuleValue(r.Value), config.NormalizeRuleAction(r.Action))
	}
	for _, id := range ruleReferencedNodeIDs(s) {
		fmt.Fprintf(h, "node=%s", id)
		if n, ok := lookup(id); ok {
			// IdentityKey 已经含"协议+服务器+端口+凭据摘要"（见 config.Node），
			// 再加上前置：换个前置就等于换了一条出口链路。
			fmt.Fprintf(h, "|%s|%s|%s", n.Protocol, n.IdentityKey(), n.FrontKind())
		} else {
			// 引用的节点不存在：把这一位也记进去，于是"节点被加回来"会改变指纹、
			// 触发重建（否则那个口会一直停在"规则指向一个不存在的节点"上）。
			fmt.Fprintf(h, "|missing")
		}
		fmt.Fprintf(h, "\n")
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ruleReferencedNodeIDs 返回规则表（含默认动作）引用到的全部节点 ID，去重且有序。
func ruleReferencedNodeIDs(s config.Settings) []string {
	seen := map[string]bool{}
	for _, r := range s.Rules {
		if !r.Enabled {
			continue
		}
		if a := config.NormalizeRuleAction(r.Action); a != "" && a != config.ActionDirect {
			seen[a] = true
		}
	}
	if a := s.RuleDefaultAction(); a != "" && a != config.ActionDirect {
		seen[a] = true
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// rulePortSpecLocked 在已持锁的前提下算出目标状态。调用方须持有 a.mu。
func (a *App) rulePortSpecLocked() rulePortSpec {
	lookup := func(id string) (config.Node, bool) {
		idx := a.cfg.Index(id)
		if idx < 0 {
			return config.Node{}, false
		}
		return a.cfg.Nodes[idx], true
	}
	return resolveRulePortSpec(a.cfg.Settings, rulePortDigest(a.cfg.Settings, lookup))
}

// ruleRouteTableLocked 按当前配置编译规则表。调用方须持有 a.mu。
func (a *App) ruleRouteTableLocked() config.RouteTable {
	s := a.cfg.Settings
	return config.BuildRouteTable(s, func(action string) (string, bool) {
		// 默认动作可能是手工写进配置的**节点名**（界面写进去的本来就是 ID）：
		// 容忍一次按名字解析。规则自己的动作不做这件事 —— 那必须与界面写进去的
		// 表示法完全一致，名字解析只会让"改个别名"静默改掉分流结果。
		for i := range a.cfg.Nodes {
			if a.cfg.Nodes[i].Name == action {
				return a.cfg.Nodes[i].ID, true
			}
		}
		return "", false
	})
}

// ------------------------------------------------------------------
// 出口池（ruleRouter）
// ------------------------------------------------------------------

// ruleRouter 实现 proxy.Router：把一个目标域名变成一条出口。
//
// 【为什么是"命中即建、不用的即停"】WireGuard 要握手、mihomo 要拉内核实例，
// 起一个出口的代价不低。规则表通常只指向一两个常用节点，所以：
//
//	第一次命中某个节点才建它的出口（懒建，见 route）；
//	规则表变化时**整体替换**——不再被引用的出口立刻停掉（回收），
//	新引用的在后台先热起来（见 warmup）。
//
// 【为什么不做引用计数 / LRU 那种精细回收】v1 的规模就是"用户手打的几条规则"，
// 出口数天然很小，而"整体替换"这条规矩最好推理：任何时刻池子里的出口**恰好**
// 是当前规则表引用的那些，不多一个也不少一个。精细回收会引入"某条连接还在用
// 这个出口，但池子已经把它回收了"的悬空问题 —— 那种 bug 只在长时间运行 +
// 改配置之后才现形，最难查。
//
// 【为什么 entries 不加锁】对这个 map 的每一次读写（建、查、换、停）都由
// 调用方在 a.mu 写锁下做：route 从拨号路径进来（持锁，见 App.Route），重建走
// reconcile（持锁）。加一把自己的锁只会多一层"锁序"要记。所以它**不是**并发
// 安全的类型，注释在这里写死这条约束。
type ruleRouter struct {
	table   config.RouteTable
	entries map[string]*ruleExit
}

// ruleExit 是一个节点的出口及其第一跳。
//
// 【为什么 Front 也要缓存】前置的解析结果（全局前置、或另一个节点的本地端口）
// 在配置不变时是稳定的，而解析要拿 a.mu —— 拨号路径上每来一条连接就再解析一次
// 是无谓的锁竞争。路由表指纹变了就会整体重建，所以缓存不会过期。
type ruleExit struct {
	nodeID string
	up     proxy.Upstream
	front  proxy.Front
}

// newRuleExit 构造并启动一个节点的出口。**调用方须持有 a.mu（写锁）**。
func (a *App) newRuleExit(n config.Node) (*ruleExit, error) {
	frontCfg, err := a.resolveFrontLocked(n)
	if err != nil {
		return nil, err
	}
	up, err := proxy.NewUpstream(n, frontCfg, a.logfFor(n.Name))
	if err != nil {
		return nil, err
	}
	// 【为什么这里可以同步 Start】Start 是"建立底层通道"（WireGuard 握手、
	// mihomo 置激活），几毫秒到几十毫秒量级；而它只会发生在**第一次**命中这个
	// 节点时（之后一直复用）。相比之下，把它挪到后台会引入"这条连接拨号时隧道
	// 还没好"的竞态，得不偿失。
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := up.Start(ctx, proxy.NewFront(frontCfg)); err != nil {
		_ = up.Stop()
		return nil, err
	}
	return &ruleExit{
		nodeID: n.ID,
		up:     up,
		front:  proxy.NewFront(frontCfg),
	}, nil
}

// GetRulesPortStatus 返回分流端口的运行状态（界面用）。
func (a *App) GetRulesPortStatus() RulesPortStatus {
	a.mu.RLock()
	defer a.mu.RUnlock()
	s := a.cfg.Settings
	st := RulesPortStatus{
		Enabled:       s.RulePortEnabled(),
		Port:          s.RulePort,
		DefaultAction: s.RuleDefaultAction(),
	}
	for _, r := range s.Rules {
		if r.Enabled {
			st.RuleCount++
		}
	}
	st.ExitCount = len(ruleReferencedNodeIDs(s))
	var cur rulePortState
	if a.rulesPort != nil {
		cur = *a.rulesPort
	}
	if cur.srv != nil && cur.srv.Running() {
		st.Running = true
		st.Addr = cur.srv.Addr()
	}
	// 【界面文案在这儿判、不在前端判】"为什么没在监听"涉及配置语义（端口是不是
	// 开着、规则表能不能编译、最近一次失败原因），后端是唯一知道全部判据的一方；
	// 散到前端就会出现两套规则、迟早不一致（与全局节点端口同款）。
	switch {
	case !st.Enabled:
		st.Error = ""
	case st.Running:
		st.Error = ""
	case cur.lastErr != "":
		st.Error = cur.lastErr
	default:
		st.Error = "尚未开始监听"
	}
	return st
}

// ------------------------------------------------------------------
// 对齐（唯一入口）
// ------------------------------------------------------------------

// syncRulesPort 在**后台**做一次状态对齐（为什么要放 goroutine、为什么要先看
// closing，与 syncGlobalNodePort 完全同一个理由：起监听器要建出口链路，
// 是慢动作，而调用点都在"用户刚点了什么"的路径上）。
func (a *App) syncRulesPort() {
	select {
	case <-a.closing:
		return
	default:
	}
	go a.reconcileRulesPort()
}

// reconcileRulesPort 把分流端口调成当前配置要求的样子。
//
// 步骤与 reconcileGlobalNodePort 逐条对应（锁内算差异 → 锁外做慢动作 →
// 锁内发布 + 复查），那里写清了"为什么不能持着 a.mu 做 Start/Stop"、
// "为什么先停旧的再起新的"、"为什么重试要在放锁之后"，这里不再重复。
func (a *App) reconcileRulesPort() {
	for attempt := 0; attempt < 4; attempt++ {
		if a.isClosing() {
			return
		}
		retry := func() bool {
			a.rulesPortMu.Lock()
			defer a.rulesPortMu.Unlock()
			if a.isClosing() {
				return false
			}
			return a.reconcileRulesPortOnce()
		}()
		if !retry {
			return
		}
	}
}

// reconcileRulesPortOnce 是上面那次对齐的实际动作。调用方须持有 rulesPortMu。
func (a *App) reconcileRulesPortOnce() (retry bool) {
	a.mu.Lock()
	spec := a.rulePortSpecLocked()
	cur := rulePortState{}
	if a.rulesPort != nil {
		cur = *a.rulesPort
	}
	if rulesPortAligned(cur, spec) {
		a.mu.Unlock()
		return false
	}
	oldSrv, oldRouter := cur.srv, cur.router
	// 先把现实状态换成目标状态（不带 srv/router）：于是即便下面启动失败，
	// 也不会被下一次调用当成"已经对齐过了"而不再重试。
	a.rulesPort = &rulePortState{Enabled: spec.Enabled, Host: spec.Host, Port: spec.Port, Digest: spec.Digest}
	// 【新出口池在这里一次建好（需要节点清单，所以还在锁内）】编译规则表是纯
	// 内存操作，很快；真正慢的是建出口，那在下面放锁之后按命中懒建。
	var router *ruleRouter
	if spec.Enabled {
		router = &ruleRouter{table: a.ruleRouteTableLocked(), entries: map[string]*ruleExit{}}
		a.rulesPort.router = router
	}
	a.mu.Unlock()

	// 换目标（或关闭）之前先把旧监听器与旧出口池收掉：它们握着端口、以及
	// 一组到旧节点的隧道。顺序是先停监听器（不再有新连接进来），再停出口池
	// （此时可能还有在途连接，Stop 会把它们交给各自的 defer 收尾）。
	if oldSrv != nil {
		_ = oldSrv.Stop()
		a.Logf("分流端口：已停止（原监听 %s）", oldSrv.Addr())
	}
	if oldRouter != nil {
		a.closeRuleRouter(oldRouter)
	}

	if !spec.Enabled {
		return false
	}

	node := config.Node{
		ID:         rulePortVirtualNodeID,
		Name:       rulePortName,
		Protocol:   config.ProtocolSOCKS5,
		ListenHost: spec.Host,
		ListenPort: spec.Port,
		// 分流端口以前没有鉴权字段，打开「允许局域网」时必然被审查 #22 拦住。
		// T2.3 补上可选账密：配齐了就与节点端口同款校验，没配就仍然匿名
		// （此时要靠 RulePortLocalOnly 或 AllowLanAnonymous 才不会暴露到局域网）。
		ListenUsername: a.cfg.Settings.RuleListenUsername,
		ListenPassword: a.cfg.Settings.RuleListenPassword,
	}
	// 【前置传直连只是占位】规则入口的出口由规则表逐条决定（见 proxy.Handler.exitFor），
	// 这个 Front 只用于"路由器没有做决定"的兜底路径。它会随 spec 变化一起重建，
	// 所以不会成为一条悄悄生效的固定前置。
	//
	// 【钩子传 a（App 自己）而不是 router 对象】proxy.Router 的契约是
	// "给我一个目标、我给你一条出口"，而出口池只是这件事的**实现细节**：
	// App.Route 负责拿锁、查表、必要时建出口。把 router 对象直接交出去就等于
	// 让 proxy 包知道池子的存在，那是白耦合。
	// 【为什么空闲超时直接读 a.cfg.Settings 而不是调 a.Settings()】此刻持有的是
	// **写锁**，再进去拿一次读锁虽然 Go 允许，但"在写锁里又拿一次同一把锁"是
	// 一类将来很容易演变成自锁死的写法。已经有这份配置在手，就直接用它。
	srv, err := proxy.NewRoutedServerWithOptions(
		node,
		config.Front{Type: config.FrontTypeDirect},
		a.cfg.Settings.IdleTimeout(),
		a,
		a.logfFor(rulePortName),
		// 此刻持有写锁：直接用手里这份配置换算，别调 a.proxyOptions()（那会再拿一次锁）。
		proxyOptionsFrom(a.cfg.Settings),
	)
	if err != nil {
		a.Logf("⚠️ 分流端口 %d 启动失败：%v", spec.Port, err)
		a.setRulesPortErr(err.Error())
		return false
	}
	if err := srv.Start(); err != nil {
		// 端口被本机别的程序占着：这不是配置冲突（我们的配置自己没毛病），
		// 所以只记日志 + 标记不可用，等条件变化时自动重试 —— 与全局节点端口同款，
		// **绝不让程序崩**。
		a.Logf("⚠️ 分流端口 %d 启动失败：%v（端口可能已被其它程序占用；条件变化时会自动重试）",
			spec.Port, err)
		a.setRulesPortErr(err.Error())
		return false
	}

	a.mu.Lock()
	// 放锁期间可能又发生了一次变更（用户连着改两次设置、或节点刚被删）。
	// 以**最新**的配置为准：不一致就把刚起来的这个收掉，并让调用方在放锁之后
	// 按最新的一份重来一遍（不能在这里递归：那会再拿一次同一把 rulesPortMu）。
	if now := a.rulePortSpecLocked(); !sameRulePortSpec(now, spec) {
		a.mu.Unlock()
		_ = srv.Stop()
		a.closeRuleRouter(router)
		return true
	}
	a.rulesPort.srv = srv
	a.rulesPort.lastErr = ""
	// 后台预热规则表引用的出口：让"第一次访问某个域名"不必等隧道建立。
	refs := a.ruleExitNodesLocked()
	a.mu.Unlock()

	a.Logf("分流端口已启动：监听 %s（%d 条启用规则，默认动作：%s；每节点端口与全局节点端口不受影响）",
		srv.Addr(), countEnabledRules(a.Settings()), ruleDefaultActionLabel(a.Settings()))

	go a.warmupRuleExits(router, refs)
	return false
}

// rulePortName 是分流端口在日志与连接表里的名字。
//
// 【为什么不是"节点"的名字】它不是节点：它的出口由规则表逐条决定。
// 名字里写明"分流"，用户在连接表里看到它就知道这条连接是从规则口进来的。
const rulePortName = "域名分流"

// rulePortVirtualNodeID 是分流端口监听器的内部 ID（只用于构造 proxy.Server，
// 不写进配置、也不参与任何引用）。
const rulePortVirtualNodeID = "__rules__"

// setRulesPortErr 记下最近一次启动失败原因。
func (a *App) setRulesPortErr(msg string) {
	a.mu.Lock()
	if a.rulesPort != nil {
		a.rulesPort.lastErr = msg
	}
	a.mu.Unlock()
}

// ruleExitNodesLocked 取"规则表引用到的、且确实存在的"节点。调用方须持有 a.mu。
func (a *App) ruleExitNodesLocked() []config.Node {
	var out []config.Node
	for _, id := range ruleReferencedNodeIDs(a.cfg.Settings) {
		if idx := a.cfg.Index(id); idx >= 0 {
			out = append(out, a.cfg.Nodes[idx])
		}
	}
	return out
}

// warmupRuleExits 在后台先建好规则表引用到的出口。
//
// 【为什么要预热】分流端口是"一直开着、等着被连"的：把浏览器指过去的瞬间，
// 用户期待的是它立刻能用。而出口的第一次建立（WireGuard 握手 / mihomo 拉实例）
// 要几十到几百毫秒 —— 放在第一条连接上就是一次可见的、"怎么卡了一下"的延迟。
//
// 【为什么预热与懒建可以并存】两条路都走 ensureExitLocked，谁先到谁建，
// 后来的那个会拿到已存在的那个（见那里的双重检查）。所以预热失败也不影响
// 正确性：真正有连接进来时还会再试一次，并如实报错。
func (a *App) warmupRuleExits(r *ruleRouter, nodes []config.Node) {
	for _, n := range nodes {
		if a.isClosing() {
			return
		}
		a.mu.Lock()
		// 规则表在预热过程中可能已经被换掉了（用户改了设置）：那样这个 router
		// 已经是旧的，什么都不用建（旧池子马上会被整体收掉）。
		if a.rulesPort == nil || a.rulesPort.router != r {
			a.mu.Unlock()
			return
		}
		if _, err := a.ensureExitLocked(r, n); err != nil {
			a.Logf("⚠️ 分流出口「%s」预热失败：%v（命中它的连接会再试一次并如实报错）", n.Name, err)
		}
		a.mu.Unlock()
	}
}

// ensureExitLocked 取（必要时建立）某个节点在池子里的出口。调用方须持有 a.mu 写锁。
//
// 【为什么要双重检查】route() 每次拨号都会调它，而建出口是要启动隧道的重操作。
// 池子里已经有就直接返回（绝大多数情况），没有才建。
func (a *App) ensureExitLocked(r *ruleRouter, n config.Node) (*ruleExit, error) {
	if e, ok := r.entries[n.ID]; ok {
		return e, nil
	}
	e, err := a.newRuleExit(n)
	if err != nil {
		return nil, err
	}
	// 复查：预热 goroutine 与第一条连接可能同时走到这里。先装进去的那个算数，
	// 另一个立刻停掉 —— 绝不能留一个没人引用的出口（它握着一整条隧道）。
	if prev, ok := r.entries[n.ID]; ok {
		_ = e.up.Stop()
		return prev, nil
	}
	r.entries[n.ID] = e
	return e, nil
}

// closeRuleRouter 停掉池子里全部出口。
//
// 【为什么要一个个 Stop，而不是只把 map 丢掉】每个出口都握着一整条隧道
// （WireGuard 的收包协程 / mihomo 的实例）。只丢引用等于把它们的 goroutine 与
// 句柄永远留在进程里 —— 改几次设置就会攒下一批没人管的隧道。
func (a *App) closeRuleRouter(r *ruleRouter) {
	if r == nil {
		return
	}
	for id, e := range r.entries {
		_ = e.up.Stop()
		delete(r.entries, id)
	}
}

// Route 实现 proxy.Router（分流端口监听器唯一的规则钩子）。
//
// 【为什么用**写锁**，而不是读锁】池子里的 entries 是"命中即建"的：一次拨号
// 可能在 map 上**插入**一个出口。map 的并发写会直接打到运行时致命错误
// （concurrent map writes），而读锁允许多个读者同时进来 —— 用读锁就等于把
// 那个崩溃留在了一条只要有两个并发连接就能走到的路径上。
//
// 【持写锁会不会把并发拨号串起来】会，但这正是想要的：临界区里只有纯查表 +
// **第一次**命中时建一次出口（之后一直复用）。而建出口本身很轻
// （internal/engine 那边的实例是懒启动的，WireGuard 才需要握手）—— 用一点点
// 首次拨号的串行，换掉一整类数据竞争，是划算的。
// 绝不要为了"看起来并发更好"把它改回读锁：那不是优化，是崩溃。
func (a *App) Route(_ context.Context, target string) (proxy.RouteDecision, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.routeLocked(target)
}

// routeLocked 是 Route 的实际逻辑（调用方须持有 a.mu **写锁**，理由见上）。
func (a *App) routeLocked(target string) (proxy.RouteDecision, error) {
	if a.rulesPort == nil || a.rulesPort.router == nil {
		// 正常不会走到：路由钩子只挂在分流端口的监听器上，而那个监听器总是与
		// 一个 router 一起发布。这里 fail-closed，绝不"那就直连吧"。
		return proxy.RouteDecision{}, fmt.Errorf("分流端口尚未就绪")
	}
	r := a.rulesPort.router
	host := ruleHost(target)

	action, _, matched := r.table.Lookup(host)
	if !matched {
		action = r.table.DefaultAction()
	}
	if action == "" || action == config.ActionDirect {
		// 显式直连：Direct 标记让 handler 绕过全部前置，日志里也会出现"直连"。
		return proxy.RouteDecision{Direct: true, Label: "直连"}, nil
	}

	idx := a.cfg.Index(action)
	if idx < 0 {
		// 【为什么不兜底直连】规则指名了一个已经不存在的节点。退回直连会让流量
		// 从本机 IP 出去，而用户明明配了节点 —— 那是本项目最不能接受的失败方式。
		// 所以这条连接失败，并在日志里说清是哪个动作、哪个域名。
		return proxy.RouteDecision{}, fmt.Errorf("规则指向的节点不存在（%s，目标 %s），请在「域名分流」里重新选择", action, host)
	}
	n := a.cfg.Nodes[idx]
	e, err := a.ensureExitLocked(r, n)
	if err != nil {
		return proxy.RouteDecision{}, fmt.Errorf("出口「%s」不可用：%w", n.Name, err)
	}
	return proxy.RouteDecision{
		Upstream: e.up,
		Front:    e.front,
		Label:    fmt.Sprintf("节点「%s」", n.Name),
	}, nil
}

// closeRulesPort 关闭分流端口（程序退出时调用）。
//
// 与 reconcile 分开是有意的：reconcile 之后会按配置**重新**起来，而退出时我们
// 要的是"停掉且不再起来"。所以这里把 Enabled 也清掉。
func (a *App) closeRulesPort() {
	a.rulesPortMu.Lock()
	defer a.rulesPortMu.Unlock()

	a.mu.Lock()
	var srv *proxy.Server
	var router *ruleRouter
	if a.rulesPort != nil {
		srv, router = a.rulesPort.srv, a.rulesPort.router
	}
	a.rulesPort = &rulePortState{}
	a.mu.Unlock()
	if srv != nil {
		_ = srv.Stop()
	}
	a.closeRuleRouter(router)
}

// ------------------------------------------------------------------
// proxy.Router 的实现
// ------------------------------------------------------------------

// ruleHost 从 "host:port" 里取出主机部分（给规则表匹配用）。
//
// 解析不了（客户端只给了域名、没有端口）时按"整个字符串就是主机"处理：
// 域名本身可能含点、含减号，唯独不会含冒号，所以这是安全的兜底。
func ruleHost(target string) string {
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		return target
	}
	return host
}

// countEnabledRules 数一下"真正参与匹配"的规则条数（界面与日志用）。
func countEnabledRules(s config.Settings) int {
	n := 0
	for _, r := range s.Rules {
		if r.Enabled {
			n++
		}
	}
	return n
}

// ruleDefaultActionLabel 返回默认动作的一行可读描述。
func ruleDefaultActionLabel(s config.Settings) string {
	a := s.RuleDefaultAction()
	if a == "" || a == config.ActionDirect {
		return "直连"
	}
	return a
}
