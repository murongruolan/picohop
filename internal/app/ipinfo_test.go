package app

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

// ------------------------------------------------------------------
// 规则表（纯函数）
// ------------------------------------------------------------------
//
// 【为什么规则要单测到这种程度】"三个源怎么定一个 IP"是这套逻辑里唯一
// 会**悄悄**出错的地方：选错了照样能显示出一个 IP，看起来一切正常，
// 只是那个 IP 是错的那一层出口。所以每一种源组合都必须钉死。

// TestPickLocalIPRules 覆盖需求里逐条列出的规则。
func TestPickLocalIPRules(t *testing.T) {
	const (
		p1 = "93.184.216.7"
		p2 = "93.184.216.8"
		p3 = "93.184.216.9"
	)
	srcA, srcB, srcC := defaultIPSources[0].name, defaultIPSources[1].name, defaultIPSources[2].name

	okR := func(name, ip string) sourceResult { return sourceResult{name: name, IP: ip, OK: true} }
	badR := func(name string) sourceResult { return sourceResult{name: name, OK: false, err: "超时"} }

	cases := []struct {
		name    string
		results []sourceResult
		// endpoints 是"这一轮一共问了几个源"；0 表示按"结果里没有仍在超时的 A"
		// 推断（见下面 pickLocalIP 调用处的说明）。
		endpoints int
		wantIP    string
		wantSrc   string
		reasonSub string // 理由里必须出现的片段；空表示不做断言
	}{
		{
			name:      "三同：用该值",
			results:   []sourceResult{okR(srcA, p1), okR(srcB, p1), okR(srcC, p1)},
			wantIP:    p1,
			wantSrc:   srcA,
			reasonSub: "三个源一致",
		},
		{
			name:    "两同一异：A 是异类，用 B/C 的相同值",
			results: []sourceResult{okR(srcA, p1), okR(srcB, p2), okR(srcC, p2)},
			wantIP:  p2,
			wantSrc: srcB,
		},
		{
			name:    "两同一异：B 是异类，用 A/C 的相同值",
			results: []sourceResult{okR(srcA, p1), okR(srcB, p2), okR(srcC, p1)},
			wantIP:  p1,
			wantSrc: srcA,
		},
		{
			name:    "两同一异：C 是异类，用 A/B 的相同值",
			results: []sourceResult{okR(srcA, p1), okR(srcB, p1), okR(srcC, p2)},
			wantIP:  p1,
			wantSrc: srcA,
		},
		{
			name:      "三异：用 A",
			results:   []sourceResult{okR(srcA, p1), okR(srcB, p2), okR(srcC, p3)},
			wantIP:    p1,
			wantSrc:   srcA,
			reasonSub: "各不相同",
		},
		{
			name:      "A 失败+两同：用那个相同值",
			results:   []sourceResult{badR(srcA), okR(srcB, p2), okR(srcC, p2)},
			wantIP:    p2,
			wantSrc:   srcB,
			reasonSub: "一致",
		},
		{
			// 需求："A 不可用/失败 → 降级：剩下两个也不同 → 用 C"
			name:      "A 失败+两异：降级用 C",
			results:   []sourceResult{badR(srcA), okR(srcB, p2), okR(srcC, p3)},
			wantIP:    p3,
			wantSrc:   srcC,
			reasonSub: "降级",
		},
		{
			name:    "A/B 都失败：用 C",
			results: []sourceResult{badR(srcA), badR(srcB), okR(srcC, p3)},
			wantIP:  p3,
			wantSrc: srcC,
		},
		{
			name:      "全部失败：定不出 IP",
			results:   []sourceResult{badR(srcA), badR(srcB), badR(srcC)},
			wantIP:    "",
			wantSrc:   "",
			reasonSub: "没有可用的公网 IP",
		},
		{
			// 只到了两个源（渐进中间态）：剩下两个相同照样立刻可用。
			// 【为什么要 pin 理由】这一轮一共问了三个源、只回来两个，
			// 理由栏**不能**说"三个源一致" —— 那是在替第三个还没答的源撒谎。
			name:      "只有两个源到达且相同：用该值，但理由不能说三同",
			results:   []sourceResult{okR(srcA, p1), okR(srcB, p1)},
			endpoints: 3,
			wantIP:    p1,
			wantSrc:   srcA,
			reasonSub: "有 2 个源一致",
		},
		{
			// 第三个源确实失败了（不是"还没回来"）：上面那条用 srcA 推断会误判，
			// 所以这里显式给出 endpoints=3。
			name:      "第三个源失败而前两个相同：仍取该值",
			results:   []sourceResult{okR(srcA, p1), okR(srcB, p1), badR(srcC)},
			endpoints: 3,
			wantIP:    p1,
			wantSrc:   srcA,
			reasonSub: "有 2 个源一致",
		},
		{
			// 空串必须被当成"这个源没答"，绝不能拿去凑共识：
			// A 答空、B/C 都答空的话，"两个空字符串一致"会得出一个空的"共识"。
			name:    "空 IP 不算成功",
			results: []sourceResult{{name: srcA, IP: "", OK: true}, okR(srcB, p2), okR(srcC, p2)},
			wantIP:  p2,
			wantSrc: srcB,
		},
		{
			// A 答空 → 视同 A 不可用；B/C 又不同 → 按降级链取 C
			name:      "空 IP 视同 A 不可用，降级取 C",
			results:   []sourceResult{{name: srcA, IP: "", OK: true}, okR(srcB, p2), okR(srcC, p3)},
			wantIP:    p3,
			wantSrc:   srcC,
			reasonSub: "降级",
		},
		{
			// 有源"答了"、但答的不是能当公网出口的东西（内网地址）：定不出 IP，
			// 而理由不能写成"三个源都没答" —— 那会把排查方向指反。
			name: "答了但也定不出：理由不能说成三家全没答",
			results: []sourceResult{
				{name: srcA, IP: "192.168.1.1", OK: true},
				{name: srcB, IP: "10.0.0.5", OK: true},
				{name: srcC, IP: "127.0.0.1", OK: true},
			},
			wantIP:    "",
			wantSrc:   "",
			reasonSub: "没有可用的公网 IP",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			endpoints := tc.endpoints
			if endpoints == 0 {
				// 没显式给出"一共问了几个源"时按结果推断：结果是"定长 3、
				// 失败位就留空壳"的完整表（见 badR），所以长度就是源数；
				// 唯独"只到了两个源"那种中间态必须由用例显式声明。
				if len(tc.results) == 2 && tc.results[0].name == srcA {
					endpoints = 1
				} else {
					endpoints = len(tc.results)
				}
			}
			ip, source, reason := pickLocalIP(tc.results, endpoints)
			if ip != tc.wantIP || source != tc.wantSrc {
				t.Fatalf("pickLocalIP = (%q,%q)，期望 (%q,%q)；理由=%q", ip, source, tc.wantIP, tc.wantSrc, reason)
			}
			if reason == "" {
				t.Fatal("理由不能为空：排查时要靠它说明为什么选这个源")
			}
			// "三个源一致"这句话只有在真的三个源都这么说时才允许出现 ——
			// 渐进中间态（只回来两个）里说出它就是撒谎，而它会进日志供人排查。
			if strings.Contains(reason, "三个源一致") && endpoints != 3 {
				t.Fatalf("只问了 %d 个源，理由里不该出现「三个源一致」：%q", endpoints, reason)
			}
			if tc.reasonSub != "" && !strings.Contains(reason, tc.reasonSub) {
				t.Fatalf("理由 %q 里应当包含 %q", reason, tc.reasonSub)
			}
		})
	}
}

// TestPickLocalIPRejectsUnusableIPs 钉死"看着像成功、其实是垃圾值"的几种情况。
func TestPickLocalIPRejectsUnusableIPs(t *testing.T) {
	name := defaultIPSources[0].name
	for _, raw := range []string{"", "127.0.0.1", "10.1.2.3", "192.168.1.1", "169.254.1.1", "999.1.1.1", "不是IP"} {
		ip, _, _ := pickLocalIP([]sourceResult{{name: name, IP: raw, OK: true}}, 1)
		if ip != "" {
			t.Fatalf("%q 不该被当成可用的本机 IP，却返回了 %q", raw, ip)
		}
	}
}

// ------------------------------------------------------------------
// HTML/文本解析
// ------------------------------------------------------------------

// TestParseIPSources 覆盖三个源各自的解析：真实页面片段 + 改版后的失败样本。
func TestParseIPSources(t *testing.T) {
	cases := []struct {
		name    string
		parse   func(string, bool) (string, string, error)
		body    string
		want    string
		wantErr bool
	}{
		{
			name:  "ip138 真实页面片段",
			parse: parseIP138,
			body: `<!DOCTYPE html><html><head><meta charset="utf-8"/>` +
				`<title>您的IP地址是：93.184.216.7</title></head><body>` +
				`<div class="view"><span>您的iP地址是：</span><span>[ 93.184.216.7 ]</span></div>` +
				`<p>来自：中国 河北 保定 莲池 电信</p></body></html>`,
			want: "93.184.216.7",
		},
		{
			// 改版样本：页面结构还在、但 IP 不见了（JS 渲染或换了字段名）
			name:    "ip138 改版后解析不出（必须当失败）",
			parse:   parseIP138,
			body:    `<html><body><div class="view"><span>正在加载…</span></div></body></html>`,
			wantErr: true,
		},
		{
			name:    "ip138 页面里只有内网地址时也算失败",
			parse:   parseIP138,
			body:    `<html><body><p>来自：本地 192.168.1.1</p><p>调试 127.0.0.1</p></body></html>`,
			wantErr: true,
		},
		{
			name:  "guazhan 锚 id=ipAddress",
			parse: parseGuazhan,
			body: `<html><body><div class="ip-display">` +
				`<div class="ip-label">您的公网IP地址</div>` +
				`<div class="ip-address" id="ipAddress">93.184.216.7</div>` +
				`<div class="ip-type">IPv4 地址</div></div>` +
				`<table><tr><td class="label">IP地址</td><td class="value">93.184.216.7` +
				`<button onclick="copyToClipboard('93.184.216.7')">复制</button></td></tr></table>` +
				`</body></html>`,
			want: "93.184.216.7",
		},
		{
			name:    "guazhan 改版（id 没了、值也不在）失败",
			parse:   parseGuazhan,
			body:    `<html><body><div class="ip-address">--</div></body></html>`,
			wantErr: true,
		},
		{
			name:  "guazhan 锚点丢了但正文还有 IP 时仍能兜住",
			parse: parseGuazhan,
			body:  `<html><body><p>您的公网IP地址 93.184.216.7</p><p>来自 中国</p></body></html>`,
			want:  "93.184.216.7",
		},
		{
			name:  "纯文本源：正文就是一行 IP",
			parse: parsePlainIP,
			body:  "93.184.216.7",
			want:  "93.184.216.7",
		},
		{
			name:  "纯文本源：IP 后面还有换行",
			parse: parsePlainIP,
			body:  "93.184.216.7\n",
			want:  "93.184.216.7",
		},
		{
			name:  "纯文本源：前面有别的数字也不算错（取第一个合法的）",
			parse: parsePlainIP,
			body:  "port 8080 ip 93.184.216.7",
			want:  "93.184.216.7",
		},
		{
			name:    "纯文本源：错误页当成失败，不能返回空串当成功",
			parse:   parsePlainIP,
			body:    "403 Forbidden",
			wantErr: true,
		},
		{
			name:    "纯文本源：只有内网地址时失败",
			parse:   parsePlainIP,
			body:    "your ip is 10.0.0.5",
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _, err := tc.parse(tc.body, true)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("应当报错（页面改版必须当该源失败），却返回 %q", got)
				}
				if got != "" {
					t.Fatalf("失败时不该返回任何 IP，实际返回 %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("不该报错：%v", err)
			}
			if got != tc.want {
				t.Fatalf("解析结果 = %q，期望 %q", got, tc.want)
			}
		})
	}
}

// TestParseIP138Note 钉死 ip138 的"来自：…"是**备注**（进日志），不是判决依据。
func TestParseIP138Note(t *testing.T) {
	body := `<html><head><title>您的IP地址是：93.184.216.7</title></head><body>` +
		`<div class="view"><span>您的iP地址是：</span><span>[ 93.184.216.7 ]</span></div>` +
		`<p>来自：中国 河北 保定 莲池 电信</p></body></html>`
	ip, note, err := parseIP138(body, false)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if ip != "93.184.216.7" {
		t.Fatalf("IP 解析错：%q", ip)
	}
	if !strings.Contains(note, "河北") || !strings.Contains(note, "电信") {
		t.Fatalf("地区备注应当抠出「中国 河北 保定 莲池 电信」那一行，实际 %q", note)
	}
	// 抠不到地区不算失败：IP 才是这个源存在的意义
	ip2, note2, err2 := parseIP138(`<html><body><p>93.184.216.7</p></body></html>`, false)
	if err2 != nil || ip2 != "93.184.216.7" {
		t.Fatalf("没有地区行时仍应给出 IP：ip=%q err=%v", ip2, err2)
	}
	if note2 != "" {
		t.Fatalf("没有地区行时备注应为空，实际 %q", note2)
	}
}

// TestParseIPv4AndValidPublicIP 钉死"像 IP 的字符串"与"可用作公网出口"的分界。
func TestParseIPv4AndValidPublicIP(t *testing.T) {
	if got := parseIPv4("999.1.1.1"); got != "" {
		t.Fatalf("999.1.1.1 应被整体拒绝（不能退化成 99.1.1.1），实际 %q", got)
	}
	if got := parseIPv4("027.187.130.163"); got != "27.187.130.163" {
		t.Fatalf("前导零应被规范化，实际 %q", got)
	}
	if got := parseIPv4("1.2.3"); got != "" {
		t.Fatalf("段数不对应被拒绝，实际 %q", got)
	}

	// 文档保留段（RFC 5737）：只有测试会拿它当"公网 IP"，
	// allowTestNet=false 时必须拒绝 —— 真实出口不可能是这些段。
	// 注意假服务器**不**需要这个开关：下面各测试用的都是真实公网地址，
	// 所以"能否被判定为公网 IP"这条规则在测试里走的是和线上一样的分支。
	if validPublicIP("198.51.100.7", false) {
		t.Fatal("198.51.100.0/24 是文档保留段，真实规则里不该算公网 IP")
	}
	if !validPublicIP("27.187.130.163", false) {
		t.Fatal("27.187.130.163 是本次实测的真实出口 IP，必须算公网 IP")
	}
	if !validPublicIP("93.184.216.7", false) {
		t.Fatal("93.184.216.34 是真实公网地址（example.com），必须算公网 IP")
	}
	if !validPublicIP("198.51.100.7", true) {
		t.Fatal("测试模式应允许文档保留段")
	}
}

// ------------------------------------------------------------------
// 详情接口
// ------------------------------------------------------------------

// TestSplitDetailTemplate 钉死"配置怎么变成 URL"。
//
// 拼错的后果是 404，而 404 只会表现为"详情查不到" —— 很容易被当成网络问题，
// 所以这一处单独测。
func TestSplitDetailTemplate(t *testing.T) {
	if got := detailURL("https://ipinfo.io/{ip}/json", "1.2.3.4"); got != "https://ipinfo.io/1.2.3.4/json" {
		t.Fatalf("{ip} 模板拼错：%q", got)
	}
	if got := detailURL("https://ipinfo.io/json", "1.2.3.4"); got != "https://ipinfo.io/json/1.2.3.4" {
		t.Fatalf("无占位符时应把 IP 接在后面：%q", got)
	}
	if got := detailURL("https://ipinfo.io/", "1.2.3.4"); got != "https://ipinfo.io/1.2.3.4" {
		t.Fatalf("模板以 / 结尾时不该再多一个 /：%q", got)
	}
}

// TestQueryIPDetailParsesIPInfoShape 详情接口的解析与原来的单源解析完全同构。
func TestQueryIPDetailParsesIPInfoShape(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 【关键断言】必须是"按 IP 查"：路径里要带上定出来的那个 IP
		if r.URL.Path != "/93.184.216.7/json" {
			t.Errorf("详情请求路径 = %q，期望 /93.184.216.7/json", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ip":"93.184.216.7","city":"保定","region":"河北","country":"CN",`+
			`"loc":"38.0414,114.4786","org":"AS4134 CHINANET BACKBONE",`+
			`"postal":"071000","timezone":"Asia/Shanghai"}`)
	}))
	defer server.Close()

	a := &App{}
	info, err := a.queryIPDetail(context.Background(), server.URL+"/{ip}/json", "93.184.216.7")
	if err != nil {
		t.Fatalf("详情查询失败：%v", err)
	}
	if info.Country != "CN" || info.City != "保定" || info.Region != "河北" {
		t.Fatalf("国家/城市/地区解析错：%+v", info)
	}
	if info.Lat != "38.0414" || info.Lon != "114.4786" {
		t.Fatalf("经纬度解析错：%+v", info)
	}
	if info.ASN != "AS4134" || info.Org != "CHINANET BACKBONE" {
		t.Fatalf("自治域拆分错：asn=%q org=%q", info.ASN, info.Org)
	}
	if info.Timezone != "Asia/Shanghai" || info.Postal != "071000" {
		t.Fatalf("时区/邮编解析错：%+v", info)
	}
}

// TestDetailFailureStillShowsIP 详情失败**不能**影响 IP 的显示。
func TestDetailFailureStillShowsIP(t *testing.T) {
	ipSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "93.184.216.7")
	}))
	defer ipSrv.Close()
	// 详情站一律 500
	detailSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer detailSrv.Close()

	a := newTestApp(t, nil, config.Front{})
	info := a.fetchIPInfo(context.Background(), nil, nil,
		[]ipSource{
			{name: "a", url: ipSrv.URL, parse: parsePlainIP},
			{name: "b", url: ipSrv.URL, parse: parsePlainIP},
			{name: "c", url: ipSrv.URL, parse: parsePlainIP},
		}, detailSrv.URL+"/{ip}/json", ipSrv.Client())

	if info.IP != "93.184.216.7" {
		t.Fatalf("详情失败不该影响 IP 显示，实际 IP=%q", info.IP)
	}
	if info.Err != "" {
		t.Fatalf("详情失败不该写成 Err（那会让界面以为 IP 也没拿到）：%q", info.Err)
	}
	if info.DetailErr == "" {
		t.Fatal("详情失败必须留下原因，否则排查时无从下手")
	}
	if info.City != "" || info.Country != "" {
		t.Fatalf("详情失败时地区字段应为空：%+v", info)
	}
}

// ------------------------------------------------------------------
// 每源超时 / 并行
// ------------------------------------------------------------------

// TestPerSourceTimeoutIsShort 钉死"单个源卡住不会拖住整体"。
func TestPerSourceTimeoutIsShort(t *testing.T) {
	if ipSourceTimeout > 3*time.Second {
		t.Fatalf("每源超时必须短（需求 2.5~3 秒），现在是 %v", ipSourceTimeout)
	}
	// 卡住的源：睡眠远超过每源预算
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 可被取消的等待（睡满两格 = 5 秒，远超每源 2.5 秒的预算）：
		// 客户端超时断开后服务端处理器立刻返回，否则 httptest.Server.Close
		// 还要额外等它睡完，白白拖慢整个包。
		timer := time.NewTimer(2 * ipSourceTimeout)
		defer timer.Stop()
		select {
		case <-r.Context().Done():
			return
		case <-timer.C:
		}
		fmt.Fprint(w, "93.184.216.7")
	}))
	defer slow.Close()

	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "93.184.216.9")
	}))
	defer fast.Close()

	a := newTestApp(t, nil, config.Front{})
	start := time.Now()
	info := a.fetchIPInfo(context.Background(), nil, nil,
		[]ipSource{
			{name: "slow", url: slow.URL, parse: parsePlainIP},
			{name: "fast", url: fast.URL, parse: parsePlainIP},
		}, fast.URL+"/detail/{ip}/json", fast.Client())
	elapsed := time.Since(start)

	// 总耗时应当是"一格超时"，而不是"两格相加"，更不是睡满 7.5 秒。
	// 【详情模板不能留空】空模板会回落到内置默认（真实 ipinfo.io），
	// 那样这个"本地超时"用例就偷偷跑了一次真实网络请求 —— 也会跟着把耗时算进来。
	if elapsed > 2*ipSourceTimeout {
		t.Fatalf("总耗时 %v 超过了一个源的预算（%v）：说明慢源把整体拖住了", elapsed, ipSourceTimeout)
	}
	if info.IP != "93.184.216.9" {
		t.Fatalf("快源的值应当被采用，实际 %q", info.IP)
	}
	var slowRes *IPSourceResult
	for i := range info.Sources {
		if info.Sources[i].Name == "slow" {
			slowRes = &info.Sources[i]
		}
	}
	if slowRes == nil || slowRes.OK {
		t.Fatalf("超时的源必须被记为失败：%+v", info.Sources)
	}
	if !strings.Contains(slowRes.Err, "超时") {
		t.Fatalf("失败原因应当写明超时，实际 %q", slowRes.Err)
	}
}

// ------------------------------------------------------------------
// 渐进显示
// ------------------------------------------------------------------

// TestFirstSourceGivesValueBeforeSlowSourceReturns 是需求里最核心的那条：
// 用一个可控延迟的假服务器断言 —— 慢源还没回来时，就已经拿到了值。
func TestFirstSourceGivesValueBeforeSlowSourceReturns(t *testing.T) {
	slowHit := make(chan struct{}, 1)
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case slowHit <- struct{}{}:
		default:
		}
		// 可被取消的等待（睡满两格 = 5 秒，远超每源 2.5 秒的预算）：
		// 客户端超时断开后服务端处理器立刻返回，否则 httptest.Server.Close
		// 还要额外等它睡完，白白拖慢整个包。
		timer := time.NewTimer(2 * ipSourceTimeout)
		defer timer.Stop()
		select {
		case <-r.Context().Done():
			return
		case <-timer.C:
		}
		fmt.Fprint(w, "93.184.216.8")
	}))
	defer slow.Close()

	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "93.184.216.9")
	}))
	defer fast.Close()

	a := newTestApp(t, nil, config.Front{})
	var progress []IPInfo
	start := time.Now()
	info := a.fetchIPInfo(context.Background(), func(s IPInfo) {
		progress = append(progress, s)
	}, nil,
		[]ipSource{
			{name: "fast", url: fast.URL, parse: parsePlainIP},
			{name: "slow", url: slow.URL, parse: parsePlainIP},
		}, fast.URL+"/detail/{ip}/json", fast.Client())
	elapsed := time.Since(start)

	if len(progress) == 0 {
		t.Fatal("第一个源到达时就该推一次中间态，实际一次都没有")
	}
	if progress[0].IP != "93.184.216.9" {
		t.Fatalf("中间态的 IP = %q，期望快源的值", progress[0].IP)
	}
	// 慢源确实被请求过（说明这一轮真的在等它），但它没能改变结论
	select {
	case <-slowHit:
	default:
		t.Fatal("慢源应当被请求过")
	}
	// 总耗时应当只有"慢源出局"这一格（快源几乎立刻答了），
	// 而不是等它睡满两格（5 秒）—— 那就是"慢源把整体拖住"了。
	if elapsed >= 2*ipSourceTimeout {
		t.Fatalf("不该等慢源睡满：耗时 %v", elapsed)
	}
	if info.IP != "93.184.216.9" {
		t.Fatalf("最终结论应为快源的值，实际 %q", info.IP)
	}
}

// TestProgressAndFinalCallbackContract 钉死两个回调的分工：
// 中间态只在 IP 首次可用/IP 变化时推，收口回调一定调一次。
func TestProgressAndFinalCallbackContract(t *testing.T) {
	t.Run("三个源答案相同时中间态只推一次", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, "93.184.216.7")
		}))
		defer srv.Close()

		a := newTestApp(t, nil, config.Front{})
		premature := 0
		finals := 0
		info := a.fetchIPInfo(context.Background(),
			func(s IPInfo) {
				if s.IP == "" {
					premature++
				}
			},
			func(IPInfo) { finals++ },
			[]ipSource{
				{name: "a", url: srv.URL, parse: parsePlainIP},
				{name: "b", url: srv.URL, parse: parsePlainIP},
				{name: "c", url: srv.URL, parse: parsePlainIP},
			}, srv.URL+"/{ip}/json", srv.Client())

		if finals != 1 {
			t.Fatalf("收口回调应当且只应当调用一次，实际 %d 次", finals)
		}
		if premature != 0 {
			t.Fatalf("绝不推「还没有 IP」的中间态（那等于没推）：%d 次", premature)
		}
		if info.IP != "93.184.216.7" {
			t.Fatalf("最终 IP = %q", info.IP)
		}
	})
}

// TestProgressiveCacheIsImmediate 渐进缓存的对外语义：
// 立刻返回（不等网络）、后台收口、收口后带回详情。
func TestProgressiveCacheIsImmediate(t *testing.T) {
	release := make(chan struct{})
	releaseOnce := func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}
	ipSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		fmt.Fprint(w, "93.184.216.7")
	}))
	defer ipSrv.Close()
	defer releaseOnce()

	detailSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "93.184.216.7") {
			t.Errorf("详情必须带上前一步定出来的 IP，实际路径 %q", r.URL.Path)
		}
		fmt.Fprint(w, `{"ip":"93.184.216.7","city":"保定","region":"河北","country":"CN"}`)
	}))
	defer detailSrv.Close()

	restore := swapIPSourcesForTest(t, ipSrv, detailSrv)
	defer restore()

	a := newTestApp(t, nil, config.Front{})
	start := time.Now()
	first := a.IPInfoState()
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("IPInfoState 必须立刻返回（不阻塞网络），实际耗时 %v", elapsed)
	}
	if first.Done || first.Info.IP != "" {
		t.Fatalf("第一份快照应当是空壳（后台刚开始取），实际 %+v", first)
	}

	// 放行假站：后台那轮应当收口
	releaseOnce()
	deadline := time.Now().Add(10 * time.Second)
	var st IPInfoState
	for time.Now().Before(deadline) {
		st = a.IPInfoState()
		if st.Done && st.Info.IP != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st.Info.IP != "93.184.216.7" {
		t.Fatalf("后台取证没能定出 IP：%+v", st)
	}
	if !st.Done {
		t.Fatalf("后台取证没能收口：%+v", st)
	}
	if st.Info.City != "保定" {
		t.Fatalf("收口后应带上详情（详情失败也不能算失败）：%+v", st.Info)
	}
}

// TestStaleRules 钉死"什么时候该重取"。
func TestStaleRules(t *testing.T) {
	now := time.Now()
	okState := IPInfoState{
		Info:      IPInfo{IP: "27.187.130.163", At: now.UnixMilli()},
		Done:      true,
		Probed:    true,
		StartedAt: now,
		At:        now,
	}
	if ipInfoStale(okState, now) {
		t.Fatal("刚取到的新鲜结论不该立刻重取")
	}
	if !ipInfoStale(IPInfoState{}, now) {
		t.Fatal("从没取过必须重取")
	}
	old := okState
	old.StartedAt = now.Add(-ipInfoCacheTTL - time.Second)
	if !ipInfoStale(old, now) {
		t.Fatal("超过 TTL 必须重取")
	}
	// 上一轮"没定出 IP"时，骨架会在 TTL 之后自然重试（而不是永远卡在错误上）
	failed := IPInfoState{
		Info: IPInfo{Err: "三个源都没能定出本机 IP"}, Done: true, Probed: true,
		StartedAt: now, At: now,
	}
	if ipInfoStale(failed, now) {
		t.Fatal("刚失败的一轮不该立刻重试（会变成打三个源的风暴）")
	}
	failedOld := failed
	failedOld.StartedAt = now.Add(-ipInfoCacheTTL - time.Second)
	if !ipInfoStale(failedOld, now) {
		t.Fatal("失败且超出 TTL 后必须重试，否则面板会一直空着")
	}
	// 刚起的空壳（还没任何源答过）：那轮正在跑，不叠加第二轮
	shell := IPInfoState{StartedAt: now, At: now}
	if ipInfoStale(shell, now) {
		t.Fatal("已有取证在跑（空壳）时不该再触发一轮")
	}
	// 中间态：某个源已经答了、但还没定出可用 IP（Probed=true、IP 为空）。
	// 【为什么这也算"不该重取"】这是**正常的在途状态** —— 界面为了渐进显示
	// 会短轮询，而最慢的源要到 ipSourceTimeout 才出局。旧规则把这种中间态
	// 判成"该重启一轮"，等于让每一次轮询都在取消并重来当前这一轮。
	probedNoIP := IPInfoState{Probed: true, StartedAt: now, At: now}
	if ipInfoStale(probedNoIP, now) {
		t.Fatal("一轮还在跑（Probed=true 但未收口）时不该重启，那会反复取消当前这轮")
	}
	if !ipInfoStale(IPInfoState{Probed: true, Done: true, StartedAt: now.Add(-ipInfoCacheTTL - time.Second), At: now}, now) {
		t.Fatal("收口了（哪怕没定出 IP）超过 TTL 也必须重取")
	}
}

// TestProgressiveCacheRefreshesOnChange 钉死渐进缓存的两段式推进：
//
//	第一个源到达（详情还没查） → 缓存里就有 IP 了，此时地区还是空的；
//	详情到位                   → 缓存的地区那几列才补上。
//
// 【为什么必须分两次断言】需求是"宁可多刷几次也不要长时间空白"。
// 如果只在收口时写一次缓存，界面就要一直等到详情也回来才有值 ——
// 那正是"长时间空白"。这里用可控延迟的假站把两个时刻钉开。
func TestProgressiveCacheRefreshesOnChange(t *testing.T) {
	ipSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "93.184.216.7")
	}))
	defer ipSrv.Close()

	detailSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 故意慢：把"有 IP 但还没地区"的那一刻留出观察窗口
		time.Sleep(1200 * time.Millisecond)
		if !strings.Contains(r.URL.Path, "93.184.216.7") {
			t.Errorf("详情必须带上前一步定出来的 IP，实际路径 %q", r.URL.Path)
		}
		fmt.Fprint(w, `{"ip":"93.184.216.7","city":"保定","region":"河北","country":"CN"}`)
	}))
	defer detailSrv.Close()

	restore := swapIPSourcesForTest(t, ipSrv, detailSrv)
	defer restore()

	a := newTestApp(t, nil, config.Front{})
	if st := a.IPInfoState(); st.Info.IP != "" {
		t.Fatalf("还没取证就已有 IP：%+v", st.Info)
	}

	// 第一阶段：最多 1 秒内就应当有 IP（第一个源 ~10ms 就答了，详情还在睡）
	var mid IPInfoState
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mid = a.IPInfoState()
		if mid.Info.IP != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if mid.Info.IP != "93.184.216.7" {
		t.Fatalf("第一个源到达后缓存里就该有 IP（不能等详情）：%+v", mid.Info)
	}
	if mid.Done {
		t.Fatalf("三个源刚收齐但详情未到位时不该标记 Done：%+v", mid)
	}
	if mid.Info.Country != "" || mid.Info.City != "" {
		t.Fatalf("详情还没回来时不该凭空有地区：%+v", mid.Info)
	}

	// 第二阶段：详情到位后缓存必须**再推一次**（这次连地区一起）
	deadline = time.Now().Add(10 * time.Second)
	var st IPInfoState
	for time.Now().Before(deadline) {
		st = a.IPInfoState()
		if st.Done && st.Info.City != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st.Info.IP != "93.184.216.7" || st.Info.City != "保定" {
		t.Fatalf("详情到位后缓存应当补上地区：%+v", st.Info)
	}
	if !st.Done {
		t.Fatalf("详情到位后应当收口：%+v", st)
	}
}

// TestProgressiveCacheUsesConfiguredDetailTemplate 钉死"后台取证也认配置"。
//
// 这条是有来历的：后台取证以前把详情模板写死成内置默认，于是用户在设置里
// 填的 Settings.IPInfoURL 在界面上永远不生效（而那是唯一的覆盖入口）。
func TestProgressiveCacheUsesConfiguredDetailTemplate(t *testing.T) {
	ipSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "93.184.216.7")
	}))
	defer ipSrv.Close()

	hit := make(chan string, 4)
	detailSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case hit <- r.URL.Path:
		default:
		}
		fmt.Fprint(w, `{"ip":"93.184.216.7","city":"保定","country":"CN"}`)
	}))
	defer detailSrv.Close()

	restore := swapIPSourcesForTest(t, ipSrv, detailSrv)
	defer restore()
	// 让后台取证用**配置里**的模板：覆盖清空后 a.detailTemplate() 才会生效
	ipDetailTemplate = ""

	a := newTestApp(t, nil, config.Front{})
	cfg := a.Settings()
	cfg.IPInfoURL = detailSrv.URL + "/custom/{ip}/json"
	a.SetSettings(cfg)

	a.IPInfoState() // 触发后台取证
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if st := a.IPInfoState(); st.Done && st.Info.City != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	select {
	case path := <-hit:
		if !strings.Contains(path, "/custom/") {
			t.Fatalf("后台取证应当走配置的详情模板，实际请求了 %q", path)
		}
	default:
		t.Fatal("后台取证没有查详情：配置的详情模板压根没被用到")
	}
}

// ------------------------------------------------------------------
// 默认源与配置
// ------------------------------------------------------------------

// TestDefaultIPSourcesShape 钉死"三个源、顺序即优先级、名字稳定"。
func TestDefaultIPSourcesShape(t *testing.T) {
	if len(defaultIPSources) != 3 {
		t.Fatalf("取证源必须是三个（规则按 A/B/C 优先级写的），实际 %d 个", len(defaultIPSources))
	}
	seen := map[string]bool{}
	for i, ep := range defaultIPSources {
		if ep.name == "" || ep.url == "" || ep.parse == nil {
			t.Fatalf("第 %d 个源描述不全：%+v", i, ep)
		}
		if seen[ep.name] {
			t.Fatalf("源名重复：%q（源名是规则与日志的锚点）", ep.name)
		}
		seen[ep.name] = true
		if !strings.HasPrefix(ep.url, "https://") {
			t.Fatalf("取证源应当走 https：%q", ep.url)
		}
	}
}

// TestFetchIPInfoUsesSettingsURLForDetailOnly 钉死"ipInfoUrl 只影响详情"。
func TestFetchIPInfoUsesSettingsURLForDetailOnly(t *testing.T) {
	a := newTestApp(t, nil, config.Front{})
	cfg := a.Settings()
	cfg.IPInfoURL = "https://example.invalid/{ip}/json"
	a.SetSettings(cfg)
	if got := a.detailTemplate(); got != "https://example.invalid/{ip}/json" {
		t.Fatalf("详情模板应当来自 Settings.IPInfoURL，实际 %q", got)
	}
	// 空的就用内置默认
	cfg.IPInfoURL = ""
	a.SetSettings(cfg)
	if got := a.detailTemplate(); got != defaultIPInfoDetailURL {
		t.Fatalf("空配置应当回落到内置详情模板，实际 %q", got)
	}
	// 默认详情模板必须支持"按 IP 查"（否则详情就退化成"查调用方"）
	if !strings.Contains(defaultIPInfoDetailURL, "{ip}") {
		t.Fatalf("默认详情模板应当带 {ip} 占位符：%q", defaultIPInfoDetailURL)
	}
}

// ------------------------------------------------------------------
// 测试辅助
// ------------------------------------------------------------------

// swapIPSourcesForTest 把默认的三个源与详情模板换成假站，返回还原函数。
//
// 这样测渐进缓存时既能走真实的 App 代码路径（IPInfoState → 后台取证 →
// 写缓存），又完全不碰真实站点。生产路径只读 defaultIPSources 与 ipHTTPClient
// （ipDetailTemplate 是测试专用的详情覆盖，生产恒为空）。
func swapIPSourcesForTest(t *testing.T, ipport, detail *httptest.Server) func() {
	t.Helper()
	origSources := defaultIPSources
	origClient := ipHTTPClient
	origDetail := ipDetailTemplate

	defaultIPSources = []ipSource{
		{name: "a", url: ipport.URL, parse: parsePlainIP},
		{name: "b", url: ipport.URL, parse: parsePlainIP},
		{name: "c", url: ipport.URL, parse: parsePlainIP},
	}
	ipHTTPClient = ipport.Client()
	ipDetailTemplate = detail.URL + "/detail/{ip}/json"

	// 还原前提醒调用方：包级变量被后台 goroutine 读着，用例必须等到
	// 这一轮收口（Done）再返回，否则下一轮的假站会被上一轮悄悄用上。
	t.Cleanup(func() {
		defaultIPSources = origSources
		ipHTTPClient = origClient
		ipDetailTemplate = origDetail
	})
	return func() {
		defaultIPSources = origSources
		ipHTTPClient = origClient
		ipDetailTemplate = origDetail
	}
}
