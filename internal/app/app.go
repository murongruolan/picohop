// Package app 是 PicoHop 的应用状态机：
// 持有配置、管理所有节点服务的生命周期、维护今日统计、对外广播事件。
//
// 它是界面层（desktop/）唯一需要打交道的对象 —— 界面不直接碰 proxy 包。
package app

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/murongruolan/picohop/internal/config"
	"github.com/murongruolan/picohop/internal/proxy"
)

// 节点运行状态。
const (
	StateRunning = "running"
	StateStopped = "stopped"
	StateError   = "error"
)

// 事件类型（广播给界面）。
const (
	EventLog      = "log"      // 一行日志
	EventNodes    = "nodes"    // 节点列表/状态变化，界面应重新拉取
	EventStats    = "stats"    // 流量统计刷新（高频，1 秒一次）
	EventNotify   = "notify"   // 通用通知（右上角弹出）
	EventTestDone = "testDone" // 某项测试完成
	// EventSubscriptions 是订阅本身变化（增删/改名/UA/间隔/更新完成后的元信息）。
	// 与 EventNodes 分开是因为两者刷新的东西不同：订阅改名不需要重画节点列表。
	// desktop 层是通用转发（见 api.go 的 Subscribe），所以这里加一条不用改那边。
	EventSubscriptions = "subscriptions"
)

// Event 是应用向外广播的事件。
type Event struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// App 是整个应用的运行体。
type App struct {
	mu              sync.RWMutex
	saveMu          sync.Mutex // Serialize config writes; acquire before mu.
	refreshSeq      uint64
	refreshRequests map[string]uint64 // Latest request per subscription; protected by mu.
	cfg             *config.Config
	cfgPath         string
	// Serialize changes that can rebuild listeners, independently of layout writes.
	listenerSettingsMu sync.Mutex

	// 每个节点一个监听服务，key 是节点 ID。
	servers map[string]*proxy.Server
	// Helper startup waits for the remote UDP handshake before publishing a listener.
	pendingHelpers map[string]*helperStart

	// globalPort 是「全局节点端口」这一个**独立**监听器的状态：
	// 它挂在全局节点上，但不属于上面那张 servers 表 —— 与节点自己的端口
	// 互不影响（关键：StopAll / RestartAll 都按 servers 走，所以"停止全部节点"
	// 或"改了前置整体重启"都不会顺手把这个口关掉或重置）。
	// 状态的推演与动作全部集中在 reconcileGlobalNodePort（见 globalport.go）。
	globalPort *globalPortState
	// globalPortMu 把「全局节点端口」的状态迁移串起来（见 globalport.go 里
	// reconcileGlobalNodePort 的注释：并发对齐会留下没人引用的孤儿监听器）。
	// 它必须在 a.mu **之前**获取（锁序：globalPortMu → a.mu），
	// 反过来的写法会与 reconcile 互相死锁。
	globalPortMu sync.Mutex

	// rulesPort 是「分流端口」（域名分流的规则入口）的状态。
	//
	// 它与上面两个监听口都**互相独立**：不在 servers 表里（所以"停止全部节点"
	// 不会顺手关掉它），也不挂在全局节点上。生命周期由 rulesport.go 的
	// reconcileRulesPort 一处推演。
	rulesPort *rulePortState
	// rulesPortMu 与 globalPortMu 同一个作用（串起状态迁移），
	// 锁序同样是 rulesPortMu → a.mu。
	rulesPortMu sync.Mutex

	// 最近一次启动失败的原因（按节点 ID）。
	errs map[string]string

	// 各节点最近一次探测到的出口 IP（按节点 ID，不落盘）。
	exitIPs map[string]string
	// 桌面端的出口 IP 地区查询，按 IP 合并；队列和缓存受 mu 保护。
	exitLocation *exitLocationState

	// 各节点最近一次**测速失败的原因**（按节点 ID，不落盘）。
	//
	// 【为什么要留它】失败时界面上只有"失败"两个字，而真正的原因（HTTP 403 /
	// 超时 / 域名解析失败 / TLS 握手失败）只写进了日志文件 —— 用户没有任何可行动
	// 的信息，只能来问。它随 NodeView 一起发给界面，让那两个字有得悬停
	// （见 NodeView.SpeedError）。与 exitIPs 一样不落盘：这是"这次运行里的最近一次"，
	// 不是配置。
	speedErrs map[string]string

	// 各节点最近一次**延迟失败的原因**（按节点 ID，不落盘），与 speedErrs 同款。
	//
	// 【为什么延迟这一列也要】改之前只有"速度"列有原因，而使用者遇到的另一半
	// 是"真连接延迟"失败（日志里只有 Go 的原始错误串，界面上只有"失败"）。
	// 两类失败对他的意义相同：都是"这个节点到底能不能用"的证据。存的是
	// tester.FailReason 出来的那句话（分类 + 原文），见 NodeView.LatencyError。
	latencyErrs map[string]string

	// ipInfoState 是「我的 IP 信息」的渐进快照（见 ipinfo_cache.go）。
	//
	// 【为什么在这里而不是让界面等接口】IP 取证要并行问三个站（每源 2.5 秒预算），
	// 直连式地等会让界面空白两秒多。用原子量存"此刻知道的最佳答案"，
	// 界面每一次拉取都立刻有值，后台取证完再覆盖。
	// 用 atomic.Pointer 而不是加进 a.mu：这条路径会在 HTTP 处理里被读，
	// 而取证 goroutine 每写一次快照都会走到它 —— 不去抢配置锁，避免无谓的耦合。
	ipInfoState atomic.Pointer[IPInfoState]
	// ipInfoFetching 保证同一时刻只有一轮本机 IP 取证在跑（见 startIPInfoRefresh）。
	ipInfoFetching atomic.Bool

	logger  *log.Logger
	logFile *os.File
	logs    *ringBuffer

	// logSink 负责"写文件 + 按大小轮转 + 按上限清理"，见 logfile.go。
	// 【为什么单独一个字段，而不是继续只留 logFile】轮转时换的是文件句柄，
	// 而 logger 攥着的是 Writer；sink 是那个能在内部换句柄的 Writer。
	logSink *logSink

	// logMaxMiB 是日志总占用上限（MiB）的**原子**快照，0 = 不清理。
	//
	// 【为什么不用 a.mu 保护它】轮转判断发生在 Logf 那条路径上，而 Logf 有可能
	// 在持有 a.mu 时被调用（改配置之后顺手记一行很容易写成那样）。一旦在 Logf 里
	// 回头去拿 a.mu，就是自锁死。而轮转判断又需要**现取**这个值（用户在设置里改完
	// 要立刻生效），所以用原子量：读它不加锁、也不会死锁。
	// 写入只有两处：New 与 SetSettings，见 setLogMaxMiB。
	logMaxMiB atomic.Int64

	// 统计基线：服务内部的计数是"本次运行累计"，
	// 用它的增量去累加"今日"统计，停掉再启动才不会重复计。
	//
	// 【key 是"采集键"而不是节点 ID】同一个节点可能同时有两条被采集的链路
	// （它自己的端口、以及「全局节点端口」），两条各自的计数器要各自算增量，
	// 混用同一个 key 会互相踩基线。节点的采集键就是它的 ID，
	// 全局节点端口的采集键带一个后缀（见 stats.go 的 statsSourcesLocked）。
	baseUp   map[string]int64
	baseDown map[string]int64

	// 最近一次每秒采样到的总速率（字节/秒）。
	// 用原子量是为了让 Summary() 这种"不加锁的读取"也能安全拿到最新值 ——
	// tickStats 每秒写一次，界面随时可能读。
	upRate   atomic.Int64
	downRate atomic.Int64

	// 连接表：活动连接与最近关闭的连接（"连接"视图用）。
	// 与网络日志一样单独一把锁 —— 它们都由转发的 goroutine 高频触发。
	connMu      sync.Mutex
	conns       map[uint64]ConnRecord
	closedConns []ConnRecord

	// 网络日志（我们自己的 handler 上报的连接流水）。
	// 单独一把锁：它由内核的日志回调高频写入，不该和主锁互相等。
	netLogMu  sync.Mutex
	netLog    []NetLogEntry
	netLogSeq int64

	// trafficByNode 是**按节点**的每秒速率历史（受 mu 保护）。
	//
	// 为什么要有它：流量统计的图可以切"看哪个节点"，只有一条总量曲线时那个下拉没有数据可画。
	// 空闲段只记长度，时间轴与总量共用。
	trafficByNode map[string]nodeHistory

	// traffic 是每秒速率的历史环形缓冲（受 mu 保护），给"流量统计"画图用。
	// 由 Socialticks 写入，见 TrafficHistory。
	traffic []TrafficSample

	dirty   bool // 统计改动是否需要落盘
	lastDay string

	subsMu sync.Mutex
	subs   []subscriber
	subSeq uint64

	closing  chan struct{}
	closeOne sync.Once

	// 测试任务的取消函数（同一时刻只允许一批测试在跑）。
	testMu      sync.Mutex
	testCancel  context.CancelFunc
	testRunning bool
	testDone    chan struct{}

	// realityConfirmed 记"这一轮测试里，哪些节点已经为 REALITY 认证失败做过一次
	// 确认拨号"（见 test.go 的 realityProbe）。受 realityConfirmedMu 保护。
	//
	// 【为什么按轮而不是永久】结论挂在这一次失败上就够了：下一轮测试重新测一遍，
	// 值不值得再拨一次由那时的结果决定。永久记住的话，用户改完开关（或服务端
	// 情况变了）之后重测就再也拿不到确认结论 —— 而"改完再测一次"正是这个提示
	// 引导他做的动作。
	realityConfirmed   map[string]bool
	realityConfirmedMu sync.Mutex

	// probeOverride / probeURL 只给测试用（生产路径恒为 nil / 空），
	// 见 test.go 里"测试用的接缝"那一段的说明。
	probeOverride func(ctx context.Context, network, addr string) (net.Conn, error)
	probeURL      string
}

// New 创建应用实例；cfg 为 nil 时从磁盘载入。
func New(cfgPath string) (*App, error) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, err
	}
	// 代理内核（mihomo）由 internal/engine 在 init 里注册给 proxy，
	// 所以这里不再需要"选内核"这一步：New 之后马上会有人调 AutoActivate，
	// 那时节点会直接走唯一的那个内核。
	a := &App{
		cfg:      cfg,
		cfgPath:  cfgPath,
		servers:  map[string]*proxy.Server{},
		errs:     map[string]string{},
		baseUp:   map[string]int64{},
		baseDown: map[string]int64{},
		// 预分配：1 秒一个样本，够 1 小时
		traffic:       make([]TrafficSample, 0, trafficHistorySeconds),
		trafficByNode: make(map[string]nodeHistory),
		conns:         make(map[uint64]ConnRecord),
		logs:          newRingBuffer(1000),
		closing:       make(chan struct{}),
		lastDay:       config.Today(),
		// 预建一张空表：runOneTest 可能被直接调用（没有 TestNodes 那一层），
		// 而向 nil map 写会 panic —— 这个包里的测试就是这么调的。
		realityConfirmed: map[string]bool{},
	}
	// 日志总占用上限取一份原子快照（见 logMaxMiB 字段的注释：轮转判断要现取，
	// 但又不能为此去拿 a.mu）。cfg 已经过 config.Load 的 normalize()，
	// 老配置里没有这个键时也已经是默认值。
	a.setLogMaxMiB(cfg.Settings.LogMaxMiB)

	// 【安全】先把数据目录收紧到"当前用户 + Administrators + SYSTEM"再往里写东西。
	//
	// 为什么卡在这个位置：data\ 里是**全套凭据**（config.json），而它默认建在仓库
	// 目录下、继承盘符根目录那条 `Authenticated Users:(M)` —— 同机任何一个本地用户
	// 都能读改。这里必须早于日志文件被创建：晚一步，picohop.log（里面有本机出口
	// IP 与节点别名）就会带着宽松的继承权限落盘。详见 config.EnsureDataDir。
	//
	// 失败不阻断启动（数据目录可能被指到 FAT/网络盘上，那里没有 NTFS ACL），
	// 但**绝不能静默**：stderr 与日志各留一条警告。
	hardenErr := config.EnsureDataDir()
	if hardenErr != nil {
		fmt.Fprintf(os.Stderr, "警告：数据目录权限没能收紧（%v），其他本地用户可能读到里面的凭据\n", hardenErr)
	}

	// 日志落盘：句柄、按大小轮转、按上限清理三件事都交给 logSink（见 logfile.go）。
	//
	// 【为什么落盘这条 log.Logger 不带自己的时间戳】行首的时间由 Logf 自己拼
	// （config.FormatLogTime 的三档格式）。再让 log 包加一个它自己的
	// "2009/11/10 23:00:00" 就是**同一行两个时间**，而且那个固定格式也不是
	// 我们要的三档。所以那边 flags 传 0、前缀传空，文件里落下的就是：
	//     12:08:14 正文
	// 文件打不开时会**自动退化**成只写 stderr（并在那里保留 LstdFlags），
	// 应用照常启动、代理照常转发 —— 日志坏掉不该让程序不能用。
	a.logSink, a.logger = newLogSinkFor(a.currentLogMaxMiB)
	if a.logSink.file != nil {
		a.logFile = a.logSink.file
	}
	if hardenErr != nil {
		a.logger.Printf("警告：数据目录权限没能收紧（%v）：其他本地用户可能读到 config.json 里的凭据", hardenErr)
	}

	a.rollDayLocked()
	go a.statsLoop()
	// 启动时顺手清一次很旧的轮转日志。
	//
	// 【为什么单独起 goroutine】清理要遍历目录、还要逐个删文件（Windows 上删文件
	// 可能因为被杀软/索引器占用而重试），放在启动路径上会拖慢启动 —— 而它一点也不急。
	// 先在**当前 goroutine**里把目录与阈值取好再交给 goroutine：这样测试里
	// 改了 PICOHOP_DATA_DIR 也不会出现"goroutine 读到的目录和测试想的不一样"。
	logDir := filepath.Dir(config.LogPath())
	go reapOldRotated(logDir, logStartupMaxAge)
	// 把"连接流水"接进网络日志缓冲。
	//
	// 数据源只有**我们自己的代理 handler**（proxy.ConnEvent）—— 它才知道"谁连了哪儿"。
	// 曾经还挂了内嵌 sing-box 的日志回调作为补充；sing-box 摘除后那条来源没有了，
	// 而它本来也只是补充（实测拿不到数据，原因见 docs/BOTTOM_PANEL.md）。
	//
	// 放在 app 这边注册，因为缓冲归 app 所有；handler 只提供进程级接收器。
	proxy.SetConnSink(a.trackConnEvent)

	return a, nil
}

// Close 停止所有服务并释放资源。
func (a *App) Close() {
	a.closeOne.Do(func() {
		close(a.closing)
		a.mu.RLock()
		defer a.mu.RUnlock()
		if a.exitLocation != nil {
			a.exitLocation.cancel()
		}
	})
	a.testMu.Lock()
	if a.testCancel != nil {
		a.testCancel()
	}
	done := a.testDone
	a.testMu.Unlock()
	if done != nil {
		<-done
	}
	a.StopAll()
	// 「全局节点端口」挂在 servers 之外，StopAll 不会碰它，必须在这里显式收掉：
	// 否则进程退出时那个监听口会一直挂到进程真的结束（GUI 版退出路径上还有
	// 系统代理要还原，中间那段时间它是"没人管但还在监听"的）。
	a.closeGlobalNodePort()
	// 「分流端口」同样在 servers 之外，而且它还额外握着一组出口隧道
	// （WireGuard 的收包协程、mihomo 的实例），更要显式收干净。
	a.closeRulesPort()
	a.persistStats(true)
	// 关句柄统一走 sink：轮转后 a.logFile 可能指向旧的那个文件，
	// 真正"现在开着的"句柄只有 sink 知道。
	if a.logSink != nil {
		a.logSink.close()
	}
	if a.logFile != nil {
		_ = a.logFile.Close()
	}
}

// ------------------------------------------------------------------
// 事件
// ------------------------------------------------------------------

type subscriber struct {
	id uint64
	fn func(Event)
}

// Subscribe 注册事件回调，返回取消函数。
//
// 【约定】回调必须**快速返回**，并且不允许再同步调用 App 的方法
// （事件可能在持有 App 内部锁时发出）。界面层只做"转发到前端"这件事。
func (a *App) Subscribe(fn func(Event)) func() {
	a.subsMu.Lock()
	a.subSeq++
	s := subscriber{id: a.subSeq, fn: fn}
	a.subs = append(a.subs, s)
	a.subsMu.Unlock()
	return func() {
		a.subsMu.Lock()
		for i, x := range a.subs {
			if x.id == s.id {
				a.subs = append(a.subs[:i], a.subs[i+1:]...)
				break
			}
		}
		a.subsMu.Unlock()
	}
}

func (a *App) emit(kind, text string) {
	a.subsMu.Lock()
	subs := make([]subscriber, len(a.subs))
	copy(subs, a.subs)
	a.subsMu.Unlock()
	for _, s := range subs {
		s.fn(Event{Kind: kind, Text: text})
	}
}

// Notify 给界面推一条通知。
//
// level 取 element-plus 的语义：primary / success / warning / info / error。
func (a *App) Notify(level, title, text string) {
	a.emit(EventNotify, encodeNotify(level, title, text))
}

// Logf 写日志并广播到界面。
//
// 【时间戳加在**这一层**，而不是界面】日志有两个去处：data\picohop.log
// 与界面的「日志」面板（GetLogs / EventLog 两条路都从这里出去）。在源头加，
// 两边自然一致；加在界面的话，用户从"打开日志文件"里拿到的还是没有时间的行，
// 跟界面里看到的两样 —— 而"对着界面上那一行去文件里搜"正是最常见的用法。
// 【只加这一次】界面**不许**再加一遍：BottomPanel 只是原样渲染取回的行
// （网络日志那一页才有自己的 fmtNetLine，那是另一个数据源）。
func (a *App) Logf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	// 行首时间与正文一起构成这一行的全部内容，所以文件与界面拿到的字符串完全相同。
	//
	// 【为什么用 timeNow() 而不是直接 time.Now()】它是本包自己的"现在"
	// （见 netlog.go 末尾），单测可以替换它，从而把三档边界钉死。
	// 传进去的两个时间是同一个读数：某一行属于哪一档，就是"相对写这一行的瞬间"算的。
	now := timeNow()
	line = config.LogTimePrefix(now, now) + line
	if a.logger != nil {
		a.logger.Println(line)
	}
	a.logs.add(line)
	a.emit(EventLog, line)
}

// Logs 返回界面日志面板要显示的最近若干行。
func (a *App) Logs() []string { return a.logs.snapshot() }

// ClearLogs 清空界面显示的那份日志（内存环形缓冲）。
//
// 【为什么只清内存、不动文件】这两份东西的用途完全不同：界面那份是"我刚刚看到的
// 那些行"，用户想清掉往往只是想重新看；而 data\picohop.log 是**取证材料** ——
// 出问题之后要拿去查的，随手清掉等于把证据删了。所以这个接口只清内存，
// 文件要继续增长、继续按大小轮转（见 logfile.go）。
func (a *App) ClearLogs() {
	a.logs.clear()
}

// setLogMaxMiB 记录日志总占用上限（MiB）。负数当 0（不清理）处理。
func (a *App) setLogMaxMiB(mib int) {
	if mib < 0 {
		mib = 0
	}
	a.logMaxMiB.Store(int64(mib))
}

// currentLogMaxMiB 返回日志总占用上限（MiB），0 = 不清理。
//
// 传给 logSink 当作"轮转文件最多留几个"的取数函数：每次轮转现取，
// 用户改完设置不用重启就生效。
func (a *App) currentLogMaxMiB() int { return int(a.logMaxMiB.Load()) }

// ------------------------------------------------------------------
// 配置访问
// ------------------------------------------------------------------

// ConfigPath 返回配置文件路径。
func (a *App) ConfigPath() string { return a.cfgPath }

// Save 把当前配置落盘。
func (a *App) Save() error {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	// 【锁内序列化，锁外落盘】
	// 原先这里是 `cfg := a.cfg`（只是复制指针）然后就放锁、跑到锁外 json.Marshal ——
	// 而每秒的统计协程持写锁改 UpBytes/DownBytes，两者并发读写同一份数据。
	// 现在：持 RLock 只做便宜的 cpu 序列化，磁盘 I/O 放到锁外做（不长时间占锁）。
	a.mu.RLock()
	data, err := a.cfg.Encode()
	path := a.cfgPath
	a.mu.RUnlock()
	if err != nil {
		return err
	}
	return config.WriteAtomic(path, data)
}

// Validate 返回当前配置的全部问题。
//
// 【这是读路径：持 RLock 就够了，但也要求 config.Validate **一行都不许写配置**】
// 以前 config.Validate 会在锁内就地补节点 ID / 协议 / 监听地址 —— 而 RLock 允许
// 多个读者同时进入，于是"点一下校验"会和并发的读者（节点列表、每秒统计、
// Save 时的序列化）对同一份 Nodes 一读一写，是实实在在的 data race。
// 现在补默认值全部挪到了显式写入路径（config.Load 的 normalize()、
// AddNode / UpdateNode 里的 NormalizeNode），config.Validate 只读，这里才敢用 RLock。
// 【后人注意】谁要是再往 Validate 里加回写语句，必须同时把这里换成 a.mu.Lock()；
// 更正确的做法是继续留在写入路径里补。
func (a *App) Validate() []config.Issue {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg.Validate()
}

// Front 返回全局前置代理配置副本。
func (a *App) Front() config.Front {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg.Front
}

// Settings 返回全局设置副本。
func (a *App) Settings() config.Settings {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg.Settings
}

// SetFront restarts only running listeners whose first hop uses the global front.
func (a *App) SetFront(f config.Front) error {
	a.listenerSettingsMu.Lock()
	defer a.listenerSettingsMu.Unlock()
	var old config.Front
	changed, err := a.savePreferences(func(next *config.Config) bool {
		old = next.Front
		next.Front = f
		return old != f
	})
	if err != nil || !changed {
		return err
	}
	a.Logf("全局前置代理已更新：%s", f.Describe())
	if effectiveFront(old) != effectiveFront(f) {
		a.mu.RLock()
		var ids []string
		for _, n := range a.cfg.Nodes {
			if n.UsesGlobalFront() && a.nodeRunningLocked(n.ID) {
				ids = append(ids, n.ID)
			}
		}
		a.mu.RUnlock()
		if failed := a.restartRunningNodes(ids); len(failed) > 0 {
			a.Notify("error", "前置已保存，但部分节点重启失败", strings.Join(failed, "\n"))
		}
		a.syncGlobalNodePort()
		a.syncRulesPort()
	}
	a.emit(EventNodes, "")
	return nil
}

// SetSettings updates behavior settings. Bottom panel preferences have their own writer.
func (a *App) SetSettings(s config.Settings) error {
	a.listenerSettingsMu.Lock()
	defer a.listenerSettingsMu.Unlock()
	var old config.Settings
	if _, err := a.savePreferences(func(next *config.Config) bool {
		old = next.Settings
		s.BottomPanelView = old.BottomPanelView
		s.BottomPanelHeight = old.BottomPanelHeight
		s.BottomPanelOpen = old.BottomPanelOpen
		next.Settings = s
		return true
	}); err != nil {
		return err
	}
	// 日志上限也要跟着更新：轮转判断读的是那个原子快照，不更新的话
	// "改完设置不重启不生效"，而用户改它的目的恰恰是马上少占点磁盘。
	a.setLogMaxMiB(s.LogMaxMiB)
	if nodeListenerSettingsChanged(old, s) {
		a.Logf("节点监听设置已变更，重启活动节点")
		a.RestartAll()
	}
	// Independent ports reconcile against their own runtime settings.
	a.syncGlobalNodePort()
	a.syncRulesPort()
	a.emit(EventNodes, "")
	return nil
}

func nodeListenerSettingsChanged(old, next config.Settings) bool {
	return old.AllowLan != next.AllowLan || old.IdleTimeout() != next.IdleTimeout() ||
		proxyOptionsFrom(old) != proxyOptionsFrom(next)
}

// SaveBottomPanelPrefs persists only layout state, without reapplying listeners or shortcuts.
func (a *App) SaveBottomPanelPrefs(view string, height int, open bool) error {
	switch view {
	case "traffic", "network", "logs", "sites", "connections":
	default:
		return fmt.Errorf("无效的底部页签")
	}
	if height < 120 || height > 640 {
		return fmt.Errorf("底部面板高度须为 120–640")
	}
	_, err := a.savePreferences(func(next *config.Config) bool {
		s := &next.Settings
		if s.BottomPanelView == view && s.BottomPanelHeight == height && s.BottomPanelOpen == open {
			return false
		}
		s.BottomPanelView, s.BottomPanelHeight, s.BottomPanelOpen = view, height, open
		return true
	})
	return err
}

// savePreferences changes only Settings and Front, publishing after a successful write.
func (a *App) savePreferences(edit func(*config.Config) bool) (bool, error) {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	next := *a.cfg
	if !edit(&next) {
		return false, nil
	}
	data, err := next.Encode()
	if err == nil {
		err = config.WriteAtomic(a.cfgPath, data)
	}
	if err != nil {
		return false, err
	}
	a.cfg.Settings, a.cfg.Front = next.Settings, next.Front
	return true, nil
}

// proxyOptions 把全局设置里的两个"运行时安全策略"换算成 proxy.Options。
//
// 【为什么不把这两项塞进 config.Node】Node 是用户的持久化资产（会写进
// data\config.json、会随分享链接导入导出），而这两个开关是"这台机器上这一轮
// 进程怎么放行"的策略，与节点本身无关。所以只在构造监听器时传进去。
func (a *App) proxyOptions() proxy.Options {
	return proxyOptionsFrom(a.Settings())
}

// proxyOptionsFrom 是给"已经持有配置、不能再拿锁"的调用点用的纯函数版本
// （例如 rulesport 的 reconcile：那里持有写锁）。
func proxyOptionsFrom(s config.Settings) proxy.Options {
	return proxy.Options{
		AllowLanAnonymous: s.AllowLanAnonymous,
		ExemptLoopback:    s.LanAuthExemptLoopback,
	}
}

// syncGlobalNodePort 是「全局节点端口」在**后台**做一次状态对齐（见 globalport.go）。
//
// 【为什么放到 goroutine 里】起一个监听器要建出口链路（重协议节点会在这里握手、
// 拉内核实例），是几秒级的慢动作；而它的调用点全都在"用户刚点了什么"的路径上
// （保存设置、激活/停止节点、删节点）。同步做就等于让界面等它 ——
// 与节点自己的 startNode 是同一个取舍，那里也是放锁之后才做。
//
// 【为什么先看 closing】对齐是异步的，而它的调用点可能正好在退出流程里
// （最后一刻保存设置、或界面在收尾时又触发了一次）。不看这一位的话，
// 一个排在队列里的对齐会在 closeGlobalNodePort 之后把监听器**重新**建起来
// —— 进程带着一个没人管的监听口退出（测试 TestGlobalNodePortClosedWithApp
// 抓到的就是这个时序：Close 之后端口仍被占着）。
//
// 【为什么只调一处就够了】所有调用点都只是"条件可能变了"的信号，
// 真正的判断集中在 reconcileGlobalNodePort 里（幂等，重复调用无副作用）。
func (a *App) syncGlobalNodePort() {
	select {
	case <-a.closing:
		// 已经在退出：不要再起任何东西。Close 里会把在跑的那个收掉。
		return
	default:
	}
	go a.reconcileGlobalNodePort()
}

// ------------------------------------------------------------------
// 内部工具
// ------------------------------------------------------------------

// indexOfLocked 返回节点下标（调用方需持锁）。
func (a *App) indexOfLocked(id string) int { return a.cfg.Index(id) }

// serverOf 返回正在运行的节点服务。
func (a *App) serverOf(id string) *proxy.Server {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.servers[id]
}

// describeFront 返回某节点前置的可读描述。
func (a *App) describeFrontLocked(n config.Node) string {
	switch n.FrontKind() {
	case config.FrontDirect:
		return "直连"
	case config.FrontGlobal:
		return "全局前置 · " + a.cfg.Front.Describe()
	default:
		if idx := a.cfg.Index(n.FrontNodeID()); idx >= 0 {
			p := a.cfg.Nodes[idx]
			return fmt.Sprintf("节点「%s」· SOCKS5 127.0.0.1:%d", p.Name, p.ListenPort)
		}
		return "前置节点缺失"
	}
}

// sleepCtx 是可被关闭信号打断的等待。
func (a *App) sleepCtx(d time.Duration) bool {
	select {
	case <-a.closing:
		return false
	case <-time.After(d):
		return true
	}
}

// trimAll 去掉所有空白（用于解析用户输入时容错）。
func trimAll(s string) string {
	return strings.Join(strings.Fields(s), "")
}

// ------------------------------------------------------------------
// 环形日志缓冲
// ------------------------------------------------------------------

type ringBuffer struct {
	mu   sync.Mutex
	data []string
	next int
	full bool
}

func newRingBuffer(capacity int) *ringBuffer {
	return &ringBuffer{data: make([]string, capacity)}
}

func (r *ringBuffer) add(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.data[r.next] = line
	r.next = (r.next + 1) % len(r.data)
	if r.next == 0 {
		r.full = true
	}
}

func (r *ringBuffer) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.full {
		out := make([]string, r.next)
		copy(out, r.data[:r.next])
		return out
	}
	out := make([]string, 0, len(r.data))
	out = append(out, r.data[r.next:]...)
	out = append(out, r.data[:r.next]...)
	return out
}

// clear 清空缓冲。
//
// 【为什么连 next / full 一起归零】清空不只是"把里面的字符串丢掉"：读的时候
// 是按 next 与 full 决定从哪一格开始读的。只清内容不重置这两个游标，
// snapshot() 会从**旧位置**读起，于是"点了清空，界面上还剩几行"。
//
// 用 make 换一个新的空切片，而不是逐个置空字符串：后者底层数组里那些已经取走的
// 字符串仍然被引用着（长度不变、下一次 add 才会逐个覆盖），而清空的语义就是
// 立即归还。
func (r *ringBuffer) clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.data = make([]string, len(r.data))
	r.next = 0
	r.full = false
}

// encodeNotify 把通知编码成一段文本传给前端。
//
// 用 NUL 分隔是为了让前端一次 split 就能拿到三段，
// 避免为了一个通知定义一整个结构体再序列化。
func encodeNotify(level, title, text string) string {
	if level == "" {
		level = "info"
	}
	return level + "\x00" + title + "\x00" + text
}
