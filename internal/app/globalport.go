package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/murongruolan/picohop/internal/config"
	"github.com/murongruolan/picohop/internal/proxy"
)

// ------------------------------------------------------------------
// 全局节点端口
//
// 【它是什么】给「全局节点」单独开的一个固定本地监听口（mixed：SOCKS5 + HTTP）。
// 只要设置里 globalNodePort > 0、且那个节点还在，这个口就一直监听 ——
// **与该节点是否被激活、是否有自己的 ListenPort 完全无关**。
//
// 【为什么不能复用节点自己的监听器】节点端口（Node.ListenPort）的生命周期与
// "这个节点有没有被激活"绑在一起（见 nodes.go 的 startNode/stopNode：
// 激活才有监听、停止就释放端口）。使用者的诉求恰恰相反：把浏览器/程序指到这个
// 固定端口之后，**不管全局节点激活与否**都要能从它出去。所以这里必须是第二个、
// 独立的监听器：自己 resolve 前置、自己建一条到该节点的链路（与节点端口起
// 同一个 proxy.Server，因此协议形态、鉴权、空闲断开、连接计数全都一致），
// 关掉它也不会影响那个节点自己的端口，反过来也一样。
//
// 【为什么状态机集中在一个方法里】需要让它"该起就起、该停就停、该重建就重建"
// 的触发点有七八个：设置变更、全局节点被改/被删、节点被激活或停止、端口被改、
// 程序启动与退出……如果在每个调用点各写一行（起、停、判条件），任何一处漏掉或
// 判反，都会留下"配置说开着、实际没监听"这种最难查的静默失效。
// 所以调用点只做一件事：调 reconcileGlobalNodePort()。它自己把当前配置算成
// 一份**目标状态**（globalPortSpec），再和**现实状态**（globalPortState）比一次，
// 只在实际不同的时候动手 —— 于是重复调用是安全的（幂等），
// 也不需要调用方知道任何判断条件。
// ------------------------------------------------------------------

// needsGlobalNodePortAlloc 判断"这次设置全局节点要不要顺带分配端口"。
//
// 拆成纯函数是为了让四条判据能被单独钉住（见 globalport_test.go）：
// 端口已经是 0 还是已有值、用户有没有显式设过、全局节点是不是真的换了、
// 传进来的 ID 是不是空。任何一条不满足都不分配。
func needsGlobalNodePortAlloc(s config.Settings, newID string) bool {
	if s.GlobalNodePort != 0 {
		return false // 已有值：一切以它为准
	}
	if s.GlobalNodePortExplicit {
		return false // 用户显式设过 0（关闭）：尊重他的意愿
	}
	if strings.TrimSpace(newID) == "" {
		return false // 取消全局节点（传空串）不是"设置全局节点"
	}
	if s.GlobalNodeID == newID {
		return false // 没换节点（重复点同一条菜单、或本来就是它）
	}
	return true
}

// EnsureGlobalNodePort 在"首次把某个节点设为全局节点"时给「全局节点端口」
// 自动分配一个空闲端口，并写进配置。
//
// 返回值 allocated 为真表示这次真的分配了（调用方据此决定要不要记日志）。
//
// 【为什么复用 ports.Allocator，而不是自己随机一个】节点端口、前置端口、
// 全局节点端口三者的冲突规则必须只有一份。Allocator 已经把"本项目已占用的
// 端口"和"本机真被占用的端口"都算进 Check，于是自动分配出来的端口天然不会
// 撞上任何一个 —— 自己写一套随机逻辑就一定会漏掉其中一类。
// 起始值同样跟着设置里的 portStart 走（见 ports.Allocator.Next / SuggestPort）。
func (a *App) EnsureGlobalNodePort(newNodeID string) (int, bool, error) {
	a.mu.RLock()
	if newNodeID != "" {
		if _, err := a.uniqueNodeIndexLocked(newNodeID); err != nil {
			a.mu.RUnlock()
			return 0, false, err
		}
	}
	need := needsGlobalNodePortAlloc(a.cfg.Settings, newNodeID)
	a.mu.RUnlock()
	if !need {
		return 0, false, nil
	}

	// 【探测必须在锁外】allocPort 最坏会对 512 个候选各做一次 net.Listen，
	// 持着全局写锁做它 = 界面冻住（审查 #28，与 AddNode / Activate 同一条规矩）。
	// 它最后会在锁内复查一次"这个端口是不是刚被别人抢走了"。
	port, err := a.allocPort("", func(port int) {
		a.cfg.Settings.GlobalNodePort = port
		// 自动分配也算"设过了"：从此它就是用户的值、不再被自动改写
		// （包括用户之后把它显式改成 0 的情况）。
		// 这一位也会跟着落盘（见 Settings.GlobalNodePortExplicit），
		// 于是"自动分配过"这件事重启之后仍然算数。
		a.cfg.Settings.GlobalNodePortExplicit = true
	})
	if err != nil {
		return 0, false, fmt.Errorf("自动分配全局节点端口失败：%w", err)
	}
	return port, true, nil
}

// ------------------------------------------------------------------
// 目标状态 / 现实状态
// ------------------------------------------------------------------

// globalPortSpec 是「全局节点端口」当前**应该**是什么样（目标状态）。
//
// 它是从配置算出来的纯数据，不含任何运行时对象 —— 这样"该不该监听"这件事
// 可以被单独推演与测试，不必先真的起一个监听器。
type globalPortSpec struct {
	// Enabled 表示设置里确实要求这个口开着（globalNodePort > 0）。
	Enabled bool
	// NodeID 是全局节点 ID（可能指向一个已经不存在的节点）。
	NodeID string
	// Node 是解析出来的节点配置（NodeID 存在且真能找到时有效）。
	Node config.Node
	// LookupOK 表示全局节点真的存在。
	LookupOK bool
	// Host/Port 是解析好的实际监听地址。
	Host     string
	Port     int
	runtime  globalPortRuntime
	front    config.Front
	frontErr error
}

type globalPortRuntime struct {
	exit, auth [32]byte
	idle       time.Duration
	options    proxy.Options
}

// globalPortState 是「全局节点端口」**现实**是什么样（现实状态）。
//
// 【字段与 globalPortSpec 一一对应】判断"现实是否已经等于目标"必须比**全部**
// 影响监听结果的字段。少比一个就会漏掉一整类变更 —— 曾经这里只比了
// Enabled/NodeID/Port，于是"全局节点被删掉"（NodeID 与端口都没变，
// 只有 LookupOK 从真变假）被判成"目标没变"，那个监听器就一直挂在已经
// 不存在的节点上没人收（测试 TestGlobalNodePortStopsWhenGlobalNodeDeleted 抓住的）。
// 所以两边字段一一对应，比较交给 sameGlobalPortSpec 一处做。
type globalPortState struct {
	// Enabled 表示我们当前正按"要监听"的意图去维持它（不代表已经绑上了）。
	Enabled bool
	// LookupOK 表示当时那个全局节点真的存在。
	LookupOK bool
	// NodeID / Port / Host 是这个监听器当时的目标（节点、端口、监听地址）。
	NodeID  string
	Port    int
	Host    string
	runtime globalPortRuntime
	// srv 非空表示真的有一个监听器对象在（可能刚开始、也可能已经失败）。
	srv *proxy.Server
	// lastErr 是最近一次启动失败的原因；成功后清空。
	lastErr string
}

// specFromState 把现实状态还原成一份目标状态，供 sameGlobalPortSpec 比较。
func specFromState(st globalPortState) globalPortSpec {
	return globalPortSpec{
		Enabled:  st.Enabled,
		NodeID:   st.NodeID,
		LookupOK: st.LookupOK,
		Host:     st.Host,
		Port:     st.Port,
		runtime:  st.runtime,
	}
}

// GlobalNodePortStatus 是「全局节点端口」给界面看的运行状态。
type GlobalNodePortStatus struct {
	// Enabled 表示用户在设置里开着这个口（> 0）。
	Enabled bool `json:"enabled"`
	// Running 表示此刻真的在监听。
	Running bool `json:"running"`
	// Port 是配置里的端口号（0 = 关闭）。
	Port int `json:"port"`
	// NodeID / NodeName 是它指向的全局节点。
	NodeID   string `json:"nodeId"`
	NodeName string `json:"nodeName"`
	// Addr 是实际监听地址（Running 为真时有意义）。
	Addr string `json:"addr"`
	// Error 说明"为什么现在没在监听"或"为什么起不来"（正常时为「」）。
	//
	// 【为什么把它交给界面】这个口的失效原因（端口被别的程序占着 / 全局节点被删了 /
	// 没设全局节点）只有日志里有的话，用户在"网络设置"里填完端口、点保存、
	// 发现浏览器连不上，就只能来问。原因直接显示在那个输入框下面最省事。
	Error string `json:"error"`
}

// resolveGlobalPortSpec 把当前配置算成「全局节点端口」的目标状态。
//
// lookup 是"按 ID 取节点"，做成参数是为了让这段纯逻辑能脱离 App 单测。
// 本函数**不碰锁**：调用方负责在锁内取好快照（见 globalPortSpecLocked）。
func resolveGlobalPortSpec(s config.Settings, lookup func(id string) (config.Node, bool)) globalPortSpec {
	spec := globalPortSpec{NodeID: s.GlobalNodeID, Port: s.GlobalNodePort}
	// 0 与负数都是"关闭"（负数多半是配置文件被手工改坏了，Validate 会报出来；
	// 运行期按 0 处理，不因为一个坏值就把整条启动路径拖崩）。
	if !s.GlobalNodePortEnabled() {
		// 【关闭时连 NodeID 一起清掉】状态里"关着"就不该再谈"它指向谁"：
		// 留着的话，界面/日志会显示一个"关着的口指向某个节点"的混合态，
		// 而 reconcile 的"目标没变就不动手"判据也会把 NodeID 算进去。
		spec.NodeID = ""
		spec.Port = 0
		return spec
	}
	spec.Enabled = true
	spec.Host = s.GlobalNodePortHost()
	if lookup != nil && s.GlobalNodeID != "" {
		if n, ok := lookup(s.GlobalNodeID); ok {
			spec.Node = n
			spec.LookupOK = true
		}
	}
	return spec
}

// specLocked 在已持锁（读或写）的前提下算出目标状态。调用方须持有 a.mu。
func (a *App) globalPortSpecLocked() globalPortSpec {
	s := a.cfg.Settings
	spec := resolveGlobalPortSpec(s, func(id string) (config.Node, bool) {
		idx, identityErr := a.uniqueNodeIndexLocked(id)
		if identityErr != nil || idx < 0 {
			return config.Node{}, false
		}
		return a.cfg.Nodes[idx], true
	})
	if spec.LookupOK {
		n := spec.Node
		spec.front, spec.frontErr = a.resolveFrontLocked(n)
		spec.runtime = globalPortRuntime{
			exit:    outboundFingerprint(n, spec.front, spec.frontErr),
			auth:    listenerAuthFingerprint(n.ListenUsername, n.ListenPassword),
			idle:    s.IdleTimeout(),
			options: proxyOptionsFrom(s),
		}
	}
	return spec
}

// sameGlobalPortSpec compares only the listener and the resolved exit, not node metadata.
func sameGlobalPortSpec(a, b globalPortSpec) bool {
	return a.Enabled == b.Enabled &&
		a.NodeID == b.NodeID &&
		a.Port == b.Port &&
		a.Host == b.Host &&
		a.LookupOK == b.LookupOK &&
		a.runtime == b.runtime
}

// globalNodePortStateLocked 取现实状态的快照。调用方须持有 a.mu。
func (a *App) globalNodePortStateLocked() globalPortState {
	if a.globalPort == nil {
		return globalPortState{}
	}
	return *a.globalPort
}

// isClosing 说明程序是否已经在退出流程里。
func (a *App) isClosing() bool {
	select {
	case <-a.closing:
		return true
	default:
		return false
	}
}

// reconcileGlobalNodePort 把「全局节点端口」调成当前配置要求的样子。
//
// 这是这个功能的**唯一入口**：设置变更、全局节点被改/删、节点启停、
// 程序启动与退出，全都只调它一个（为什么集中处理见文件顶部）。
//
// 步骤刻意分成"锁内算差异 → 锁外做慢动作 → 锁内发布"：
//
//	① 锁内只做内存比较（纯查表），算出该起、该停、还是该重建；
//	② 锁外做会阻塞的事 —— Stop() 要断开活动连接并等内核实例关闭，
//	    Start() 要建出口（重协议节点在这里握手/拉起内核）。a.mu 是全局写锁，
//	    "节点列表 / 每秒统计 / 端口自检"每次读都要抢它，持着它做这些
//	    = 界面冻住（审查 #28 记过同一个坑，见 nodes.go 里 startNode 的注释）；
//	③ 锁内发布新状态：任何时刻 a.globalPort 里都是最新的那个。
//
// 【为什么先停旧的、再起新的】端口号可能被改掉（100 → 200），也可能从"绑 A 节点"
// 变成"绑 B 节点"。不先释放旧监听口的话，新监听器会与旧的抢同一个端口
// （用户把端口改成 0 再改回来、或只是把全局节点从 A 换成 B 时都会撞上）。
// 旧服务已经停止时不需要再"重启单节点"——它本来就没在跑。
//
// 【为什么要分两层、而且用"重来一次"的循环而不是递归】调用点很多、而且来自
// 不同 goroutine（界面事件、后台对齐）。两个并发调用各自造一个监听器时，
// 总有一个会在"发布前复查"里发现目标已变而把自己收掉 —— 那是正确但绕远的路；
// 更糟的交错是"先发布的被后发布的覆盖"，前一个监听器就变成**没人引用的孤儿**
// （端口一直占着，谁都关不掉）。串起来之后，任意时刻只有一个调用在做决定。
//
// 【为什么重试要在放锁之后】那个"发布前发现目标又变了"的分支需要把整件事重来
// 一遍，而 globalPortMu 不可重入：在持锁状态下直接再调一次 = 同一 goroutine
// 再拿一次同一把锁 = 自锁死。所以内层只回报"要不要重来"，重试由外层在
// **放锁之后**发起 —— 那里是一段新循环，重新拿锁。
func (a *App) reconcileGlobalNodePort() {
	// 【退出前一律不建新的】Close 里会把在跑的那个收掉，但"收掉"与"某个排队的
	// 对齐开始执行"是两件独立的事：后者若在 Close 之后才拿到锁，就会重新建一个
	// 监听器 —— 进程带着一个没人管的监听口退出（测试 TestGlobalNodePortClosedWithApp
	// 抓到的就是这条时序）。所以入口先看一眼：
	for attempt := 0; attempt < 4; attempt++ {
		if a.isClosing() {
			return
		}
		retry := func() bool {
			a.globalPortMu.Lock()
			defer a.globalPortMu.Unlock()
			// 等锁期间可能已经开始退出了，再确认一次（Close 也要这把锁）。
			if a.isClosing() {
				return false
			}
			return a.reconcileGlobalNodePortOnce()
		}()
		if !retry {
			return
		}
		// 目标在启动过程中被改过：立刻按最新的一份重来。
		// 上限 4 次只是防呆（用户不会在几十毫秒里连改四遍设置），
		// 真撞上了就交给下一次"条件变化"的信号。
	}
}

// reconcileGlobalNodePortOnce 是上面那次对齐的实际动作。调用方须持有 globalPortMu。
//
// 返回值 retry 为真表示"启动过程中目标又变了，请按最新的一份重来一遍"
// （调用方必须在**放锁之后**再调，理由见 reconcileGlobalNodePort 的注释）。
func (a *App) reconcileGlobalNodePortOnce() (retry bool) {
	a.mu.Lock()
	spec := a.globalPortSpecLocked()
	cur := a.globalNodePortStateLocked()

	// 现实已经就是目标：什么都不用做（幂等，也是"每处都调一次"的底气）。
	if sameGlobalPortSpec(specFromState(cur), spec) &&
		(!spec.LookupOK || cur.srv != nil && cur.srv.Running()) {
		a.mu.Unlock()
		return
	}
	old := cur.srv
	a.globalPort = &globalPortState{
		Enabled:  spec.Enabled,
		LookupOK: spec.LookupOK,
		NodeID:   spec.NodeID,
		Port:     spec.Port,
		Host:     spec.Host,
		runtime:  spec.runtime,
	}
	a.mu.Unlock()

	// 换目标（或关闭）之前先把旧监听器收掉：它握着端口与一条到旧节点的链路。
	if old != nil {
		_ = old.Stop()
		a.Logf("全局节点端口：已停止（原监听 %s）", old.Addr())
	}

	// 【该不该起，三个条件缺一不可】
	//   端口 > 0           —— 用户没关掉它
	//   全局节点存在        —— 否则没有"从哪儿出去"这回事
	//   EnableGlobalNodePort 的意图已记进 state —— 上面已经写过
	if !spec.Enabled {
		return
	}
	if !spec.LookupOK {
		// 端口开着却没有可用的全局节点：这是使用者明确要求"日志里说明原因"的一档。
		// 两种子情形给不同的话：一个是压根没设，一个是指向了一个已经被删掉的节点。
		reason := "还没有设置全局节点"
		if spec.NodeID != "" {
			reason = fmt.Sprintf("全局节点（%s）已经不存在", spec.NodeID)
		}
		a.Logf("全局节点端口 %d 未启动：%s（在节点右键菜单里「设为全局节点」之后会自动开始监听）",
			spec.Port, reason)
		a.mu.Lock()
		a.globalPort.lastErr = reason
		a.mu.Unlock()
		return
	}

	srv, err := a.newGlobalPortServer(spec)
	if err != nil {
		// An absent running server leaves the target eligible for retry.
		a.Logf("⚠️ 全局节点端口 %d 启动失败：%v", spec.Port, err)
		a.mu.Lock()
		a.globalPort.lastErr = err.Error()
		a.mu.Unlock()
		return
	}
	// Start 内部已经做了 bind；端口被别的程序占着时在这里失败。
	if err := srv.Start(); err != nil {
		a.Logf("⚠️ 全局节点端口 %d 启动失败：%v（端口可能已被其它程序占用；条件变化时会自动重试）",
			spec.Port, err)
		a.mu.Lock()
		a.globalPort.lastErr = err.Error()
		a.mu.Unlock()
		return
	}

	a.mu.Lock()
	// 放锁期间可能又发生了一次变更（用户连着改两次设置、或节点刚被删）。
	// 以**最新**的配置为准：不一致就把刚起来的这个收掉，并让调用方
	// 在**放锁之后**按最新的一份重来一遍（不能在这里直接递归：那会再拿一次
	// 同一把 globalPortMu，见 reconcileGlobalNodePort 的注释）。
	if now := a.globalPortSpecLocked(); !sameGlobalPortSpec(now, spec) {
		a.mu.Unlock()
		_ = srv.Stop()
		return true
	}
	a.globalPort.srv = srv
	a.globalPort.lastErr = ""
	a.mu.Unlock()

	a.Logf("全局节点端口已启动：监听 %s（全局节点「%s」，与该节点自己的端口 %d 相互独立）",
		srv.Addr(), spec.Node.Name, spec.Node.ListenPort)
	return false
}

// newGlobalPortServer 按目标状态造一个监听服务（此时还没有 bind）。
//
// 【为什么要显式覆写 ListenHost 与 ListenPort】proxy.NewServer 只认 config.Node
// 里的监听字段，而我们要的是"同一个出口、**另一个**端口"。覆写一份**节点副本**
// 而不是改配置里的那个节点：配置是用户的资产，绝不能因为"顺手开个全局口"
// 就被改写（改了之后节点自己的端口就没了）。
//
// 【为什么鉴权留空】这个口默认只监听回环（只服务本机程序，见
// Settings.GlobalNodePortHost），与节点端口"只监听回环就不需要凭据"的约定一致。
// 打开「允许局域网」时，监听地址变成 0.0.0.0，此时 proxy.NewServer 会按
// 审查 #22 的规则要求配齐本地端口鉴权、否则拒绝构造 —— 那种拒绝正是我们要的
// （宁可不启动，也不在局域网上开一个匿名代理），失败原因会记进日志与状态。
func (a *App) newGlobalPortServer(spec globalPortSpec) (*proxy.Server, error) {
	n := spec.Node
	n.ListenHost = spec.Host
	n.ListenPort = spec.Port

	// 【前置必须按这个节点自己的配置解析】（而不是"直连"）：节点的 Front 可能是
	// 「全局前置代理」或另一个节点，那条规则只有一处实现（resolveFront 系列）。
	if spec.frontErr != nil {
		return nil, spec.frontErr
	}
	return proxy.NewServerWithOptions(n, spec.front, spec.runtime.idle, a.logfFor(n.Name), spec.runtime.options)
}

// closeGlobalNodePort 关闭全局节点端口（程序退出时调用）。
//
// 与 reconcile 分开是有意的：reconcile 之后会按配置**重新**起来，
// 而退出时我们要的是"停掉且不再起来"。所以这里把 Enabled 也清掉。
//
// 同样拿 globalPortMu：否则一次正在进行的对齐可能在"我关掉之后"把监听器
// 发布出来，进程退出时留下一个没人管的监听口。
func (a *App) closeGlobalNodePort() {
	a.globalPortMu.Lock()
	defer a.globalPortMu.Unlock()

	a.mu.Lock()
	srv := a.globalPortServerLocked()
	a.globalPort = &globalPortState{}
	a.mu.Unlock()
	if srv != nil {
		_ = srv.Stop()
	}
}

// globalPortServerLocked 取当前监听器指针。调用方须持有 a.mu。
func (a *App) globalPortServerLocked() *proxy.Server {
	if a.globalPort == nil {
		return nil
	}
	return a.globalPort.srv
}

// GlobalNodePortStatus 返回「全局节点端口」的运行状态（界面用）。
func (a *App) GlobalNodePortStatus() GlobalNodePortStatus {
	a.mu.RLock()
	spec := a.globalPortSpecLocked()
	cur := a.globalNodePortStateLocked()
	a.mu.RUnlock()

	st := GlobalNodePortStatus{
		Enabled: spec.Enabled,
		Port:    spec.Port,
		NodeID:  spec.NodeID,
	}
	if spec.LookupOK {
		st.NodeName = spec.Node.Name
	}
	if cur.srv != nil && cur.srv.Running() {
		st.Running = true
		st.Addr = cur.srv.Addr()
	}
	// 【界面文案在这儿判、不在前端判】"为什么没在监听"涉及配置语义
	// （端口是不是开着、有没有全局节点、最近一次失败原因），
	// 后端是唯一知道全部判据的一方；散到前端就会出现两套规则、迟早不一致。
	switch {
	case !spec.Enabled:
		st.Error = ""
	case st.Running:
		st.Error = ""
	case cur.lastErr != "":
		st.Error = cur.lastErr
	default:
		// 意图是监听、也没有记下失败原因，但现实里没起来 —— 只可能是
		// "刚开始"或"键位对不上"，如实说，不编一个假原因。
		st.Error = "尚未开始监听"
	}
	return st
}
