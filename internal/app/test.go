package app

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/murongruolan/picohop/internal/config"
	"github.com/murongruolan/picohop/internal/proxy"
	"github.com/murongruolan/picohop/internal/tester"
)

// 可执行的测试种类（与主流客户端的右键菜单对齐）。
const (
	TestTCP   = "tcp"   // TCP 延迟：直连服务器地址做一次握手
	TestReal  = "real"  // 真连接延迟：走完整链路请求一次 generate_204
	TestSpeed = "speed" // 速度：走完整链路下载若干秒
	TestExit  = "exit"  // 出口 IP：走完整链路查一次出口 IP
)

// TestNodes 对若干节点执行指定测试。
//
// 测试全部在后台跑，结果写回节点配置（延迟/速度）并广播事件；
// 同一时刻只允许一批测试在跑，避免把带宽和 CPU 互相打满导致数据失真。
func (a *App) TestNodes(ids []string, kind string) error {
	if len(ids) == 0 {
		return fmt.Errorf("请先选择要测试的节点")
	}
	switch kind {
	case TestTCP, TestReal, TestSpeed, TestExit:
	default:
		return fmt.Errorf("未知的测试类型 %q", kind)
	}

	a.testMu.Lock()
	if a.testRunning {
		a.testMu.Unlock()
		return fmt.Errorf("已有测试任务正在进行，请等它结束或先停止")
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.testCancel = cancel
	a.testRunning = true
	a.testMu.Unlock()

	// 把节点快照出来，测试期间用户改了配置也不影响本次结果。
	type job struct {
		node config.Node
	}
	jobs := make([]job, 0, len(ids))
	for _, id := range ids {
		if n, ok := a.GetNode(id); ok {
			jobs = append(jobs, job{node: n})
		}
	}

	conc := a.Settings().TestConcurrency
	if conc < 1 {
		conc = 8
	}

	go func() {
		defer func() {
			a.testMu.Lock()
			a.testRunning = false
			a.testCancel = nil
			a.testMu.Unlock()
			a.persistStats(true)
			a.emit(EventNodes, "")
		}()

		a.Logf("开始测试：%s（%d 个节点，并发 %d）", testLabel(kind), len(jobs), conc)

		sem := make(chan struct{}, conc)
		var wg sync.WaitGroup
		// 【这个 label 不是装饰，别删】裸 `break` 只跳出它所在的那个 select，
		// for 会**继续**把剩下的节点一个个派发出去：ctx 已经取消，这些测试必然
		// 失败，却仍会被 updateTest 写成"连不上 + 延迟清零" —— 用户点了"停止"，
		// 结果反而把没测的节点全判成了无效项（审查 #14）。必须 break 到 label，
		// 一次结束整轮派发。
		//
		// 取消检查合并进"等并发额度"这一句（用 select 而不是裸 `sem <- ...`）：
		// 额度满时循环正是阻塞在这里，取消后不该再多跑一个节点。
	dispatch:
		for i, j := range jobs {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				a.Logf("测试已取消：不再派发剩余 %d 个节点", len(jobs)-i)
				break dispatch
			}
			wg.Add(1)
			go func(n config.Node) {
				defer wg.Done()
				defer func() { <-sem }()
				// 【必须写在 defer 里】recover() 只有被 defer 的函数**直接**调用才有效；
				// 写在 goroutine 体里恒返回 nil —— 那样单个节点 panic 会带走整个进程（GUI 直接消失）。
				defer func() {
					if r := recover(); r != nil {
						a.Logf("测试「%s」时发生异常：%v", n.Name, r)
					}
				}()
				a.runOneTest(ctx, n, kind)
			}(j.node)
		}
		wg.Wait()
		cancel()
	}()

	return nil
}

// CancelTests 停止当前测试任务。
func (a *App) CancelTests() {
	a.testMu.Lock()
	cancel := a.testCancel
	running := a.testRunning
	a.testMu.Unlock()
	if running && cancel != nil {
		cancel()
		a.Notify("warning", "已停止测试", "当前测试任务已被取消")
	}
}

// Testing 返回是否正在测试。
func (a *App) Testing() bool {
	a.testMu.Lock()
	defer a.testMu.Unlock()
	return a.testRunning
}

// formatMsList 把取样列表格式化成 "1090/210/205 ms" 这样一行，供日志使用。
func formatMsList(ds []time.Duration) string {
	parts := make([]string, 0, len(ds))
	for _, d := range ds {
		parts = append(parts, fmt.Sprintf("%d", d.Milliseconds()))
	}
	return strings.Join(parts, "/") + " ms"
}

func testLabel(kind string) string {
	switch kind {
	case TestTCP:
		return "TCP 延迟"
	case TestReal:
		return "真连接延迟"
	case TestSpeed:
		return "速度"
	case TestExit:
		return "出口 IP"
	default:
		return kind
	}
}

// runOneTest 执行单个节点的一项测试，并把结果写回配置。
func (a *App) runOneTest(ctx context.Context, n config.Node, kind string) {
	s := a.Settings()

	// 【为什么写回要包一层】测试被取消（用户点"停止"）之后，链路上的一切都会
	// 立刻失败（TCP 握手拿到的是 context canceled），但那**不是节点的结论**：
	// 原样写回会把节点标成"连不上" —— 紧接着「移除测试无效项」就会删掉它 ——
	// 同时把已经测出来的延迟/速度用 0 覆盖。所以取消后一律不写：宁可不写，
	// 也不能写错（审查 #14）。
	//
	// 【判据是 ctx.Err()，不是"这次测试失败了"】失败路径里本来就有一部分是
	// "记成功/清结论"（真连接、测速、出口 IP 失败时不代表节点不可用，见各分支
	// 注释）；只有"取消"才是整批结果作废的信号，别把两者混起来。
	//
	// m 里的 ok 由调用方显式给出"本次到底有没有测出数值"：失败路径统一传零值
	// （m.ok == false），updateTest 据此**保留上次的有效数值**而不是写 0（审查 #19）。
	write := func(unreachable bool, m measured) {
		a.writeTestResult(ctx, n.ID, kind, unreachable, m)
	}

	switch kind {
	case TestTCP:
		timeout := time.Duration(s.TCPTestTimeoutMs) * time.Millisecond
		start := time.Now()
		d, err := tester.TCPPing(ctx, n.Server, n.Port, timeout)
		if err != nil {
			// 【为什么日志里要与界面同一句话】以前日志是 Go 的原始错误、界面是
			// 光秃秃的"失败"，两边都读不出重点。tester.FailReason 同时给出
			// 分类与原文，两边用同一个函数就不会各说各话。
			reason, raw := tester.FailReason(err)
			a.Logf("「%s」TCP 延迟测试失败（%s）：%s", n.Name, reason, raw)
			write(true, measured{errText: reason + "：" + raw})
			return
		}
		a.Logf("「%s」TCP 延迟 %d ms（%d ms 内完成）", n.Name, d.Milliseconds(), time.Since(start).Milliseconds())
		write(false, measured{ok: true, ms: d.Milliseconds()})
		return
	}

	// 其余三种都要真正把链路建起来
	chain, err := a.openTestChain(ctx, n)
	if err != nil {
		// 链路建不起来有两种：本机前置不通（与节点无关）、节点的协议/凭据不对。
		// 分类照样给出来，用户至少能分辨"是我的前置炸了"还是"这个节点废了"。
		reason, raw := tester.FailReason(err)
		a.Logf("「%s」%s测试失败（无法建立链路，%s）：%s", n.Name, testLabel(kind), reason, raw)
		write(true, measured{errText: "无法建立链路（" + reason + "）：" + raw})
		return
	}
	defer chain.Close()

	dial := func(c context.Context, network, addr string) (net.Conn, error) {
		return chain.Dial(c, network, addr)
	}

	switch kind {
	case TestReal:
		url := s.RealTestURL
		if strings.TrimSpace(url) == "" {
			url = config.DefaultRealTestURL
		}
		// 取样次数：0 表示用默认值（老配置没有这个字段）。
		attempts := s.RealTestAttempts
		if attempts < 1 {
			attempts = config.DefaultRealTestAttempts
		}
		// 15s：真连接要经前置 + 节点协议握手（REALITY 之类还要 uTLS）再打到目标站点，
		// 冷连接几秒是常态；套用 TCP 那个 5s 设置会把能用的节点判成失败，所以单独给值。
		d, samples, err := tester.RealPingDetail(ctx, dial, url, attempts, 15*time.Second)
		if err == nil {
			ds := make([]time.Duration, 0, len(samples))
			for _, sm := range samples {
				ds = append(ds, sm.Elapsed)
			}
			// 第一份样本是冷连接（含建链与 TLS），是"第一次打开网页"的真实代价；
			// 结果取全部样本里的最小值（隧道建好之后一次往返），与主流客户端同口径。
			// 后面那截"建链 N 次 / M ms"专门用来判断数字是不是被建链拉平的：
			// 第 2 份样本若显示"建链 0 次"，说明连接复用成立，剩下的差异只能来自
			// 测试地址与端点远近；若每次都显示"建链 1 次"，说明每份样本都在重新建链。
			a.Logf("「%s」真连接延迟取样 %s（冷连接 %d ms，取最小 %d ms；%s）",
				n.Name, formatMsList(ds), samples[0].Elapsed.Milliseconds(), d.Milliseconds(),
				tester.DialSummary(samples))
		}
		if err != nil {
			reason, raw := tester.FailReason(err)
			a.Logf("「%s」真连接延迟测试失败（%s）：%s", n.Name, reason, raw)
			// 链路已经建起来了 —— 请求失败说明不了节点无效（可能是目标站点
			// 不可达/被墙），所以这里记"不算无效"，把之前可能的失败结论清掉。
			// 但**没有测出数值**，因此不碰 RealMs：上一次测出来的延迟要留着，
			// 只是标记成"最近一次延迟测试没测出数值"（审查 #19）。
			//
			// 原因照样交给界面（NodeView.LatencyError）：与测速那一路同一套。
			write(false, measured{errText: reason + "：" + raw})
			return
		}
		a.Logf("「%s」真连接延迟 %d ms", n.Name, d.Milliseconds())
		write(false, measured{ok: true, ms: d.Milliseconds()})

	case TestSpeed:
		// 测速这一项拆成独立方法：它多了一段"配置的地址被 4xx 拒绝时改用默认
		// 地址再试一次"的兜底，而兜底的分支只有用假服务器才测得动
		// （runOneTest 在 switch 之前就已经建了一条真实链路，喂不进假服务器）。
		// 见 speedTestRun / speedTestWith。
		a.speedTestRun(ctx, n, dial, s, config.DefaultSpeedTestURL)

	case TestExit:
		res := tester.FetchIP(ctx, dial, "https://api.ipify.org?format=json", n.Name)
		if !res.OK {
			reason, raw := tester.FailReason(res.Err)
			a.Logf("「%s」出口 IP 探测失败（%s）：%s", n.Name, reason, raw)
			// 同上：出口 IP 查不到 ≠ 节点不可用（查询服务本身也可能不通）。
			write(false, measured{})
			return
		}
		a.Logf("「%s」出口 IP = %s（%d ms）", n.Name, res.IP, res.Latency.Milliseconds())
		write(false, measured{ok: true, exitIP: res.IP})
	}
}

// writeTestResult 是 runOneTest 里那个 write 闭包的等价物，供拆出去的动作复用。
//
// 【取消后一律不写】理由见 runOneTest 开头那段注释（审查 #14）：用户点"停止"之后
// 链路上的一切都会立刻失败，但那不是节点的结论 —— 写回去会把节点标成"连不上"
// （随后被「移除测试无效项」删掉），还会把已经测出来的数值覆盖掉。
func (a *App) writeTestResult(ctx context.Context, id, kind string, unreachable bool, m measured) {
	if ctx.Err() != nil {
		return
	}
	a.updateTest(id, kind, unreachable, m)
}

// speedTestSetup 返回测速在"采样窗口开始之前"允许花掉的时间（建链、前置与节点
// 协议握手、TLS、等响应头/首字节）。采样窗口本身另算，总预算是二者之和。
//
// 【为什么与 SpeedTestSeconds 联动】测速的总预算 = 建链预算 + 采样窗口
// （tester.Speed 里 ctx 与 HTTP 客户端超时都是按这个和算的）。窗口由用户设，
// 建链预算若写死，把窗口调大就只是把总时间拉长，并没有给慢链路更多机会；
// 反过来"愿意花 30 秒测吞吐、却只肯等 15 秒让链路起来"也说不通。
//
// 规则取 max(15s, 采样秒数)：
//   - 15 秒是下限。测速要走前置 + 节点协议握手（REALITY 之类还要 uTLS）再打到
//     测速端点，冷链路几秒是常态；沿用 TCP 那个 5 秒设置会把能用的节点判成失败
//     （与真连接那条路同样的理由，见上面 TestReal 分支）。
//   - 采样窗口比 15 秒更长时，就给同样长的建链时间：两个量级相当，总预算随用户
//     设置自然放大，而不是"窗口越大、留给建链的相对越少"。
func speedTestSetup(secs int) time.Duration {
	d := 15 * time.Second
	if w := time.Duration(secs) * time.Second; w > d {
		d = w
	}
	return d
}

// shouldFallbackSpeedTest 判断"这次测速失败之后，要不要换一个测速地址再试一次"。
//
// 【判据为什么是 tester.IsEndpointProblem】4xx 只是"这个地址不可用"的一种形态。
// 实测（2026-10，4 个真实香港节点）里更常见的是另外两种，它们同样是地址的问题、
// 同样该换地址而不是怪节点：
//
//	200 + 25 字节的自定义错误页（默认地址 cachefly 在 1 个节点上的形态）；
//	TLS 握手阶段失败 / 域名解析失败 / 超时（另 3 个节点上的形态）。
//
// 反过来，"连接被拒绝""连接被中断"这类在"地址的问题"与"节点的问题"之间没有
// 可判定的倾向时**不**兜底：每次重试都要多花一个采样窗口与几十 MiB 流量，
// 而结论不会更可信 —— 用户要的是原因本身（这也正是本缺陷的另一半诉求）。
//
// 地址本来就是兜底地址时也不兜底（那等于用同一个地址再打一次）。
func shouldFallbackSpeedTest(err error, cfgURL, fallbackURL string) bool {
	if err == nil {
		return false
	}
	if strings.TrimSpace(fallbackURL) == "" {
		return false
	}
	if strings.TrimSpace(cfgURL) == strings.TrimSpace(fallbackURL) {
		return false
	}
	return tester.IsEndpointProblem(err)
}

// speedTestRun 解析测速参数（时长、字节上限、地址、建链预算）后交给 speedTestWith。
//
// 【为什么把测速从 runOneTest 里拆出来】runOneTest 在进入 switch 之前就已经建了
// 一条真实链路（openTestChain），而建链要真起协议栈、真连服务器 —— 单测没法给它
// 喂一个"会返回 403 的假服务器"。把拨号能力作为参数传进来之后，测试只要传 nil
// （tester.targetDial 对 nil 的处理就是直连），就能用一个本机假服务器跑完整条路径：
// 真的走兜底、真的写回节点、真的记下失败原因。
//
// fallbackURL 是"配置的地址不可用时改用的地址"，由调用方传 config.DefaultSpeedTestURL
// —— 做成参数而不是内部常量，是为了让测试把它指向第二个假服务器来数请求次数。
func (a *App) speedTestRun(ctx context.Context, n config.Node, dial tester.DialFunc, s config.Settings, fallbackURL string) {
	secs := s.SpeedTestSeconds
	if secs <= 0 {
		secs = config.DefaultSpeedTestSeconds
	}
	// 字节上限与时长同一套兜底：normalize 已经填过一次，这里再兜一次是为了
	// "设置是从旧配置/手工改坏的文件里读进来的"这条路也安全 —— 与上面那条
	// 同一个理由（配置被改坏不能变成一次必然失败或一次无限流量）。
	maxMiB := s.SpeedTestMaxMiB
	if maxMiB <= 0 {
		maxMiB = config.DefaultSpeedTestMaxMiB
	}
	// 空地址按默认（兜底）地址处理，与真连接那条路同一规则：配置被手工改坏、
	// 或从很旧的版本升级上来时，不能把"地址为空"变成一次必然失败的测试。
	url := strings.TrimSpace(s.SpeedTestURL)
	if url == "" {
		url = fallbackURL
	}
	// 【为什么还要把备用链补进来】只留一条兜底地址时，那一条自己失效（实测：
	// cachefly 现在对部分节点只回 25 字节错误页）就会让每一个节点都报"测速失败" ——
	// 用户据此以为整批节点都坏了。补上 config.SpeedTestFallbackURLs 里其余的候选，
	// 一条地址的变化就不再等于"一次全盘误判"。
	candidates := append([]string{fallbackURL}, otherFallbacks(fallbackURL)...)
	a.speedTestWith(ctx, n, dial, url, candidates, secs, maxMiB, speedTestSetup(secs))
}

// otherFallbacks 返回"默认地址之外"的备用地址，顺序与配置一致。
//
// 【为什么要把默认地址排掉】它已经在第一位（就是 fallbackURL 自己），再排一次
// 等于用同一个地址白打一遍 —— 多花一整个采样窗口和几十 MiB 流量。
func otherFallbacks(primary string) []string {
	out := make([]string, 0, len(config.SpeedTestFallbackURLs))
	for _, u := range config.SpeedTestFallbackURLs {
		if strings.TrimSpace(u) == strings.TrimSpace(primary) {
			continue
		}
		out = append(out, u)
	}
	return out
}

// speedTestWith 采样下载一次（必要时改换测速地址再试），并把结论写回节点。
//
// maxMiB 是每个节点的字节上限（MiB），两道闸门里"省流量"的那一道 —— 见
// tester.Speed 的说明与 config.DefaultSpeedTestMaxMiB。
//
// fallbacks 是"配置的地址不可用时依次改用的地址"。除了第一个（调用方给的默认
// 地址），后面的候选来自 config.SpeedTestFallbackURLs —— 只有判据认为"这次失败
// 是地址的问题"时才继续（见 shouldFallbackSpeedTest），节点不通时一条都不会多试。
func (a *App) speedTestWith(ctx context.Context, n config.Node, dial tester.DialFunc, url string, fallbacks []string, secs, maxMiB int, setup time.Duration) {
	maxBytes := int64(maxMiB) * 1024 * 1024
	mbps, total, err := tester.Speed(ctx, dial, url, secs, maxBytes, setup)
	// 【两份错误分开留】第一条是"配置的地址"为什么不可用（用户要据此决定
	// 该不该改设置），后面的是各备用地址的结果（他要据此判断还有没有得救）。
	cfgErr := err
	type attempt struct {
		url string
		err error
	}
	others := make([]attempt, 0, len(fallbacks))

	// 排掉重复：等于当前地址的候选、以及前面已经试过的候选，都不再白打一遍。
	seen := map[string]bool{strings.TrimSpace(url): true}
	for _, fb := range fallbacks {
		fb = strings.TrimSpace(fb)
		if fb == "" || seen[fb] {
			continue
		}
		if err == nil {
			break // 已经拿到结果，不再打其它地址
		}
		// 判据看的是"当前这次失败"与"即将要试的那个地址"。
		if !shouldFallbackSpeedTest(err, url, fb) {
			break // 归属不可判定：如实报原因，不再多花一个窗口
		}
		a.Logf("「%s」测速地址 %s 不可用（%v），已改用 %s 重试一次", n.Name, url, err, fb)
		seen[fb] = true
		nextMbps, nextTotal, nextErr := tester.Speed(ctx, dial, fb, secs, maxBytes, setup)
		if nextErr == nil {
			mbps, total, err = nextMbps, nextTotal, nil
			others = append(others, attempt{url: fb, err: nil})
			break
		}
		others = append(others, attempt{url: fb, err: nextErr})
		err = nextErr
	}

	if err != nil {
		// 【两条原因都要带上】只报最后一条的话，用户换回默认地址之后仍然不知道
		// 原来那条错在哪 —— 而"原来那条为什么不可用"恰恰是他要判断"该不该改设置"
		// 的依据。所以：配置的地址失败（原文）+ 各备用地址的结果（各自的原因）。
		msg := fmt.Sprintf("配置的地址失败（%v）", cfgErr)
		if len(others) > 0 {
			parts := make([]string, 0, len(others))
			for _, o := range others {
				parts = append(parts, fmt.Sprintf("%s：%v", o.url, o.err))
			}
			msg += "；备用地址也都不行（" + strings.Join(parts, "；") + "）"
		}
		a.Logf("「%s」速度测试失败：%s", n.Name, msg)
		// 【失败 ≠ 节点无效】与真连接那条路同一判据：链路已经建起来了，测速失败
		// 只说明**这些测速地址**这次没给数据 —— 403/451（对端拒绝）、超时、对端
		// 限速、返回错误页都可能，而这些都是"目标站或网络"的结论，推不出
		// "节点连不上"。所以这里记 unreachable=false（与真连接失败时写的一样）。
		//
		// 【也不碰上次测出来的速度】失败路径统一传 m.ok == false，updateTest 据此
		// 保留旧的 SpeedMBps、只把 SpeedFailed 立起来（审查 #19）—— 数据没了，
		// 用户只能重测，而重测又要再走一次链路。失败原因经 m.errText 交给界面，
		// 让"失败"两个字有得悬停。
		a.writeTestResult(ctx, n.ID, TestSpeed, false, measured{errText: msg})
		return
	}
	// 日志里的下载量用实际字节数：撞上字节上限时它会正好落在那个上限附近，
	// 用户一眼就能看出是闸门生效了，而不是把"上限值"误当成测出来的结果。
	a.Logf("「%s」速度 %.2f MB/s（%s / 上限 %d MiB，用时约 %d 秒）",
		n.Name, mbps, FormatBytes(total), maxMiB, secs)
	a.writeTestResult(ctx, n.ID, TestSpeed, false, measured{ok: true, speed: mbps})
}

// chain 是一条用于测试的临时链路。
//
// 【测速/真连接/出口 IP 的流量为什么不进"节点今日流量"，也不进连接面板】
// 这条链路走的是 `Upstream.Dial`，**不经过 proxy.Server**：它既不占用节点的
// 本地端口（见 openTestChain 的说明）、也不发给 proxy 的 Stats 与连接事件。
// 所以：
//
//   - 「今日流量 / 速率曲线」只统计真正经由我们的代理口转发出去的字节
//     （internal/app/stats.go 的 tickStats 只读 a.servers 与全局节点端口），
//     测速下载的几十 MiB 不会让节点用量虚高；
//   - 底部「连接」面板也不会有测速那一行。
//
// 【这是刻意的，不是漏了】理由有两条：
//  1. "用量"是用户对**自己实际代理流量**的记账。测速是用户主动发起的诊断动作，
//     把它折进今日用量会让"这个节点我到底用了多少"永远说不清（一次测速就可能
//     顶掉一整天的正常用量）。要发起的字节数，测速自己的日志里已经写了
//     （见 speedTestWith 的"速度 X MB/s（下载量 / 上限…）"）。
//  2. 它让"没激活也能测"成立 —— 不需要先占用一个本地端口。
//
// 【与参照实现的口径】两个只读克隆（refs/）里这件事**并不统一**：
// 一个把测速的下载走自己的核心（于是核心的连接/流量统计里能看到这次测速，
// 换节点统计的今日用量也会把它算进去）；另一个的测速由独立进程直接发起，
// 完全绕开核心，所以核心的连接/流量里看不到它。我们属于后者那种"绕开"的
// 形态（且连本地端口都不占）。所以"测速时统计不涨"是**设计使然**，
// 而不是待修的缺陷 —— 不建议为了"涨一下"把它并进节点用量。
type chain struct {
	front proxy.Front
	up    proxy.Upstream
}

func (c *chain) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if network == "udp" {
		return nil, fmt.Errorf("测试链路暂不支持 UDP")
	}
	return c.up.Dial(ctx, c.front, addr)
}

func (c *chain) Close() {
	if c.up != nil {
		_ = c.up.Stop()
	}
	if c.front != nil {
		_ = c.front.Close()
	}
}

// openTestChain 按节点的前置配置临时建一条链路（不占用本地端口）。
//
// 这样"没激活也能测"，用户可以先测完再决定要不要激活。
//
// 【顺带的后果，说明一次而不是靠人猜】这条临时链路不经过节点的代理口，
// 所以测试产生的流量既不进节点今日用量、也不出现在连接面板里 —— 理由与
// 为什么这么设计见 chain 的注释。日志里明说一句，免得用户把
// "测速时统计不涨"当成统计坏了（它本来就不该涨）。
func (a *App) openTestChain(ctx context.Context, n config.Node) (*chain, error) {
	frontCfg, err := a.resolveFront(n)
	if err != nil {
		return nil, err
	}
	front := proxy.NewFront(frontCfg)
	up, err := proxy.NewUpstream(n, frontCfg, a.logfFor(n.Name))
	if err != nil {
		front.Close()
		return nil, err
	}
	startCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := up.Start(startCtx, front); err != nil {
		front.Close()
		return nil, err
	}
	return &chain{front: front, up: up}, nil
}

// measured 是一次测试**实际测出来的数值**。
//
// 【为什么必须有一个显式的 ok，不能拿"数值是不是 0"去猜】（审查 #19）失败路径
// 以前统一传 0，updateTest 又一律写回，于是"这次没测出数值"被记成了"测出来就是
// 0" —— 上一次的有效延迟/速度当场被抹掉，界面也从此分不清"没测过"和"测过但失败"。
// 而光看 0 是分不清的：一次**成功**但耗时不足 1ms 的测试同样是 0 ms（本机/局域网
// 节点很常见，见审查 #8）。所以这里由调用方显式声明本次到底有没有得到数值。
type measured struct {
	ok     bool    // 本次是否真的测出了数值（false = 失败/无结果）
	ms     int64   // 延迟（TCP / 真连接）
	speed  float64 // 速度
	exitIP string  // 出口 IP
	// errText 是本次失败的原因（成功时为空），只用于"让界面上的失败两个字有得
	// 悬停"：它进 NodeView.SpeedError，不落盘。刻意不把它塞进数值里 —— 数值
	// 只在 ok 为真时有效，两者是不同的东西。
	errText string
}

// updateTest 把测试结果写回节点并广播。
//
// unreachable 是"本次测试明确证明这个节点连不上"，**必须由调用方显式给出**：
// 绝不能从 latencyMs == 0 反推失败 —— 用「真连接延迟」测时结果写进 RealMs、
// LatencyMs 恒为 0，而一次成功但耗时不足 1ms 的测试同样是 0（审查 #8 就是
// 靠这个反推把全部节点判成了无效项）。
//
// m 是本次**真正测出来的数值**（m.ok == false 表示这次没测出数值）。
//
// 【失败不清零】（审查 #19）以前失败也走同一条写回路径，于是"连不上 + 延迟 0"
// 会把上一次测出来的有效延迟/速度一起抹掉，而且抹得无声无息：界面上既看不到
// 旧值、也分不清"没测过"和"测过但失败"。现在数值只在 m.ok 时才覆盖，并各自
// 记下测量时间（LatencyAt / SpeedAt）；失败只更新"最近一次测试的结论"
// （TestFailed / TestedAt / TestedAddr）与该族的失败标记
// （LatencyFailed / SpeedFailed）。界面据此分三态：没测过 / 有效 / 上次成功值
// （已过期），见 config.Node 那四个字段的注释。
//
// 【失败原因也要留下】测速失败时 m.errText 会存进 a.speedErrs，随 NodeView.SpeedError
// 送到界面上那两个字上做悬停 —— 只有"失败"两个字，用户没有可行动的信息（HTTP 403
// 与超时要他做的事完全不同）。成功时清掉，免得用户照着一条过期原因去改设置。
//
// 失败结论与时间戳仍然按"谁最后测谁覆盖"更新：一次成功的测试必须把上一次的
// 失败结论清掉，否则一个已经恢复的节点会一直被当成无效项。
func (a *App) updateTest(id, kind string, unreachable bool, m measured) {
	now := time.Now()
	a.mu.Lock()
	idx := a.indexOfLocked(id)
	if idx >= 0 {
		node := &a.cfg.Nodes[idx]
		node.TestFailed = unreachable
		node.TestedAt = now
		// 记下"这次结论是对哪个地址得出的"，供 KnownUnreachable 挡掉
		// "改了服务器地址之后旧结论还被拿来删节点"。
		node.TestedAddr = node.TestKey()
		switch kind {
		case TestTCP:
			// LatencyKind 只在真的测出数值时才改：没测出来的话，界面上该继续
			// 显示上一次成功测出的那个值（并标成过期），而不是把这一列清空。
			if m.ok {
				node.LatencyMs = m.ms
				node.LatencyKind = "tcp"
				node.LatencyAt = now
				node.LatencyFailed = false
				delete(a.latencyErrs, id)
			} else {
				node.LatencyFailed = true
				a.setLatencyErr(id, m.errText)
			}
		case TestReal:
			if m.ok {
				node.RealMs = m.ms
				node.LatencyKind = "real"
				node.LatencyAt = now
				node.LatencyFailed = false
				delete(a.latencyErrs, id)
			} else {
				node.LatencyFailed = true
				a.setLatencyErr(id, m.errText)
			}
		case TestSpeed:
			if m.ok {
				node.SpeedMBps = m.speed
				node.SpeedAt = now
				node.SpeedFailed = false
				// 成功了就没有"失败原因"可悬停：清掉，否则界面会把上一次的原因
				// 挂在这一次的成功值上，用户会照着一条过期的原因去改设置。
				delete(a.speedErrs, id)
			} else {
				node.SpeedFailed = true
				// 失败原因交给界面（见 NodeView.SpeedError）：只有"失败"两个字，
				// 用户没有任何可行动的信息。空原因不写，让界面退回通用提示
				// （与延迟那一族共用同一套 "空原因不清旧值" 规则）。
				a.setSpeedErr(id, m.errText)
			}
		case TestExit:
			// 【出口 IP 刻意不做"上次成功值"】它是"当前的实际出口"，探测失败时
			// 保留旧值比没有更危险 —— 用户会按一个过期的 IP 判断自己在哪落地。
			// 所以这一族仍然清理，与延迟/速度的处理**故意不同**。
			if a.exitIPs == nil {
				a.exitIPs = map[string]string{}
			}
			if m.exitIP == "" {
				delete(a.exitIPs, id)
			} else {
				a.exitIPs[id] = m.exitIP
			}
		}
		a.dirty = true
	}
	a.mu.Unlock()
	a.emit(EventTestDone, id+"\x00"+kind)
}

// setLatencyErr / setSpeedErr 记下"这次测试为什么没测出数值"，供界面悬停。
//
// 【空原因不清旧值】只有在**这次拿到了原因**时才写。写空的会把上一次有用的原因
// 抹掉，用户下次看到"失败"就又没得看了 —— 而"上一次为什么失败"往往正是他
// 此刻要判断"这个节点到底能不能用"的依据。
//
// 调用者必须已经持有 a.mu（它们由 updateTest 在锁内调用）。
func (a *App) setLatencyErr(id, errText string) {
	if errText == "" {
		return
	}
	if a.latencyErrs == nil {
		a.latencyErrs = map[string]string{}
	}
	a.latencyErrs[id] = errText
}

func (a *App) setSpeedErr(id, errText string) {
	if errText == "" {
		return
	}
	if a.speedErrs == nil {
		a.speedErrs = map[string]string{}
	}
	a.speedErrs[id] = errText
}

// TestFront 直接经全局前置代理访问公网 IP 查询服务，返回前置的出口 IP。
func (a *App) TestFront(ctx context.Context) tester.Result {
	a.mu.RLock()
	fc := a.cfg.Front
	a.mu.RUnlock()

	if fc.Type == config.FrontTypeDirect {
		return tester.Result{Via: "直连", Err: fmt.Errorf("全局前置代理类型是「直连」，没有可测试的对象")}
	}
	front := proxy.NewFront(fc)
	defer front.Close()
	res := tester.FetchIP(ctx, func(c context.Context, network, addr string) (net.Conn, error) {
		return front.DialTCP(c, addr)
	}, "https://api.ipify.org?format=json", "全局前置代理 "+front.Describe())

	if res.OK {
		a.Logf("全局前置代理出口 IP = %s（%d ms）", res.IP, res.Latency.Milliseconds())
	} else {
		a.Logf("全局前置代理测试失败：%v", res.Err)
	}
	return res
}

// ExitIPs 返回各节点最近一次探测到的出口 IP。
func (a *App) ExitIPs() map[string]string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make(map[string]string, len(a.exitIPs))
	for k, v := range a.exitIPs {
		out[k] = v
	}
	return out
}

// InvalidPreview 是「移除测试无效项」的预览结果：界面据此弹确认框。
//
// 【为什么要分成"预览 + 按名单删"两步】这是不可撤销的批量删除，界面必须
// 先把"要删几个、叫什么"摆给用户看。所以后端不再"自己挑一批就删"，而是
// 把名单交给界面，用户确认后原样送回来 —— 用户看到的名单就是被删的名单。
type InvalidPreview struct {
	IDs   []string `json:"ids"`
	Names []string `json:"names"`

	// Untested / Stale 是被**排除**的两类，计数给界面解释"为什么一个都没删"。
	// 它们不是"无效项"，只是"没有证据"。
	Untested int `json:"untested"` // 从没测过
	Stale    int `json:"stale"`    // 测过且失败，但结论已经不算数（过期，或地址被改过）

	// StaleAfterHours 是结论有效期（小时）。让界面直接引用后端的数字，
	// 免得 24 这个值在前端再抄一份、改一处漏一处。
	StaleAfterHours int `json:"staleAfterHours"`
}

// PreviewInvalidNodes 列出"测试无效"的节点：最近一次测试明确证明连不上，
// 且结论仍然有效（见 config.Node.KnownUnreachable）。只读，不动配置。
//
// 【判据为什么不是 latencyMs == 0】见 updateTest 与 config.Node 的注释：
// 那个判据会把从没测过的、以及用真连接延迟测通过的节点一起算成无效项。
func (a *App) PreviewInvalidNodes() InvalidPreview {
	now := time.Now()
	out := InvalidPreview{
		IDs:             []string{},
		Names:           []string{},
		StaleAfterHours: int(config.TestResultTTL.Hours()),
	}

	a.mu.RLock()
	defer a.mu.RUnlock()
	for _, n := range a.cfg.Nodes {
		if n.KnownUnreachable(now) {
			out.IDs = append(out.IDs, n.ID)
			out.Names = append(out.Names, n.Name)
			continue
		}
		// 没被选中的要分清原因：界面靠这两个计数给出"为什么没删"的解释。
		// Stale 包含"结论过期"与"结论对应的地址已被改过"两种 —— 都不是删除依据。
		if n.TestedAt.IsZero() {
			out.Untested++
		} else if n.TestFailed {
			out.Stale++
		}
	}
	return out
}

// RemoveInvalidNodes 删除这些节点（ids 来自 PreviewInvalidNodes）。
//
// 删除前**按当前配置再核一遍**：确认框还开着的时候测试可能刚好跑通、或者
// 用户把服务器地址改掉了 —— 那些节点这时就不该删。宁可少删、绝不删错：
// 删除不可撤销，而"少删了一个"用户再点一次就行。
func (a *App) RemoveInvalidNodes(ids []string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}

	now := time.Now()
	a.mu.RLock()
	bad := make([]string, 0, len(ids))
	for _, n := range a.cfg.Nodes {
		if want[n.ID] && n.KnownUnreachable(now) {
			bad = append(bad, n.ID)
		}
	}
	a.mu.RUnlock()

	if len(bad) == 0 {
		return 0, nil
	}
	if err := a.DeleteNodes(bad); err != nil {
		return 0, err
	}
	return len(bad), nil
}
