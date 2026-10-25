package app

import (
	"context"
	"time"
)

// ------------------------------------------------------------------
// 本机 IP 的渐进状态缓存
// ------------------------------------------------------------------
//
// 【为什么需要一个缓存层，而不是让界面直接等 FetchIPInfo】
// 界面（SiteTestView）现在是**拉取式**的：api.getIPInfo() → 后端 GetIPInfo，
// 前端自己的节奏是挂载时拉一次、之后每 300 秒按倒计时再拉一次（外加刷新按钮）。
// 没有事件推送，这个面板也没有订阅任何事件。
//
// 把 FetchIPInfo 直接挂在 GetIPInfo 上会有两个毛病：
//
//	1. 慢的源会**阻塞**这次 RPC 两秒多 —— 界面在这段时间里是空的；
//	2. 拉取是"一次一个结果"，中间态（第一个源已经到了）根本没机会被看到。
//
// 所以后端自己记住进度：GetIPInfo 永远**立刻**返回"我此刻知道的最佳答案"，
// 同时在后台把三个源跑完、边跑边更新这份答案。界面下一次拉取就能看到更准的值 ——
// 这就是"任意一个源返回就先让界面有数据"，而且前端一行都不用改。
//
// 【代价说清楚】前端 300 秒的节奏不会因此变快：一次取证（最慢的源 2.5 秒出局、
// 详情再几百毫秒）的中间态，界面要等到下一次拉取才会看见。
// 也就是说"首屏有值"靠的是这个缓存，而不是靠前端更勤快地拉。

// ipDetailTemplate 是"把无头取证（FetchIPInfo）的详情指到哪"的**测试专用覆盖**。
//
// 【为什么要它】生产路径一处都不读它：后台取证走 a.detailTemplate()
// （配置优先、空则内置默认）。但唯独"后台取证"是 a 自己发起的 goroutine，
// 界面那条 300 秒的路径没法插一个假站进去 —— 不覆盖就只能在单测里真请求
// ipinfo.io。所以留这一个包级变量，测试把它指到 httptest 假站，生产恒为空。
var ipDetailTemplate = ""

// IPInfoState 是"我此刻知道的最佳答案"+取证进度。
type IPInfoState struct {
	Info IPInfo `json:"info"`
	// Done 为真表示这一轮三个源都已出结论（详情可能仍在路上）。
	Done bool `json:"done"`
	// Probed 为真表示已经有至少一个源答过（用来区分"刚起的空壳"与"查过但没结果"）。
	Probed bool `json:"probed"`
	// StartedAt 是本轮取证的开始时间（判断该不该重取）。
	StartedAt time.Time `json:"startedAt"`
	// At 是本份快照被写下的时间（界面可以用来判断新鲜度）。
	At time.Time `json:"at"`
}

// IPInfoState 返回当前的本机 IP 快照，并保证后台有一轮取证在跑。
//
// 语义固定为"立刻返回 + 需要时后台再取"，调用方不必（也无法）等待网络：
// 这正是渐进显示能落地的前提 —— 界面任何一次拉取都拿得到东西。
func (a *App) IPInfoState() IPInfoState {
	if a == nil {
		return IPInfoState{}
	}
	st := a.loadIPInfoState()
	if !ipInfoNeedNewRound(st, time.Now()) {
		return st
	}
	a.startIPInfoRefresh()
	// 【关键】不等待：后台那轮会在有结果时覆盖状态，
	// 调用方下一次拉取就能看到（这就是"渐进"的全部机制）。
	return st
}

// RefreshIPInfo 强制起一轮新的取证（界面的"刷新"按钮走这条路时用）。
//
// 与 IPInfoState 的区别：它不满足于返回新鲜缓存，而是要求"重新去问三个源"。
// 仍然不阻塞：先把现有答案交出去，新的结论随后写回缓存。
func (a *App) RefreshIPInfo() IPInfoState {
	if a == nil {
		return IPInfoState{}
	}
	a.startIPInfoRefresh()
	return a.loadIPInfoState()
}

// ipInfoNeedNewRound 判定"这一份快照值不值得再起一轮取证"。
//
// 【为什么要单独一个判定，而不是看 Probed】界面为了让"IP 先出来、详情后到"
// 看得见，首次进入面板时会短轮询若干次（见 SiteTestView 的 loadInfoProgressive）。
// 中间态里"某个源已经答了、但还没定出可用 IP"（Probed=true、IP 为空）是**正常
// 的在途状态**：最慢的那个源要到 ipSourceTimeout 才出局，此刻重启一轮只会让它
// 被取消重来。所以判定只看两件事：
//
//   - 还没收口（!Done）→ 这一轮正在跑，不需要新的一轮；
//   - 已收口（Done）→ 这是一个完整结论（哪怕结论是"全失败"），TTL 之内不必再问，
//     超过 TTL 才重取（与前端 300 秒的刷新技术上对齐）。
//
// 从没取过（StartedAt 为零）当然要取。
func ipInfoNeedNewRound(st IPInfoState, now time.Time) bool {
	if st.StartedAt.IsZero() {
		return true
	}
	if !st.Done {
		return false
	}
	return now.Sub(st.StartedAt) > ipInfoCacheTTL
}

// ipInfoStale 判定"这份快照该不该重取"（= 什么时候算过期）。
//
// 三种情况都算过期：
//   - 从没取过（零值）；
//   - 已经收口但超过 TTL（与前端 300 秒的刷新技术上对齐）；
//   - 收口了但一个 IP 都没定出来（全失败）也一样等 TTL 再重试，
//     否则界面每次短轮询都会把三个源重新打一遍。
//
// 还有一道最小触发间隔（见 startIPInfoRefresh）只拦"重复触发"：
// 用户连点刷新时不会把三个源打一串，但首次取证不受影响。
//
// 规则本体在 ipInfoNeedNewRound（唯一一份），这里只是换个措辞。
func ipInfoStale(st IPInfoState, now time.Time) bool {
	return ipInfoNeedNewRound(st, now)
}

// loadIPInfoState 读快照（指针型原子量的读法统一收在这里）。
func (a *App) loadIPInfoState() IPInfoState {
	if p := a.ipInfoState.Load(); p != nil {
		return *p
	}
	return IPInfoState{}
}

// storeIPInfoState 写快照。
func (a *App) storeIPInfoState(st IPInfoState) {
	a.ipInfoState.Store(&st)
}

// startIPInfoRefresh 在需要时起一轮后台取证；已经有一轮在跑就直接返回。
//
// CompareAndSwap 是"同一时刻只有一轮取证"的第一道保证：界面可能因为重绘
// 连发几次 RPC，没有它就会同时打三份请求出去。
func (a *App) startIPInfoRefresh() {
	now := time.Now()
	// 已经有一轮在跑就绝不叠加第二轮。这一道闸现在只有"刷新按钮"这条路径会用上
	// （界面那条短轮询路径已经被 ipInfoNeedNewRound 挡在门外），但连点刷新是真实
	// 存在的：没有它，用户连点几下就会同时打出去几份三源取证。
	// CompareAndSwap(false,true) 也挡不住"同一瞬间的并发调用"之外的情形。
	if a.ipInfoFetching.CompareAndSwap(true, true) {
		return
	}
	if !a.ipInfoFetching.CompareAndSwap(false, true) {
		return
	}
	// 最小触发间隔：刚取过就不重复取（但首次一定取，见 IPInfoState 的过期判定）。
	if st := a.loadIPInfoState(); !st.StartedAt.IsZero() && now.Sub(st.StartedAt) < ipInfoMinTriggerGap {
		a.ipInfoFetching.Store(false)
		return
	}
	// 先落一个"正在取"的空壳：StartedAt 从这里算起（一轮只有一个开始时间），
	// 同时让后续的 IPInfoState 知道"新一轮已经开始了"，不会重复触发。
	a.storeIPInfoState(IPInfoState{StartedAt: now, At: now})
	go a.runIPInfoRefresh(now)
}

// runIPInfoRefresh 跑一轮取证，把中间态与最终态写进缓存。
//
// 三代渐进都落在这里：
//
//	第一个源到达 → onProgress 写中间态（界面此时就有 IP 了）
//	三个源收齐   → onFinal 写最终态（共识/降级把 IP 修正到最终值）
//	该 IP 的详情  → 也在最终态里（用于补地区/经纬度；拿不到就记 DetailErr）
//
// 【为什么 IP 只取一次】两个回调分工明确：onProgress 负责"先有值"，
// onFinal 负责"最终值（含详情）"。所以这里绝不会为了一份详情去重跑三个源。
//
// 【为什么详情不算进 Done】Done 的含义是"三个源的结论已经出来"。
// 详情只影响地区那几列，把它算进 Done 会让"IP 已定"被误判成"还在查"。
func (a *App) runIPInfoRefresh(startedAt time.Time) {
	// 用 Background 而不是触发它的那次请求的 ctx：这轮取证的生命周期
	// **独立于**那次 RPC。否则界面切走/组件卸载导致的 RPC 结束会把取证
	// 连带取消，缓存就永远停在半路。
	ctx, cancel := context.WithTimeout(context.Background(), 2*ipSourceTimeout+ipDetailTimeout)
	defer cancel()

	var final IPInfo
	// 详情模板必须走**配置**（Settings.IPInfoURL）：这条后台路径以前漏传了模板，
	// 结果是"配置里填的详情接口在界面上永远不生效" —— 而它恰恰是用户唯一的
	// 覆盖入口。测试用 ipDetailTemplate 覆盖，生产为空即用配置/内置默认。
	detailTmpl := a.detailTemplate()
	if ipDetailTemplate != "" {
		detailTmpl = ipDetailTemplate
	}
	a.fetchIPInfo(ctx,
		// 中间态：只有"第一个源到达"（以及之后 IP 被修正）时才会被调用。
		// 写进缓存后，界面下一次拉取就能拿到"先到先得"的那个值。
		func(snap IPInfo) {
			a.storeIPInfoState(IPInfoState{
				Info:      snap,
				Done:      false, // 三个源还没收齐
				Probed:    true,  // 至少有一个源答过了
				StartedAt: startedAt,
				At:        time.Now(),
			})
		},
		// 最终态：三个源与详情都已处理完。
		func(snap IPInfo) { final = snap },
		defaultIPSources, detailTmpl, nil)

	a.storeIPInfoState(IPInfoState{
		Info:      final,
		Done:      true,
		Probed:    true,
		StartedAt: startedAt,
		At:        time.Now(),
	})
	a.ipInfoFetching.Store(false)
}
