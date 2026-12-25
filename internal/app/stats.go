package app

import (
	"fmt"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/murongruolan/picohop/internal/config"
	"github.com/murongruolan/picohop/internal/proxy"
)

// NodeView 是界面列表里的一行 —— 把配置、运行状态、统计合成一份扁平数据。
//
// 刻意让界面拿到的是"已经算好、已经格式化"的东西：
//   - 类型/传输协议/前置都给了显示用的文本，前端不需要知道协议细节
//   - 今日流量给了字节数和格式化文本，前端直接显示
//
// 这样协议相关的知识只存在于后端一处。
type NodeView struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Protocol      string `json:"protocol"`
	ProtocolLabel string `json:"protocolLabel"`
	Transport     string `json:"transport"`
	Server        string `json:"server"`
	Port          int    `json:"port"`
	ListenHost    string `json:"listenHost"`
	ListenPort    int    `json:"listenPort"`
	// ListenAuth 说明这个节点是否**配齐**了本地端口鉴权（用户名 + 密码）。
	//
	// 【为什么界面需要它】打开「允许局域网」后，没配齐鉴权的节点会被
	// proxy.NewServer 拒绝启动（审查 #22）。设置页要能提前把"哪几个节点
	// 会被拦下"点名说出来，而不是等用户一个个点激活再看报错。
	// 判据与后端完全同一处：config.Node.HasListenAuth。
	ListenAuth bool   `json:"listenAuth"`
	Front      string `json:"front"`
	FrontLabel string `json:"frontLabel"`
	Remark     string `json:"remark"`
	TLSEnabled bool   `json:"tlsEnabled"`
	Active     bool   `json:"active"`

	State      string `json:"state"` // running / stopped / error
	StateLabel string `json:"stateLabel"`
	Detail     string `json:"detail"`

	LatencyMs int64 `json:"latencyMs"`
	// LatencyKind 见 config.Node，界面靠它决定「延迟」列显示哪个值
	LatencyKind string  `json:"latencyKind"`
	RealMs      int64   `json:"realMs"`
	SpeedMBps   float64 `json:"speedMbps"`
	// LatencyAt / LatencyFailed 说明「延迟」列里那个值是**什么时候**测出来的、
	// 以及最近一次延迟测试有没有测出数值；SpeedAt / SpeedFailed 同理用于速度列。
	//
	// 【界面为什么要这三态】审查 #19：失败时不再把旧值写成 0，所以界面必须自己
	// 分清"没测过（无值、无时间）/ 有效（有值、最近一次同类测试成功）/
	// 上次成功值（有值但最近一次同类测试没测出，已过期）"。判断放在这里算好，
	// 前端只负责显示（见 NodeCell.vue）。
	LatencyAt     time.Time `json:"latencyAt"`
	LatencyFailed bool      `json:"latencyFailed"`
	SpeedAt       time.Time `json:"speedAt"`
	SpeedFailed   bool      `json:"speedFailed"`
	// SpeedError 是最近一次测速**失败的原因**（HTTP 403 / 超时 / 域名解析失败 /
	// TLS 握手失败…），成功时为空。
	//
	// 【为什么要带出来】界面上失败只有"失败"两个字，原因只写在日志里 —— 而
	// "403（目标站拒绝了这个测速地址，节点其实是通的）"与"超时"要用户做的事
	// 完全不同。它由后端在写回测试结论时一并记下，不落盘（见 App.speedErrs）。
	// 内容形如「请求测速地址失败（连接被中断）：Get "https://…": EOF」：
	// 前半句是分类（能行动），后半句是原始错误（能核对）。
	SpeedError string `json:"speedError"`
	// LatencyError 是最近一次**延迟测试**失败的原因，成功时为空，规则与
	// SpeedError 完全一致（同一套分类，见 tester.FailReason）。
	//
	// 【为什么延迟也要】"真连接延迟"失败以前只在日志里留有 Go 的原始错误串，
	// 界面上同样是光秃秃的"失败"。而它恰恰是用判断"这个节点到底能不能用"
	// 最直接的一项（TCP 通、真连接不通 → 节点协议/前置有问题）。
	LatencyError string `json:"latencyError"`
	// ExitIP 是最近一次"出口 IP"测试的结果（不落盘）。
	ExitIP string `json:"exitIp"`
	// ExitLocation 只描述这份快照中的 ExitIP，不影响 IP 测试是否成功。
	ExitLocation *ExitLocation `json:"exitLocation,omitempty"`

	TodayUp    int64  `json:"todayUp"`
	TodayDown  int64  `json:"todayDown"`
	TodayTotal int64  `json:"todayTotal"`
	TodayText  string `json:"todayText"`

	ActiveConn int64 `json:"activeConn"`
	TotalConn  int64 `json:"totalConn"`

	LastUsed  time.Time `json:"lastUsed"`
	CreatedAt time.Time `json:"createdAt"`

	// ---- 订阅归属（方案的"分组"就靠这几个字段）----
	//
	// SubID 为空表示这是手动节点；界面据此把它归到"手动节点"那一组。
	// SubName 是后端查好的分组名 —— 省得前端再自己 join 一次订阅表。
	SubID      string `json:"subId"`
	SubName    string `json:"subName"`
	SubOrder   int    `json:"subOrder"`
	SubMissing bool   `json:"subMissing"`
	// GroupKey 是这个节点**显示时**归到哪个分组：订阅 ID，或空串（手动节点那一组）。
	//
	// 【为什么后端算好再给界面】分组判据有两处（订阅节点看 SubID、手动节点看
	// 用户设的 Group），把它放在 config.Node.GroupKey 里算一次，界面就不必自己
	// 判断"这行是哪种节点"。GroupName 是查好的分组名，省得前端再 join 一次订阅表
	// —— 与 SubName 同一个理由。
	//
	// 【注意它是**显示归属**，不是"这行是不是订阅节点"】手动节点被用户放进某个
	// 订阅分组时，GroupKey 非空而 SubID 仍为空（它依旧是手动节点，订阅刷新不动它）。
	GroupKey  string `json:"groupKey"`
	GroupName string `json:"groupName"`
	// PortPending 为真表示这个订阅节点"还没分配本地端口"（点启用/激活才分配）。
	// 界面靠它在端口列显示「未分配」，而不是显示一个会误导人的 0。
	PortPending bool `json:"portPending"`
}

// Summary 是顶部的总览。
//
// TrafficSample 是一次每秒采样的**总速率**快照（字节/秒）。
// 为什么在 Go 侧留历史、而不是让界面自己攒：界面侧的刷新是去抖合并的
// （见 store.js 的 scheduleRefresh），拿到的样本时间间隔不规则；而这里是
// 精确的每秒一次，画曲线才有意义。
type TrafficSample struct {
	At   int64 `json:"at"` // Unix 毫秒
	Up   int64 `json:"up"` // 上行 字节/秒
	Down int64 `json:"down"`
}

// trafficHistorySeconds 是历史缓冲保留的秒数。
// 1 秒一个样本、每个 24 字节 → 约 86KB，可以放心常驻内存。
const trafficHistorySeconds = 3600

type Summary struct {
	Total     int    `json:"total"`
	Running   int    `json:"running"`
	Error     int    `json:"error"`
	TodayUp   int64  `json:"todayUp"`
	TodayDown int64  `json:"todayDown"`
	TodayText string `json:"todayText"`
	// 实时速率（字节/秒），来自每秒采样。界面用它显示 ↑↓。
	UpRate   int64 `json:"upRate"`
	DownRate int64 `json:"downRate"`
	// MemMB 是进程内存占用（MB）。
	//
	// 为什么用 Go 运行时自己的数字而不是 Win32 工作集：内核（sing-box）跑在**本进程里**，
	// 而界面在另一个 WebView2 进程里 —— 所以"Go 运行时占用"恰好对应主流客户端界面上那个
	// "内核占用"，比整进程工作集更贴切，也省掉一次系统调用。
	MemMB        int64  `json:"memMB"`
	ActiveConn   int64  `json:"activeConn"`
	FrontDesc    string `json:"frontDesc"`
	FrontOK      bool   `json:"frontOk"`
	ConfigPath   string `json:"configPath"`
	DataDir      string `json:"dataDir"`
	AllowLan     bool   `json:"allowLan"`
	StartOnBoot  string `json:"startOnBoot"` // 恒为"不注册"，用来在界面上明确说明
	ListeningAll []int  `json:"listeningAll"`
}

// Nodes 返回全部节点的视图（顺序与配置一致）。
func (a *App) Nodes() []NodeView {
	a.mu.RLock()
	nodes := make([]config.Node, len(a.cfg.Nodes))
	copy(nodes, a.cfg.Nodes)
	servers := make(map[string]*proxyStats, len(a.servers))
	for id, s := range a.servers {
		st := s.Stats()
		servers[id] = &proxyStats{
			running:    s.Running(),
			addr:       s.Addr(),
			up:         st.Up.Load(),
			down:       st.Down.Load(),
			conns:      st.Conns.Load(),
			totalConns: st.TotalConn.Load(),
			errs:       st.Errors.Load(),
			lastErr:    s.LastError(),
		}
	}
	errs := make(map[string]string, len(a.errs))
	for k, v := range a.errs {
		errs[k] = v
	}
	// 订阅 ID → 分组名：界面要按它画分组头，别让前端再自己去 join 一遍。
	subNames := make(map[string]string, len(a.cfg.Subscriptions))
	for _, s := range a.cfg.Subscriptions {
		subNames[s.ID] = s.Name
	}
	type exitView struct {
		ip       string
		location *ExitLocation
	}
	exits := make(map[string]exitView, len(a.exitIPs))
	for _, n := range nodes {
		if ip := a.exitIPs[n.ID]; ip != "" {
			exits[n.ID] = exitView{ip, a.exitLocationForIPLocked(ip)}
		}
	}
	speedErrs := make(map[string]string, len(a.speedErrs))
	for k, v := range a.speedErrs {
		speedErrs[k] = v
	}
	latencyErrs := make(map[string]string, len(a.latencyErrs))
	for k, v := range a.latencyErrs {
		latencyErrs[k] = v
	}
	a.mu.RUnlock()

	out := make([]NodeView, 0, len(nodes))
	for _, n := range nodes {
		v := a.buildView(n, servers[n.ID], errs[n.ID])
		exit := exits[n.ID]
		v.ExitIP, v.ExitLocation = exit.ip, exit.location
		v.SpeedError = speedErrs[n.ID]
		v.LatencyError = latencyErrs[n.ID]
		// 订阅归属相关字段在这里补：分组名要查订阅表，而 buildView 不该自己去取锁。
		if n.SubID != "" {
			v.SubID = n.SubID
			v.SubName = subNames[n.SubID]
			v.SubOrder = n.SubOrder
			v.SubMissing = n.SubMissing
		}
		// 显示分组：订阅节点跟着订阅走，手动节点看用户设过的归属（可为空 = 手动组）。
		// 订阅名查不到时留空，界面会退回"按 n.subName/分组名"的兜底显示，
		// 而不是凭空造一个名字 —— 这里只报事实。
		v.GroupKey = n.GroupKey()
		v.GroupName = subNames[v.GroupKey]
		v.PortPending = n.PortPending()
		out = append(out, v)
	}
	return out
}

type proxyStats struct {
	running    bool
	addr       string
	up, down   int64
	conns      int64
	totalConns int64
	errs       int64
	lastErr    string
}

func (a *App) buildView(n config.Node, st *proxyStats, errMsg string) NodeView {
	v := NodeView{
		ID:            n.ID,
		Name:          n.Name,
		Protocol:      n.Protocol,
		ProtocolLabel: config.ProtocolLabel(n.Protocol),
		Transport:     n.TransportLabel(),
		Server:        n.Server,
		Port:          n.Port,
		ListenHost:    n.ListenHost,
		ListenPort:    n.ListenPort,
		ListenAuth:    n.HasListenAuth(),
		Front:         n.Front,
		FrontLabel:    a.DescribeFront(n),
		Remark:        n.Remark,
		TLSEnabled:    n.TLS.Enabled,
		Active:        n.Active,
		State:         StateStopped,
		StateLabel:    "未激活",
		LatencyMs:     n.LatencyMs,
		LatencyKind:   n.LatencyKind,
		RealMs:        n.RealMs,
		SpeedMBps:     n.SpeedMBps,
		LatencyAt:     n.LatencyAt,
		LatencyFailed: n.LatencyFailed,
		SpeedAt:       n.SpeedAt,
		SpeedFailed:   n.SpeedFailed,
		TodayUp:       n.UpBytes,
		TodayDown:     n.DownBytes,
		TodayTotal:    n.TotalBytes(),
		TodayText:     FormatBytes(n.TotalBytes()),
		LastUsed:      n.LastUsed,
		CreatedAt:     n.CreatedAt,
	}

	if st != nil && st.running {
		v.State = StateRunning
		v.StateLabel = "已激活"
		v.ActiveConn = st.conns
		v.TotalConn = st.totalConns
		v.Detail = fmt.Sprintf("监听 %s · 活动连接 %d", st.addr, st.conns)
		return v
	}

	if errMsg != "" {
		v.State = StateError
		v.StateLabel = "错误"
		v.Detail = errMsg
		return v
	}
	if n.Active {
		v.Detail = "已激活但未在运行"
	}
	return v
}

// Summary 返回总览信息。
func (a *App) Summary() Summary {
	views := a.Nodes()
	s := Summary{
		Total:      len(views),
		FrontDesc:  a.Front().Describe(),
		FrontOK:    a.Front().Type != config.FrontTypeDirect,
		ConfigPath: a.cfgPath,
		DataDir:    config.DataDir(),
		AllowLan:   a.Settings().AllowLan,
		// 本程序在设计上就不注册开机自启动，界面上把它明确写出来，
		// 免得用户到处找这个开关。
		StartOnBoot: "不注册（本程序不会开机自启）",
	}
	for _, v := range views {
		switch v.State {
		case StateRunning:
			s.Running++
			s.ActiveConn += v.ActiveConn
			s.ListeningAll = append(s.ListeningAll, v.ListenPort)
		case StateError:
			s.Error++
		}
		s.TodayUp += v.TodayUp
		s.TodayDown += v.TodayDown
	}
	s.TodayText = FormatBytes(s.TodayUp + s.TodayDown)
	// 速率取最近一次采样的值：它就是"过去 1 秒的增量"，比界面上做差更准
	s.UpRate = a.upRate.Load()
	s.DownRate = a.downRate.Load()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	s.MemMB = int64(ms.Sys / 1024 / 1024)
	sort.Ints(s.ListeningAll)
	return s
}

// ------------------------------------------------------------------
// 今日统计
// ------------------------------------------------------------------

// statsLoop 每秒把各服务的累计计数折算成"今日增量"。
//
// 为什么要折算而不是直接用服务的累计值：服务对象在"停止再启动"后会被重建，
// 计数从 0 开始；而"今日统计"必须跨重启累加，所以只能记增量。
//
// 【增量的口径依赖中继"边传边记"】这里每秒取一次 `Stats.Up/Down` 的差，
// 所以一条连接传输期间就会**每秒**贡献一段增量；只有在中继把累加放在
// "连接结束时"的实现下，长连接断开前才会一直算出 0、断开时一次性冒出尖峰。
// 计数点见 internal/proxy/relay.go 与 handler.go 的 httpForward —— 别把它
// 挪到写成功之后，那会让被取消/写超时的连接整段消失。
func (a *App) statsLoop() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	lastPersist := time.Now()
	previousBusy := false
	for {
		select {
		case <-a.closing:
			return
		case <-ticker.C:
		}
		busy := a.tickStats()
		// Send one final tick to clear stale rates and connection counts.
		if busy || previousBusy {
			a.emit(EventStats, "")
		}
		previousBusy = busy
		if time.Since(lastPersist) >= 30*time.Second {
			a.persistStats(false)
			lastPersist = time.Now()
		}
	}
}

// statsSourcesLocked 返回"这一秒要采集哪些监听服务，各自算到哪个节点头上"。
//
// 【为什么不能只遍历 a.servers】「全局节点端口」是一个独立于节点端口的监听器
// （见 globalport.go），它不在 a.servers 里。少了它，从那个口走掉的流量就
// 完全不计入今日统计 —— 而它可能正是用户天天在用的那一个口。
//
// 【为什么这里能如实算到节点头上】它用的就是我们自己的 proxy.Server，
// 计数（Stats.Up/Down）按字节实时累加，所以"把它的增量加到该节点的今日流量里"
// 是真实测量值，不是估算。
//
// 【为什么按"服务对象"而不是按节点 ID 归并】同一个节点可能同时有两条链路
// （它自己的端口 + 全局端口），两者的计数各自独立累加。这里逐条算增量、
// 各自与自己的基线比 —— 但如果两张表都用节点 ID 当 key 就会互相踩基线。
// 所以下面循环里的基线键用指针本身（见 tickStats 里的 from/to 计算）。
func (a *App) statsSourcesLocked() map[string]*proxy.Server {
	out := make(map[string]*proxy.Server, len(a.servers)+1)
	for id, srv := range a.servers {
		out[id] = srv
	}
	if a.globalPort != nil && a.globalPort.srv != nil && a.globalPort.NodeID != "" {
		out[a.globalPort.NodeID+"\x00global-port"] = a.globalPort.srv
	}
	return out
}

// statsSourceNode 从采集键里取出它归属的节点 ID。
//
// 采集键对节点自己的端口就是节点 ID；对全局节点端口是"节点 ID + 后缀"
// （见 statsSourcesLocked），所以这里一律截到第一个 NUL 为止。
func statsSourceNode(key string) string {
	for i := 0; i < len(key); i++ {
		if key[i] == 0 {
			return key[:i]
		}
	}
	return key
}

func (a *App) tickStats() bool {
	a.mu.Lock()
	defer a.mu.Unlock()

	day := a.lastDay
	a.rollDayLocked()
	busy := day != a.lastDay

	now := time.Now()
	var tickUp, tickDown int64
	// 本轮的按节点增量（循环里拿不到就别的地方再算一遍）
	nodeDelta := make(map[string][2]int64, len(a.servers))
	// 采集键 -> 服务：节点自己的端口是节点 ID；「全局节点端口」带一个后缀
	// （见 statsSourcesLocked），这样两条链路的基线互不干扰 ——
	// 同一个节点同时有这两个口时，各自算各自的增量，再一起加到该节点头上。
	for key, srv := range a.statsSourcesLocked() {
		busy = busy || srv.ActiveConns() > 0
		id := statsSourceNode(key)
		st := srv.Stats()
		up, down := st.Up.Load(), st.Down.Load()

		dUp := up - a.baseUp[key]
		dDown := down - a.baseDown[key]
		if dUp < 0 {
			// 服务被重建过，重置基线
			a.baseUp[key] = up
			dUp = 0
		}
		if dDown < 0 {
			a.baseDown[key] = down
			dDown = 0
		}
		a.baseUp[key] = up
		a.baseDown[key] = down

		if dUp == 0 && dDown == 0 {
			continue
		}
		idx, identityErr := a.uniqueNodeIndexLocked(id)
		if identityErr != nil || idx < 0 {
			continue
		}
		a.cfg.Nodes[idx].UpBytes += dUp
		a.cfg.Nodes[idx].DownBytes += dDown
		a.cfg.Nodes[idx].LastUsed = now
		a.dirty = true

		tickUp += dUp
		tickDown += dDown
		prev := nodeDelta[id]
		nodeDelta[id] = [2]int64{prev[0] + dUp, prev[1] + dDown}
	}

	// 留下来的这两个数原先算完就扔了 —— 于是界面既拿不到速率、也没法画曲线。
	a.upRate.Store(tickUp)
	a.downRate.Store(tickDown)
	sampleAt := now.UnixMilli()
	a.pushTrafficLocked(TrafficSample{At: sampleAt, Up: tickUp, Down: tickDown})
	// 按节点各写一条：**遍历配置里的所有节点**（不只是运行中的），
	// 这样每个节点的序列都按同一节拍推进，切节点看图时横轴才对得上。
	for i := range a.cfg.Nodes {
		n := &a.cfg.Nodes[i]
		d := nodeDelta[n.ID]
		a.pushNodeTrafficLocked(n.ID, TrafficSample{At: sampleAt, Up: d[0], Down: d[1]})
	}
	return busy || tickUp != 0 || tickDown != 0
}

type nodeHistory struct {
	count  int
	active []TrafficSample
}

// Only retain nonzero samples. All nodes tick on the aggregate timeline.
func (a *App) pushNodeTrafficLocked(nodeID string, s TrafficSample) {
	if a.trafficByNode == nil {
		a.trafficByNode = make(map[string]nodeHistory)
	}
	h := a.trafficByNode[nodeID]
	h.count = min(h.count+1, trafficHistorySeconds)
	for len(h.active) > 0 && len(a.traffic) > 0 && h.active[0].At < a.traffic[0].At {
		h.active = h.active[1:]
	}
	if len(h.active) == 0 {
		h.active = nil
	}
	if s.Up != 0 || s.Down != 0 {
		h.active = append(h.active, s)
		if len(h.active) > trafficHistorySeconds {
			h.active = h.active[1:]
		}
	}
	a.trafficByNode[nodeID] = h
}

// pushTrafficLocked 追加一个采样并裁掉超出保留时长的旧样本。调用方须持有 mu。
//
// 单独抽出来是为了能直接测"裁剪"这段算术 —— 它只在跑满一小时之后才会生效，
// 靠等是等不到的（那种测试没人会跑，等于没测）。
func (a *App) pushTrafficLocked(s TrafficSample) {
	a.traffic = append(a.traffic, s)
	if n := len(a.traffic); n > trafficHistorySeconds {
		a.traffic = a.traffic[n-trafficHistorySeconds:]
	}
}

// TrafficHistory 返回最近 seconds 秒的速率样本（按时间升序）。
//
// nodeID 为空表示"全部节点"（总量）；给了节点 ID 就返回那个节点的曲线。
// seconds <= 0 或超过缓冲长度时，返回缓冲里的全部样本。
func (a *App) TrafficHistory(seconds int, nodeID string) []TrafficSample {
	a.mu.RLock()
	defer a.mu.RUnlock()
	ring := a.traffic
	if nodeID != "" {
		h := a.trafficByNode[nodeID]
		if len(h.active) == h.count {
			ring = h.active
		} else {
			n := min(h.count, len(ring))
			if seconds > 0 {
				n = min(n, seconds)
			}
			out := make([]TrafficSample, n)
			j := len(h.active) - 1
			for i := n - 1; i >= 0; i-- {
				out[i].At = ring[len(ring)-n+i].At
				if j >= 0 && h.active[j].At == out[i].At {
					out[i] = h.active[j]
					j--
				}
			}
			return out
		}
	}
	n := len(ring)
	if seconds > 0 && seconds < n {
		n = seconds
	}
	out := make([]TrafficSample, n)
	copy(out, ring[len(ring)-n:])
	return out
}

// rollDayLocked 跨天时把"今日统计"清零。
func (a *App) rollDayLocked() {
	today := config.Today()
	if a.lastDay == "" {
		a.lastDay = today
	}
	if a.lastDay == today {
		return
	}
	for i := range a.cfg.Nodes {
		if a.cfg.Nodes[i].StatsDay != today {
			a.cfg.Nodes[i].StatsDay = today
			a.cfg.Nodes[i].UpBytes = 0
			a.cfg.Nodes[i].DownBytes = 0
		}
	}
	a.lastDay = today
	a.dirty = true
}

// persistStats 把统计落盘。force 为真时无视 dirty 标记。
func (a *App) persistStats(force bool) {
	a.mu.Lock()
	if !force && !a.dirty {
		a.mu.Unlock()
		return
	}
	a.dirty = false
	a.mu.Unlock()
	if err := a.Save(); err != nil {
		a.Logf("保存统计失败：%v", err)
	}
}

// ResetTodayStats 把指定节点（传空表示全部）的今日统计清零。
func (a *App) ResetTodayStats(ids []string) error {
	a.mu.Lock()
	check := ids
	if len(check) == 0 {
		check = make([]string, len(a.cfg.Nodes))
		for i, n := range a.cfg.Nodes {
			check[i] = n.ID
		}
	}
	if _, err := a.nodeIndexesLocked(check); err != nil {
		a.mu.Unlock()
		return err
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	for i := range a.cfg.Nodes {
		if len(want) == 0 || want[a.cfg.Nodes[i].ID] {
			a.cfg.Nodes[i].UpBytes = 0
			a.cfg.Nodes[i].DownBytes = 0
			a.cfg.Nodes[i].StatsDay = config.Today()
		}
	}
	a.mu.Unlock()
	a.emit(EventNodes, "")
	return a.Save()
}

// ------------------------------------------------------------------
// 格式化
// ------------------------------------------------------------------

// 流量单位表。用户要求"最小单位 KB，自动根据数字大小换算 MB GB TB PB"。
var byteUnits = []string{"KB", "MB", "GB", "TB", "PB"}

// FormatBytes 把字节数格式化成人类可读的字符串。
//
// 口径：1 KB = 1024 字节（和常见的网络工具一致）。
// 0 显示成 "0 KB" 而不是 "0 B"，因为界面上"最小单位是 KB"。
func FormatBytes(n int64) string {
	if n <= 0 {
		return "0 KB"
	}
	const unit = 1024
	// 先换算到 KB
	v := float64(n) / unit
	i := 0
	for v >= unit && i < len(byteUnits)-1 {
		v /= unit
		i++
	}
	if v >= 100 {
		return fmt.Sprintf("%.0f %s", v, byteUnits[i])
	}
	if v >= 10 {
		return fmt.Sprintf("%.1f %s", v, byteUnits[i])
	}
	return fmt.Sprintf("%.2f %s", v, byteUnits[i])
}

// FormatSpeed 格式化速度。
func FormatSpeed(mbps float64) string {
	if mbps <= 0 {
		return ""
	}
	if mbps >= 100 {
		return fmt.Sprintf("%.0f", mbps)
	}
	return fmt.Sprintf("%.2f", mbps)
}

// FormatLatency 格式化延迟。
func FormatLatency(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return fmt.Sprintf("%d", ms)
}

// TrimSpaceAll 去掉字符串里所有空白，供界面做"模糊匹配"前的归一化。
func TrimSpaceAll(s string) string {
	return strings.Join(strings.Fields(s), "")
}
