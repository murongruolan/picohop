package app

// 回归测试：真实网络下的**组合情形**（只有最慢的源成功、首个到达即显示、
// 详情失败仍有 IP、三个源全失败要有可读文案）。
//
// 【为什么这些用例必须存在】上一轮的 bug 就出在"组合"上：三个源单独测都通、
// 规则单测也全绿，但真机上"最慢的那个源在界面轮询窗口之后才回来"，
// 面板就停在中间态。这里用可控延迟的假站把那些时刻固定下来。
//
// 所有假站都用 httptest（本地回环），绝不打真实站点；IP 用真实公网地址，
// 因为解析路径里的 validPublicIP(…, false) 会把文档保留段判成无效。

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

// 三个"真实公网 IP"（example.com 与公共 DNS），跨源字面比较用的就是它们。
const (
	probeIPFast  = "93.184.216.34"
	probeIPOther = "1.1.1.1"
)

// slowSourceDelay 是"最慢的源"的应答延迟：远超前端旧轮询窗口（约 6 秒），
// 但仍在每源 2.5 秒预算内 —— 也就是"它确实答了，只是答得晚"。
const slowSourceDelay = 1800 * time.Millisecond

// newIPSourceServer 起一个"延迟 delay 后返回 ip"的假源。
//
// 等待是可取消的：调用方（或测试结束时的 Server.Close）一旦断开，
// 处理器立刻返回，不会让 httptest 白白多等一次完整延迟。
func newIPSourceServer(t *testing.T, delay time.Duration, ip string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if delay <= 0 {
			fmt.Fprint(w, ip)
			return
		}
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-r.Context().Done():
			return
		case <-timer.C:
			fmt.Fprint(w, ip)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// plainIPSources 把三个假站摊成"三个纯文本源"（顺序 = 规则里的 A/B/C 优先级）。
func plainIPSources(servers ...*httptest.Server) []ipSource {
	eps := make([]ipSource, 0, len(servers))
	for i, s := range servers {
		eps = append(eps, ipSource{name: fmt.Sprintf("srv%d", i), url: s.URL, parse: parsePlainIP})
	}
	return eps
}

// TestSlowestSourceStillYieldsIP 三条里**只有最慢的那个**成功时，结论里仍然有 IP。
//
// 这是用户报的那个场景的骨干：真机上慢源 1.8 秒才答（本次实测 guazhan 650~1466ms，
// 走一层代理时更慢），而界面那边旧代码只等约 6 秒的轮询窗口 —— 一旦慢源落在窗口
// 之后，面板就永远停在"尚未定出 IP"的中间态上。
func TestSlowestSourceStillYieldsIP(t *testing.T) {
	fast1 := newIPSourceServer(t, 0, "500 Internal Server Error")
	fast2 := newIPSourceServer(t, 0, "503 Service Unavailable")
	slow := newIPSourceServer(t, slowSourceDelay, probeIPFast)

	a := newTestApp(t, nil, config.Front{})
	var progress []IPInfo
	start := time.Now()
	info := a.fetchIPInfo(context.Background(), func(s IPInfo) {
		progress = append(progress, s)
	}, nil, plainIPSources(fast1, fast2, slow), fast1.URL+"/detail/{ip}/json", fast1.Client())
	elapsed := time.Since(start)

	if info.IP != probeIPFast {
		t.Fatalf("只有最慢的源成功时也应给出它的 IP，实际 IP=%q reason=%q sources=%+v",
			info.IP, info.Reason, info.Sources)
	}
	if info.ChosenBy == "" {
		t.Fatal("必须写清这个 IP 是哪个源答的（排查全靠它）")
	}
	// 【关键时序】IP 只能在慢源回来之后才有 —— 也就是说界面那段时间确实在等。
	// 这条断言同时钉住"慢源真的被请求过、并且真的拖到了那一刻"。
	if elapsed < slowSourceDelay {
		t.Fatalf("这一轮应当在慢源回来之后才收口（%v < %v）", elapsed, slowSourceDelay)
	}
	if len(progress) == 0 {
		t.Fatal("慢源到达时就该推出中间态，否则界面在这 1.8 秒里一直是空的")
	}
	if last := progress[len(progress)-1]; last.IP != probeIPFast {
		t.Fatalf("推出的快照里应当有 IP，实际 %+v", last)
	}
}

// TestFirstResponderShowsIPImmediately 第一个到达的源就足以让界面有值 ——
// 不必等最慢的那个（这是"宁可多刷几次也不要长时间空白"的后端一侧）。
func TestFirstResponderShowsIPImmediately(t *testing.T) {
	fast := newIPSourceServer(t, 0, probeIPFast)
	slow := newIPSourceServer(t, slowSourceDelay, probeIPOther)

	a := newTestApp(t, nil, config.Front{})
	var first IPInfo
	var firstAt time.Duration
	start := time.Now()
	info := a.fetchIPInfo(context.Background(), func(s IPInfo) {
		if first.IP != "" {
			return
		}
		first, firstAt = s, time.Since(start)
	}, nil, plainIPSources(fast, slow), fast.URL+"/detail/{ip}/json", fast.Client())

	if first.IP == "" {
		t.Fatal("第一个源到达时就该推出一个带 IP 的快照")
	}
	if firstAt >= slowSourceDelay {
		t.Fatalf("第一次推出必须**早于**慢源返回（%v ≥ %v）", firstAt, slowSourceDelay)
	}
	// 快源是 A、慢源是 B，两家不同 → 按优先级取 A。规则本身有单测，
	// 这里只确认"先到的那个值被真的用上了"。
	if info.IP != probeIPFast {
		t.Fatalf("最终 IP 应为快源给出的 %q，实际 %q", probeIPFast, info.IP)
	}
}

// TestFinalRoundConvergesOntoConsensusAfterEarlyIP 真实网络里最要紧的那条时序：
// 中间态里**先出来的那个 IP 可能会被后面的源改掉**。
//
// 本次实测（真实三源）就发生了这一幕：
//
//	T+501ms   ip=27.187.130.163 chosenBy=ip3322 reason="三个源各不相同，按优先级取 A"
//	T+2.002s  ip=27.187.130.163 chosenBy=ip138  reason="三个源一致，取该值"
//
// 也就是说"已经有 IP"不等于"结论已经定了"。界面若在拿到第一个 IP 时就停手，
// 就会把那个**暂时**的值当最终答案显示出来（更糟的是连地区都没有）。
// 这条用例把这个形态钉死：先到的值必须在后续拉取里被修正成共识值。
func TestFinalRoundConvergesOntoConsensusAfterEarlyIP(t *testing.T) {
	const (
		ipEarly     = "1.1.1.1"       // 先到的源给出的"暂时值"
		ipConsensus = "93.184.216.34" // 另外两个源一致给出的最终值（两者都在 2.5s 预算内回来）
	)
	early := newIPSourceServer(t, 0, ipEarly)
	lateA := newIPSourceServer(t, 1500*time.Millisecond, ipConsensus)
	lateB := newIPSourceServer(t, 1700*time.Millisecond, ipConsensus)

	a := newTestApp(t, nil, config.Front{})
	var progress []IPInfo
	info := a.fetchIPInfo(context.Background(), func(s IPInfo) {
		progress = append(progress, s)
	}, nil, plainIPSources(early, lateA, lateB), early.URL+"/detail/{ip}/json", early.Client())

	if info.IP != ipConsensus {
		t.Fatalf("两个源一致的值应当胜出，实际 %q（reason=%q）", info.IP, info.Reason)
	}
	if len(progress) == 0 {
		t.Fatal("第一个源到达时就该推中间态")
	}
	if progress[0].IP != ipEarly {
		t.Fatalf("第一次推出的应当是先到那个源的值 %q，实际 %q", ipEarly, progress[0].IP)
	}
	// 收口快照与第一次推出的值不同 → 界面必须还能再拉一次拿到修正后的值
	// （这正是"拿到 IP 就停"会漏掉的那一刻）。
	if len(progress) < 2 {
		t.Fatalf("最终值与中间态不同时应当再推一次，实际只推了 %d 次", len(progress))
	}
	if last := progress[len(progress)-1]; last.IP != ipConsensus {
		t.Fatalf("最后一次推出的应当是修正后的 %q，实际 %q", ipConsensus, last.IP)
	}
}

// TestDetailFailureLeavesIPVisibleAndLogsEverySource：详情挂掉不许影响 IP，
// 而且每个源的成败与最终选择理由都要在结论里留档（界面文案 + 日志都靠它）。
func TestDetailFailureLeavesIPVisibleAndLogsEverySource(t *testing.T) {
	src := newIPSourceServer(t, 0, probeIPFast)
	broken := newIPSourceServer(t, 0, "403 Forbidden")
	detail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	t.Cleanup(detail.Close)

	a := newTestApp(t, nil, config.Front{})
	info := a.fetchIPInfo(context.Background(), nil, nil,
		plainIPSources(src, broken, broken), detail.URL+"/detail/{ip}/json", src.Client())

	if info.IP != probeIPFast {
		t.Fatalf("详情失败不该影响 IP，实际 %q", info.IP)
	}
	if info.Err != "" {
		t.Fatalf("详情失败不能写成 Err（那会让界面以为 IP 也没拿到）：%q", info.Err)
	}
	if info.DetailErr == "" {
		t.Fatal("详情失败必须留下原因")
	}
	if info.Reason == "" {
		t.Fatal("必须留下'为什么选这个源'的理由")
	}
	if len(info.Sources) != 3 {
		t.Fatalf("三个源的结果都要留档（含失败的），实际 %d 条", len(info.Sources))
	}
	var failed int
	for _, s := range info.Sources {
		if !s.OK {
			failed++
			if s.Err == "" {
				t.Fatalf("失败的源必须写明原因：%+v", s)
			}
		}
	}
	if failed != 2 {
		t.Fatalf("应当有 2 个源失败并各自留档，实际 %d", failed)
	}
}

// TestAllSourcesFailGivesReadableError：三个源全失败时**不能是一片空白**：
// 必须有一句人能看懂、且不误导排查方向的话。
func TestAllSourcesFailGivesReadableError(t *testing.T) {
	s1 := newIPSourceServer(t, 0, "500 Internal Server Error")
	s2 := newIPSourceServer(t, 0, "503 Service Unavailable")
	s3 := newIPSourceServer(t, 0, "403 Forbidden")

	a := newTestApp(t, nil, config.Front{})
	info := a.fetchIPInfo(context.Background(), nil, nil,
		plainIPSources(s1, s2, s3), s1.URL+"/detail/{ip}/json", s1.Client())

	if info.IP != "" {
		t.Fatalf("三家全失败时不该有 IP，实际 %q", info.IP)
	}
	if info.Err == "" {
		t.Fatal("全失败必须给出界面能显示的文案，否则面板就是一片空白")
	}
	if !strings.Contains(info.Err, "没有可用的公网 IP") {
		t.Fatalf("文案要说清是'没有可用的公网 IP'（而不是'三家全没答'）：%q", info.Err)
	}
	for _, s := range info.Sources {
		if s.OK || s.Err == "" {
			t.Fatalf("每个源都要留下失败原因：%+v", s)
		}
	}
}

// TestSlowOnlySourceReachesProgressiveCache 把"只有最慢的源成功"跑在**真实缓存路径**上：
// IPInfoState 立刻返回 → 后台那轮收口 → 下一次拉取就能看到 IP 与详情。
//
// 【为什么这条不能只测 fetchIPInfo】用户的入口是 GetIPInfo（→ IPInfoState），
// 中间还有"后台 goroutine 写原子快照"这一跳。只有走完整条路，才能证明
// "界面多拉几次就能拿到值"这件事真的成立。
func TestSlowOnlySourceReachesProgressiveCache(t *testing.T) {
	slow := newIPSourceServer(t, slowSourceDelay, probeIPFast)
	detail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"ip":"`+probeIPFast+`","city":"保定","region":"河北","country":"CN","loc":"38.0414,114.4786"}`)
	}))
	t.Cleanup(detail.Close)

	restore := swapIPSourcesForTest(t, slow, detail)
	t.Cleanup(restore)

	a := newTestApp(t, nil, config.Front{})
	first := a.IPInfoState()
	if first.Done {
		t.Fatalf("第一份快照应该是'正在取'的空壳（后台那轮还没回来）：%+v", first)
	}

	// 像界面那样短轮询：直到收口（上限给足，避免慢机器上偶发红）
	var st IPInfoState
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		st = a.IPInfoState()
		if st.Done {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st.Info.IP != probeIPFast {
		t.Fatalf("慢源成功时缓存里必须最终有 IP：%+v", st)
	}
	if st.Info.City != "保定" || st.Info.Lat != "38.0414" {
		t.Fatalf("详情到位后缓存应当补上地区：%+v", st.Info)
	}
	if !st.Done {
		t.Fatalf("一轮结束后必须标记 Done：%+v", st)
	}
	// 收口之后短轮询不该再反复打三个源：TTL 内的快照算新鲜
	if ipInfoStale(st, time.Now()) {
		t.Fatal("刚收口的快照在 TTL 内不该被判定为需要重取")
	}
}
