package app

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

// ---------------------------------------------------------------------------
// 脚手架：从「分流端口」拨一条 SOCKS5 CONNECT 出去
// ---------------------------------------------------------------------------

// rulesPortTestProxy 拨一次分流端口上的 SOCKS5 CONNECT，返回成功建立的连接。
//
// 失败时返回 (nil, replyCode)：调用方可以据此断言"被明确拒绝了"（例如端口没开、
// 规则指向的节点不存在时，我们要求这条连接失败而不是静默直连）。
func rulesPortTestProxy(t *testing.T, addr, host string, port int) (net.Conn, byte) {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return nil, 0xff // 连不上监听口
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		c.Close()
		return nil, 0xff
	}
	hello := make([]byte, 2)
	if _, err := io.ReadFull(c, hello); err != nil {
		c.Close()
		return nil, 0xff
	}
	req := []byte{0x05, 0x01, 0x00, 0x03, byte(len(host))}
	req = append(req, host...)
	req = append(req, byte(port>>8), byte(port&0xff))
	if _, err := c.Write(req); err != nil {
		c.Close()
		return nil, 0xff
	}
	reply := make([]byte, 10)
	if _, err := io.ReadFull(c, reply); err != nil {
		c.Close()
		return nil, 0xff
	}
	if reply[1] != 0x00 {
		c.Close()
		return nil, reply[1]
	}
	return c, 0
}

// waitRulesPortRunning 等分流端口真的在监听，返回它的地址。
//
// 【为什么不在这里判失败】"没起来"有的用例要当成结论（端口被占那条），
// 所以这里只负责等"结论出来了"（起来了、或者记下了失败原因）。
func waitRulesPortRunning(t *testing.T, a *App, port int) string {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		st := a.GetRulesPortStatus()
		if st.Running {
			return st.Addr
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("等不到分流端口 %d 开始监听：%+v", port, a.GetRulesPortStatus())
	return ""
}

// waitRulesPortSettled 等"结论出来了"：要么在监听、要么记下了失败原因。
func waitRulesPortSettled(t *testing.T, a *App) RulesPortStatus {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		st := a.GetRulesPortStatus()
		if st.Running || st.Error != "" {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	return a.GetRulesPortStatus()
}

// waitRulesPortStopped 等这个端口上不再有人监听。
//
// 判据用"能不能 bind 上"而不是读状态：状态说停了、端口却还占着，
// 正是这类功能最容易出的错。
func waitRulesPortStopped(t *testing.T, port int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err == nil {
			_ = ln.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("端口 %d 一直被别人占着：分流端口的监听器没有真的关掉", port)
}

// rulesPortTestApp 造一个测试用 App：
//
//	node  → 指向假 SOCKS5 上游的节点（规则命中它时走它）
//	front → 一个**记账用**的 SOCKS5 前置（节点配的是 global 前置）
//
// 于是两个方向都能硬证明：
//   - 规则说**直连**时，流量真的**绕开了这个前置**直接到达目标；
//   - 规则说**节点**时，流量真的**经过这个前置**、并且那个节点上游收到了我们的目标。
//
// 【为什么不用"故意不可达的前置"来证明直连】那也是可行的（任何经前置的实现都会
// 失败），但它同时会让"走节点"那半个方向也失败 —— 两条路就测不到一起。
// 现在改成一个能用的记账前置：两个方向各自的证据反而更明确
// （"有没有被前置碰过"这件事本身就可观测）。
func rulesPortTestApp(t *testing.T, upAddr string, rulesPort int, rules []config.Rule, def string) (*App, *atomic.Int64, chan string) {
	t.Helper()
	upHost, upPortStr, err := net.SplitHostPort(upAddr)
	if err != nil {
		t.Fatal(err)
	}
	upPort, _ := strconv.Atoi(upPortStr)

	// 一跳真实可用的 SOCKS5 前置（记下它被拨了几次、以及它替我们连了哪儿）
	frontAddr, frontDials, frontTargets := fakeSocks5Forwarder(t)
	frontHost, frontPortStr, _ := net.SplitHostPort(frontAddr)
	frontPort, _ := strconv.Atoi(frontPortStr)

	base := freeBase(t, 19700, 2)
	node := config.Node{
		ID: "n1", Name: "节点一", Protocol: config.ProtocolSOCKS5,
		ListenHost: "127.0.0.1", ListenPort: base,
		Server: upHost, Port: upPort, Front: config.FrontGlobal,
	}
	a := newTestApp(t, []config.Node{node}, config.Front{
		Type: config.FrontTypeSocks5, Host: frontHost, Port: frontPort, TimeoutMs: 3000,
	})

	s := a.Settings()
	s.RulePort = rulesPort
	s.Rules = rules
	s.RuleDefaultActionRaw = def
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	a.reconcileRulesPort()
	return a, frontDials, frontTargets
}

func mustRules(t *testing.T, a *App, rules []config.Rule, def string) {
	t.Helper()
	s := a.Settings()
	s.Rules = rules
	s.RuleDefaultActionRaw = def
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	a.reconcileRulesPort()
}

// fakeUpstreamWithTargets 在 fakeSocks5Upstream 之上多给一个"它收到了哪个目标"的通道。
//
// 【为什么需要它】"规则命中某个节点时**真的从那个节点出去**"这件事，最硬的证据
// 不是"连上了"，而是"那个出口自己收到了我们请求的目标地址"。
//
// 通道带缓冲并且丢弃式写入：上游是别的 goroutine 在跑，不能让它因为没人读而卡住。
func fakeUpstreamWithTargets(t *testing.T) (string, *atomic.Int64, chan string) {
	t.Helper()
	targets := make(chan string, 16)
	addr, conns := fakeSocks5Upstream(t, targets)
	return addr, conns, targets
}

// ---------------------------------------------------------------------------
// 一、分流端口 0 = 不监听（默认就是关闭）
// ---------------------------------------------------------------------------

func TestRulesPortZeroDoesNotListen(t *testing.T) {
	upAddr, _, _ := fakeUpstreamWithTargets(t)
	a, _, _ := rulesPortTestApp(t, upAddr, 0, nil, "")

	st := a.GetRulesPortStatus()
	if st.Enabled || st.Running {
		t.Fatalf("分流端口 0 必须完全不监听，实际 %+v", st)
	}
	if st.Error != "" {
		t.Fatalf("关着的时候不该有错误文案（那是噪音），实际 %q", st.Error)
	}
	// 默认配置（老配置载入后的样子）也必须是关着的
	if config.Default().Settings.RulePortEnabled() {
		t.Fatal("默认配置里分流端口必须是关闭的")
	}
}

// ---------------------------------------------------------------------------
// 二、端口被占用：降级、不崩、把原因交给界面
// ---------------------------------------------------------------------------

func TestRulesPortOccupiedDegradesWithoutCrash(t *testing.T) {
	upAddr, _, _ := fakeUpstreamWithTargets(t)
	gp := freeBase(t, 19900, 1)

	// 先把那个端口占住，模拟"本机别的程序占着它"
	blocker, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(gp)))
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()

	a, _, _ := rulesPortTestApp(t, upAddr, gp, []config.Rule{
		{Type: config.RuleTypeDomainSuffix, Value: "example.com", Action: config.ActionDirect, Enabled: true},
	}, "")

	st := waitRulesPortSettled(t, a)
	if st.Running {
		t.Fatalf("端口被占着，不该起来：%+v", st)
	}
	if st.Error == "" {
		t.Fatalf("起不来必须给出原因（界面上要显示它）：%+v", st)
	}
	if !strings.Contains(st.Error, strconv.Itoa(gp)) {
		t.Fatalf("原因里应当带上端口号，实际 %q", st.Error)
	}
	// 【关键】App 必须还活着、别的功能照常
	if _, ok := a.GetNode("n1"); !ok {
		t.Fatal("分流口起不来不该影响节点本身")
	}

	// 把占用者放掉之后再对齐一次：应当自己起来（"条件变化时自动重试"）
	_ = blocker.Close()
	a.reconcileRulesPort()
	if addr := waitRulesPortRunning(t, a, gp); addr == "" {
		t.Fatal("占用解除后应当自动开始监听")
	}
}

// ---------------------------------------------------------------------------
// 三、核心：规则真的决定出口（直连 / 走节点）
// ---------------------------------------------------------------------------

// TestRuleDirectGoesDirectWithoutFront 是本期核心之一：
// 命中「直连」的规则时，流量**真的**不过前置，直接连到目标。
//
// 【怎么硬证明】这个测试 App 的全局前置被指向一个已经关掉的端口。
// 任何"经前置"的实现都会失败；能通就说明这条连接确实绕开了前置。
func TestRuleDirectGoesDirectWithoutFront(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "direct-ok")
	}))
	defer target.Close()
	tHost, tPort, _ := net.SplitHostPort(strings.TrimPrefix(target.URL, "http://"))
	tPortNum, _ := strconv.Atoi(tPort)

	upAddr, upstreamConns, _ := fakeUpstreamWithTargets(t)
	gp := freeBase(t, 19500, 1)
	a, frontDials, _ := rulesPortTestApp(t, upAddr, gp, []config.Rule{
		{Type: config.RuleTypeDomainSuffix, Value: tHost, Action: config.ActionDirect, Enabled: true},
	}, "n1") // 默认动作是节点：只有那条规则命中才可能直连

	proxyAddr := waitRulesPortRunning(t, a, gp)

	// 命中规则 → 直连
	c, code := rulesPortTestProxy(t, proxyAddr, tHost, tPortNum)
	if c == nil {
		st := a.GetRulesPortStatus()
		t.Fatalf("命中「直连」的规则时应当直连成功，却被拒（rep=0x%02x，状态 %+v）", code, st)
	}
	defer c.Close()
	if _, err := io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(c)
	if !strings.Contains(string(body), "direct-ok") {
		t.Fatalf("直连应当真的到达目标，实际收到 %q", string(body))
	}
	if n := upstreamConns.Load(); n != 0 {
		t.Fatalf("命中直连的规则时一次都不该经过节点上游，实际 %d 次", n)
	}
	// 【这条是"真的绕开了前置"的硬证据】前置一跳被拨了几次是可观测的：
	// 直连这条路必须一次都不碰它。
	if n := frontDials.Load(); n != 0 {
		t.Fatalf("显式直连必须绕开全部前置，实际前置被拨了 %d 次", n)
	}
}

// TestRuleRoutesThroughNamedNode 是本期核心之二：命中某个节点时**真的从它出去**。
func TestRuleRoutesThroughNamedNode(t *testing.T) {
	upAddr, upstreamConns, upTargets := fakeUpstreamWithTargets(t)
	// 目标故意写一个"域名"：SOCKS5 出口会把域名原样交给上游（不需要真解析）。
	host := "only-through-node.example"
	upHost, upPortStr, _ := net.SplitHostPort(upAddr)
	_ = upHost
	_ = upPortStr

	gp := freeBase(t, 19600, 1)
	a, frontDials, _ := rulesPortTestApp(t, upAddr, gp, []config.Rule{
		{Type: config.RuleTypeDomain, Value: host, Action: "n1", Enabled: true},
	}, config.ActionDirect) // 默认直连：只有那条规则命中才会走节点

	proxyAddr := waitRulesPortRunning(t, a, gp)

	c, code := rulesPortTestProxy(t, proxyAddr, host, 443)
	if c == nil {
		t.Fatalf("命中节点的规则时应当建立链路，却被拒（rep=0x%02x）", code)
	}
	defer c.Close()

	select {
	case target := <-upTargets:
		if target != host+":443" {
			t.Fatalf("上游收到的目标应当是 %s:443，实际 %q", host, target)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("命中节点的规则时上游应当收到请求（说明真的从那个节点出去了）")
	}
	if n := upstreamConns.Load(); n == 0 {
		t.Fatal("上游应当被连过")
	}
	// 走节点 = 先经它自己的前置（这个节点配的是全局前置），前置必须被拨过
	if n := frontDials.Load(); n == 0 {
		t.Fatal("命中节点时应当经过该节点自己的前置")
	}
}

// TestRuleNotMatchedFallsBackToDefaultAction 锁死"未命中走默认动作"。
//
// 两条路都要验：默认动作=节点时未命中要从节点出去；默认动作=直连时未命中要直连。
func TestRuleNotMatchedFallsBackToDefaultAction(t *testing.T) {
	t.Run("默认动作=节点", func(t *testing.T) {
		upAddr, _, upTargets := fakeUpstreamWithTargets(t)
		gp := freeBase(t, 19100, 1)
		a, frontDials, _ := rulesPortTestApp(t, upAddr, gp, []config.Rule{
			{Type: config.RuleTypeDomain, Value: "matched.example", Action: config.ActionDirect, Enabled: true},
		}, "n1")
		proxyAddr := waitRulesPortRunning(t, a, gp)

		c, code := rulesPortTestProxy(t, proxyAddr, "unmatched.example", 80)
		if c == nil {
			t.Fatalf("未命中时应当走默认动作（节点），却被拒：rep=0x%02x", code)
		}
		defer c.Close()
		select {
		case target := <-upTargets:
			if target != "unmatched.example:80" {
				t.Fatalf("上游收到的目标应当是 unmatched.example:80，实际 %q", target)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("未命中时应当从默认节点出去")
		}
		if n := frontDials.Load(); n == 0 {
			t.Fatal("走默认节点时应当经过它的前置")
		}
	})

	t.Run("默认动作=直连", func(t *testing.T) {
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, "default-direct")
		}))
		defer target.Close()
		tHost, tPort, _ := net.SplitHostPort(strings.TrimPrefix(target.URL, "http://"))
		tPortNum, _ := strconv.Atoi(tPort)

		upAddr, upstreamConns, _ := fakeUpstreamWithTargets(t)
		gp := freeBase(t, 19200, 1)
		a, frontDials, _ := rulesPortTestApp(t, upAddr, gp, []config.Rule{
			{Type: config.RuleTypeDomain, Value: "matched.example", Action: "n1", Enabled: true},
		}, "") // 空 = 直连
		proxyAddr := waitRulesPortRunning(t, a, gp)

		c, code := rulesPortTestProxy(t, proxyAddr, tHost, tPortNum)
		if c == nil {
			t.Fatalf("未命中且默认直连时应当能连上（真的不经前置）：rep=0x%02x", code)
		}
		defer c.Close()
		_, _ = io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
		body, _ := io.ReadAll(c)
		if !strings.Contains(string(body), "default-direct") {
			t.Fatalf("默认直连应当真的到达目标，实际 %q", string(body))
		}
		if n := upstreamConns.Load(); n != 0 {
			t.Fatalf("默认直连时一次都不该经过节点上游，实际 %d 次", n)
		}
		if n := frontDials.Load(); n != 0 {
			t.Fatalf("默认直连必须绕开全部前置，实际前置被拨了 %d 次", n)
		}
	})
}

// TestRuleOrderIsFirstMatchWins 锁死"自上而下、首个命中"在**整条链路**上成立。
func TestRuleOrderIsFirstMatchWins(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "target-hit")
	}))
	defer target.Close()
	tHost, tPort, _ := net.SplitHostPort(strings.TrimPrefix(target.URL, "http://"))
	tPortNum, _ := strconv.Atoi(tPort)

	upAddr, _, upTargets := fakeUpstreamWithTargets(t)
	gp := freeBase(t, 19300, 1)

	// 先直连、后走节点：两条都命中（后缀规则），靠前的那条生效
	a, _, _ := rulesPortTestApp(t, upAddr, gp, []config.Rule{
		{Type: config.RuleTypeDomainSuffix, Value: tHost, Action: config.ActionDirect, Enabled: true},
		{Type: config.RuleTypeDomainKeyword, Value: strings.Split(tHost, ".")[0], Action: "n1", Enabled: true},
	}, "")
	proxyAddr := waitRulesPortRunning(t, a, gp)

	c, code := rulesPortTestProxy(t, proxyAddr, tHost, tPortNum)
	if c == nil {
		t.Fatalf("应当命中第一条（直连），却被拒：rep=0x%02x", code)
	}
	defer c.Close()
	_, _ = io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
	body, _ := io.ReadAll(c)
	if !strings.Contains(string(body), "target-hit") {
		t.Fatalf("应当直连到目标，实际 %q", string(body))
	}
	select {
	case target := <-upTargets:
		t.Fatalf("第一条规则命中之后就不该再走节点，但上游收到了 %q", target)
	case <-time.After(400 * time.Millisecond):
	}

	// 把两条调换顺序：同一次访问必须改走节点 —— 这就是"顺序敏感"
	mustRules(t, a, []config.Rule{
		{Type: config.RuleTypeDomainKeyword, Value: strings.Split(tHost, ".")[0], Action: "n1", Enabled: true},
		{Type: config.RuleTypeDomainSuffix, Value: tHost, Action: config.ActionDirect, Enabled: true},
	}, "")
	proxyAddr2 := waitRulesPortRunning(t, a, gp)
	c2, code2 := rulesPortTestProxy(t, proxyAddr2, tHost, tPortNum)
	if c2 == nil {
		t.Fatalf("换序之后应当走节点，却被拒：rep=0x%02x", code2)
	}
	defer c2.Close()
	select {
	case target := <-upTargets:
		if target != tHost+":"+strconv.Itoa(tPortNum) {
			t.Fatalf("上游应当收到 %s:%d，实际 %q", tHost, tPortNum, target)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("换序之后应当从节点出去")
	}
}

// TestDisabledRuleDoesNotMatchButStaysConfigured 锁死 Enabled=false 的语义。
func TestDisabledRuleDoesNotMatchButStaysConfigured(t *testing.T) {
	upAddr, _, upTargets := fakeUpstreamWithTargets(t)
	gp := freeBase(t, 19400, 1)
	a, _, _ := rulesPortTestApp(t, upAddr, gp, []config.Rule{
		{Type: config.RuleTypeDomain, Value: "off.example", Action: "n1", Enabled: false},
	}, "") // 默认直连
	proxyAddr := waitRulesPortRunning(t, a, gp)

	// 停用的规则不参与匹配：这个目标应当走默认（直连），于是连不上那个
	// "域名"（本机没有 DNS 能解析它，直连必然失败），而上游一次都不该被碰
	c, _ := rulesPortTestProxy(t, proxyAddr, "off.example", 80)
	if c != nil {
		c.Close()
	}
	select {
	case target := <-upTargets:
		t.Fatalf("停用的规则不该参与匹配，但上游收到了 %q", target)
	case <-time.After(500 * time.Millisecond):
	}
	// 规则本身必须还在配置里（用户只是"先关掉看看效果"）
	s := a.Settings()
	if len(s.Rules) != 1 || s.Rules[0].Enabled {
		t.Fatalf("停用的规则必须保留在配置里，实际 %+v", s.Rules)
	}
	// 再打开就该生效
	mustRules(t, a, []config.Rule{
		{Type: config.RuleTypeDomain, Value: "off.example", Action: "n1", Enabled: true},
	}, "")
	c2, code := rulesPortTestProxy(t, waitRulesPortRunning(t, a, gp), "off.example", 80)
	if c2 == nil {
		t.Fatalf("打开规则后应当走节点，却被拒：rep=0x%02x", code)
	}
	defer c2.Close()
	select {
	case target := <-upTargets:
		if target != "off.example:80" {
			t.Fatalf("上游应当收到 off.example:80，实际 %q", target)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("打开规则后应当从节点出去")
	}
}

// ---------------------------------------------------------------------------
// 四、规则指向一个不存在的节点：fail-closed，绝不静默直连
// ---------------------------------------------------------------------------

func TestRuleToMissingNodeFailsClosed(t *testing.T) {
	upAddr, upstreamConns, _ := fakeUpstreamWithTargets(t)
	gp := freeBase(t, 19000, 1)
	a, _, _ := rulesPortTestApp(t, upAddr, gp, []config.Rule{
		{Type: config.RuleTypeDomain, Value: "gone.example", Action: "deleted-node", Enabled: true},
	}, config.ActionDirect)
	proxyAddr := waitRulesPortRunning(t, a, gp)

	c, code := rulesPortTestProxy(t, proxyAddr, "gone.example", 443)
	if c != nil {
		c.Close()
		t.Fatal("规则指向不存在的节点时这条连接必须失败，绝不能静默直连")
	}
	if code == 0x00 {
		t.Fatalf("应当返回失败应答码，实际 rep=0x%02x", code)
	}
	if n := upstreamConns.Load(); n != 0 {
		t.Fatal("这条连接一个上游都不该被碰")
	}
}

// ---------------------------------------------------------------------------
// 五、状态：界面要能看清"在不在跑、为什么不在跑"
// ---------------------------------------------------------------------------

func TestRulesPortStatusReportsWhatIsRunning(t *testing.T) {
	upAddr, _, _ := fakeUpstreamWithTargets(t)
	gp := freeBase(t, 18900, 1)
	a, _, _ := rulesPortTestApp(t, upAddr, gp, []config.Rule{
		{Type: config.RuleTypeDomainSuffix, Value: "a.example", Action: "n1", Enabled: true},
		{Type: config.RuleTypeDomainSuffix, Value: "b.example", Action: config.ActionDirect, Enabled: false},
	}, "n1")

	waitRulesPortRunning(t, a, gp)
	st := a.GetRulesPortStatus()
	if !st.Enabled || st.Port != gp {
		t.Fatalf("状态里的端口不对：%+v", st)
	}
	if st.RuleCount != 1 {
		t.Fatalf("启用的规则数是 1（停用的不算），实际 %d", st.RuleCount)
	}
	if st.ExitCount != 1 {
		t.Fatalf("用到的出口数是 1，实际 %d", st.ExitCount)
	}
	if st.DefaultAction != "n1" {
		t.Fatalf("默认动作应当是 n1，实际 %q", st.DefaultAction)
	}
	if !strings.Contains(st.Addr, strconv.Itoa(gp)) {
		t.Fatalf("监听地址里应当带端口号，实际 %q", st.Addr)
	}
}

// TestRulesPortRestartsWhenRuleConfigChanges 确认"规则表整体替换"真的生效：
// 改了规则之后，**同一个目标**的出口跟着改。
func TestRulesPortRestartsWhenRuleConfigChanges(t *testing.T) {
	upAddr, _, upTargets := fakeUpstreamWithTargets(t)
	gp := freeBase(t, 18800, 1)
	a, _, _ := rulesPortTestApp(t, upAddr, gp, []config.Rule{
		{Type: config.RuleTypeDomain, Value: "x.example", Action: config.ActionDirect, Enabled: true},
	}, "")
	first := waitRulesPortRunning(t, a, gp)

	mustRules(t, a, []config.Rule{
		{Type: config.RuleTypeDomain, Value: "x.example", Action: "n1", Enabled: true},
	}, "")
	second := waitRulesPortRunning(t, a, gp)
	// 【为什么端口必须相同、地址必须能用】整体替换是"停旧的、起新的"，端口不变；
	// 这里同时确认换配置不会把端口换掉（那会让用户的浏览器指向一个死端口）。
	if second != first {
		t.Fatalf("换规则不该换端口：%q -> %q", first, second)
	}

	c, code := rulesPortTestProxy(t, second, "x.example", 443)
	if c == nil {
		t.Fatalf("换规则之后应当走节点，却被拒：rep=0x%02x", code)
	}
	defer c.Close()
	select {
	case <-upTargets:
	case <-time.After(4 * time.Second):
		t.Fatal("换规则之后同一个目标应当改从节点出去")
	}
}

// TestRulesPortUnrelatedSettingChangeKeepsListener 确认"改一个无关设置不会重建分流口"。
//
// 【为什么值得一条】SetSettings 会在保存**任何**设置时被调用（主题、日志上限……）。
// 若不带指纹地整体重启，用户改一次主题就会把正在用的隧道全部推倒重来。
func TestRulesPortUnrelatedSettingChangeKeepsListener(t *testing.T) {
	upAddr, _, _ := fakeUpstreamWithTargets(t)
	gp := freeBase(t, 18700, 1)
	a, _, _ := rulesPortTestApp(t, upAddr, gp, nil, "")

	s := a.Settings()
	s.Theme = "dark"
	s.LogLines = 1234
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	a.reconcileRulesPort()

	st := a.GetRulesPortStatus()
	if !st.Running || st.Port != gp {
		t.Fatalf("改无关设置不该把分流口停掉：%+v", st)
	}
	if st.Error != "" {
		t.Fatalf("不该记下失败原因：%q", st.Error)
	}
}

// TestRulesPortClosedWithApp 确认退出时端口真的被释放。
func TestRulesPortClosedWithApp(t *testing.T) {
	upAddr, _, _ := fakeUpstreamWithTargets(t)
	gp := freeBase(t, 18600, 1)
	a, _, _ := rulesPortTestApp(t, upAddr, gp, nil, "")
	waitRulesPortRunning(t, a, gp)

	a.Close()
	waitRulesPortStopped(t, gp)
	if st := a.GetRulesPortStatus(); st.Running {
		t.Fatalf("退出之后不该还在监听：%+v", st)
	}
}

// TestRulesPortDigestTracksReferencedNode 确认"改了被规则引用的节点"会重建出口。
//
// 【为什么必须有这条】分流出口是 DNS 解析之后连的那个远端；用户的服务器地址/凭据
// 改了而出口没重建，表现是"改完还是连旧的，重启程序才好"。
func TestRulesPortDigestTracksReferencedNode(t *testing.T) {
	upAddr, _, _ := fakeUpstreamWithTargets(t)
	gp := freeBase(t, 18500, 1)
	a, _, _ := rulesPortTestApp(t, upAddr, gp, []config.Rule{
		{Type: config.RuleTypeDomain, Value: "x.example", Action: "n1", Enabled: true},
	}, "")

	a.mu.RLock()
	before := a.rulePortDigestLockedForTest()
	a.mu.RUnlock()

	// 只改一个**不影响出口行为**的字段（别名）：指纹不该变
	a.mu.Lock()
	idx := a.cfg.Index("n1")
	a.cfg.Nodes[idx].Name = "改了别名"
	after := a.rulePortDigestLockedForTest()
	a.mu.Unlock()
	if before != after {
		t.Fatal("只改别名不该改变指纹（那会让隧道白白重建）")
	}

	// 改服务器地址：指纹必须变
	a.mu.Lock()
	a.cfg.Nodes[idx].Server = "127.0.0.2"
	changed := a.rulePortDigestLockedForTest()
	a.mu.Unlock()
	if changed == before {
		t.Fatal("改了被规则引用的节点地址，指纹必须变（否则出口不会重建）")
	}
}

// rulePortDigestLockedForTest 是给上面那条用例取指纹的小工具（调用方须持锁）。
func (a *App) rulePortDigestLockedForTest() string {
	return rulePortDigest(a.cfg.Settings, func(id string) (config.Node, bool) {
		idx := a.cfg.Index(id)
		if idx < 0 {
			return config.Node{}, false
		}
		return a.cfg.Nodes[idx], true
	})
}

// ---------------------------------------------------------------------------
// 六、老配置：载入后行为不变
// ---------------------------------------------------------------------------

// TestOldConfigLoadsWithRulesPortOff 是"老配置无缝兼容"在 app 层的落点。
func TestOldConfigLoadsWithRulesPortOff(t *testing.T) {
	upAddr, _, _ := fakeUpstreamWithTargets(t)
	upHost, upPortStr, _ := net.SplitHostPort(upAddr)
	upPort, _ := strconv.Atoi(upPortStr)

	base := freeBase(t, 18400, 1)
	a := newTestApp(t, []config.Node{{
		ID: "n1", Name: "A", Protocol: config.ProtocolSOCKS5,
		ListenHost: "127.0.0.1", ListenPort: base,
		Server: upHost, Port: upPort, Front: config.FrontDirect,
	}}, config.Front{Type: config.FrontTypeDirect})

	// 老配置里没有这三个键 → 全是零值，与"刚装上这个版本"完全一样
	a.syncRulesPort()
	a.reconcileRulesPort()

	st := a.GetRulesPortStatus()
	if st.Enabled || st.Running || st.RuleCount != 0 || st.ExitCount != 0 {
		t.Fatalf("老配置必须是「规则关闭、没有任何规则」：%+v", st)
	}
	if st.DefaultAction != "" {
		t.Fatalf("默认动作应当是空（= 直连），实际 %q", st.DefaultAction)
	}
	// 节点自己那条路一点没变
	if _, ok := a.GetNode("n1"); !ok {
		t.Fatal("老配置的节点必须照常可用")
	}
}

// TestRunRulesPortRejectedForUnknownTargetShape 只是把"路由器拿到 IP 也能工作"
// 这条边界钉住：第一期没有 IP 规则，所以 IP 目标应当落进默认动作。
func TestRulesPortIPFallsBackToDefaultAction(t *testing.T) {
	upAddr, _, upTargets := fakeUpstreamWithTargets(t)
	gp := freeBase(t, 18300, 1)
	a, _, _ := rulesPortTestApp(t, upAddr, gp, []config.Rule{
		{Type: config.RuleTypeDomainSuffix, Value: "example.com", Action: config.ActionDirect, Enabled: true},
	}, "n1")
	proxyAddr := waitRulesPortRunning(t, a, gp)

	// 目标写 IP 字面量：不该命中任何域名规则 → 走默认动作（节点）
	c, code := rulesPortTestProxy(t, proxyAddr, "203.0.113.7", 80)
	if c == nil {
		t.Fatalf("IP 目标应当走默认动作，却被拒：rep=0x%02x", code)
	}
	defer c.Close()
	select {
	case target := <-upTargets:
		if target != "203.0.113.7:80" {
			t.Fatalf("上游应当收到 203.0.113.7:80，实际 %q", target)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("IP 目标应当落进默认动作（第一期没有 IP 规则）")
	}
}

// TestRulesPortConnectionTableShowsRuleEntry 确认连接表里能看出"这条是从规则口进来的"。
func TestRulesPortConnectionTableShowsRuleEntry(t *testing.T) {
	upAddr, _, upTargets := fakeUpstreamWithTargets(t)
	gp := freeBase(t, 18200, 1)
	a, _, _ := rulesPortTestApp(t, upAddr, gp, []config.Rule{
		{Type: config.RuleTypeDomain, Value: "conn.example", Action: "n1", Enabled: true},
	}, "")
	proxyAddr := waitRulesPortRunning(t, a, gp)

	c, _ := rulesPortTestProxy(t, proxyAddr, "conn.example", 443)
	if c == nil {
		t.Fatal("应当建立链路")
	}
	defer c.Close()
	<-upTargets

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, r := range a.Connections() {
			if r.Target == "conn.example:443" {
				if r.Node != rulePortName {
					t.Fatalf("连接表里这一行的出口名应当是 %q，实际 %q", rulePortName, r.Node)
				}
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("连接表里应当出现这条连接，实际 %+v", a.Connections())
}
