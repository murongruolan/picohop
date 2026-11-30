package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/murongruolan/picohop/internal/proxy"
)

// ------------------------------------------------------------------
// 我的 IP 信息（本机 IP 取证 + 详情查询）
// ------------------------------------------------------------------
//
// 【为什么不是一个接口查一次】
// 原来的做法是直连 https://ipinfo.io/json 查一次，同时把 IP 和地区一起拿回来。
// 但在"路由器上还挂着一层代理"的网络里，这个做法有两个解不掉的问题：
//
//	1. 直连未必是本机真实 IP：国内站点一般被路由器放行（走真出口），
//	   国外站点会被那层代理接走 —— 于是 ipinfo.io 看到的是代理的出口，
//	   而这恰恰是"我的 IP 信息"最不该显示的东西。
//	2. 拿不到地区就没得显示：IP 与地区捆绑在一次请求里，那一请求失败就整块空白。
//
// 所以拆成两步：**先用多个 IP 字符串源并行取证定出 IP，再按这个 IP 查详情**。
// 为什么只取 IP 不取地区：这些页面各自的地区字段格式、粒度、时效都不一样
// （有的给"中国 河北 保定 莲池 电信"，有的给城市名，有的干脆没有），
// 把它们凑成一个"看上去很权威"的地区需要一套启发式 —— 那才是不可靠的来源。
// IP 字符串是这些页面**唯一**有共识的东西：它要么在页面里，要么不在。
// 地区交给一个"按 IP 查询"的接口（见 queryIPDetail），它查的是**给定 IP**，
// 不受本机这层代理影响 —— 三方取证只负责回答"我是谁"，不负责"我在哪"。

// IPInfo 是本机出口的 IP 信息。
//
// 注意"本机"二字：IP 取证**必须绕过任何代理**，否则在开了系统代理时
// 拿回来的是节点出口的 IP —— 而用户要的是"本机自己的 IP"，正好相反。
// 详情（Country…Lon）是按定出来的那个 IP 查的，同样绕代理、同样与 IP 归属一致。
//
// 各字段的来源与可信度**不同**：Sources 里每个源的结果如实记录，
// 前端目前只用一个 IP，排查时看 Sources 就知道这个值是谁答的、为什么选它。
type IPInfo struct {
	IP       string `json:"ip"`
	Country  string `json:"country"` // ISO 两字母，界面用它本地化成国名
	Region   string `json:"region"`
	City     string `json:"city"`
	Postal   string `json:"postal"`
	Org      string `json:"org"` // 形如 "AS4134 CHINANET BACKBONE"
	ASN      string `json:"asn"` // 从 Org 里拆出来的 "AS4134"
	Timezone string `json:"timezone"`
	Lat      string `json:"lat"`
	Lon      string `json:"lon"`
	At       int64  `json:"at"` // 取到的时间（Unix 毫秒）
	Err      string `json:"err,omitempty"`

	// Sources 是三个 IP 源各自的成败与理由（不脱敏：这里就是排查用的原始答案）。
	// 之所以要带出去：用户看到"IP 不对"时，第一件想知道的事是"哪个源这么说"。
	Sources []IPSourceResult `json:"sources,omitempty"`
	// ChosenBy 是最终采信的那个源名，Reason 是人话版的取舍理由。
	ChosenBy string `json:"chosenBy,omitempty"`
	Reason   string `json:"reason,omitempty"`
	// DetailErr 是"详情没查到"的原因，与 Err 分开 —— 它不影响 IP 显示。
	DetailErr string `json:"detailErr,omitempty"`
}

// IPSourceResult 是单个 IP 源的一次结果，成功失败都留档。
type IPSourceResult struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	IP    string `json:"ip,omitempty"`
	OK    bool   `json:"ok"`
	Err   string `json:"err,omitempty"`
	MS    int64  `json:"ms"`
	Agree bool   `json:"agree"` // 是否与最终定出来的 IP 相同
	// Note 是页面顺带写着的备注（目前只有 ip138 的"来自：…"那一行）。
	// 【为什么留着】它**不参与判决**，但排查时很有用：同一个 IP 在
	// 国内站看到的地区，和详情接口的回答对不上时，一眼就知道该怀疑哪边。
	Note string `json:"note,omitempty"`
}

// ------------------------------------------------------------------
// 常量与纯规则
// ------------------------------------------------------------------

// defaultIPInfoDetailURL 是默认的**详情**查询接口模板。
//
// 选它是实测出来的：api.ip.sb 返回 403、ip-api.com 直连超时，而 ipinfo.io 直连
// 可用且字段齐全（国家代码 / 城市 / 地区 / 经纬度 / 组织 / 时区）。
// 关键是它支持按 IP 查询（https://ipinfo.io/<ip>/json），与下面三方取证解耦：
// 取证只管"我是谁"，它只管"这个 IP 在哪"。
//
// {ip} 会被替换成定出来的 IP。Settings.IPInfoURL 想填什么都行 ——
// 填成 https://ipinfo.io/json 也能用（那就是"查调用方自己的 IP"，
// 语义没变、解析完全一样）。
const defaultIPInfoDetailURL = "https://ipinfo.io/{ip}/json"

// ipSourceTimeout 是**每个** IP 源的独立超时。
//
// 【为什么不是一个大超时】三个源并行，总耗时等于最慢的那个。
// 2.5 秒足够国内页面应答（本机实测 56～542ms），而一旦某个源卡住，
// 2.5 秒后它就被判失败、规则立刻按剩下的源出结论 —— 不会让界面为了
// 一个不吭声的源多等好几秒（原来单源 8 秒的写法就是这种"整体被拖住"的形态）。
const ipSourceTimeout = 2500 * time.Millisecond

// ipDetailTimeout 是详情查询的超时。
//
// 比取证宽松：详情只影响地区/经纬度那几个字段，慢一点可以接受，
// 而且它**绝不能**拖住 IP 的显示（IP 来自取证，早就有了）。
const ipDetailTimeout = 5 * time.Second

// ipInfoCacheTTL 是"一次取证结论"的保鲜期，与前端 300 秒的刷新倒计时一致：
// 在这段时间里重复取用直接给缓存，不会反复打这三个站。
const ipInfoCacheTTL = 300 * time.Second

// ipInfoMinTriggerGap 是两次后台取证之间的最小间隔。
//
// 前端会按 300 秒倒计时拉取，用户也可能连点刷新按钮；没有这个下限的话
// 连点就会把三个源打一串。它只拦"重复触发"，不影响第一次取证。
const ipInfoMinTriggerGap = 30 * time.Second

// ipV4Re 是宽松的 IPv4 匹配：每段允许 0～999，**故意不在这里限制 255**。
//
// 【为什么不用带 250-255 的严格正则】严格版遇到 999.1.1.1 这种
// "不像 IP 的数字串"会退而匹配其中的子串（999.1.1.1 → 99.1.1.1），
// 从"明显不是 IP 的东西"里抠出一个假 IP。宽松匹配 + 逐段数值校验
// （见 parseIPv4）只会拒绝，不会变形。
var ipV4Re = regexp.MustCompile(`\d{1,3}(?:\.\d{1,3}){3}`)

// ip138BodyRe 抓 ip138 正文里"来自：..."之后的内容。
//
// 【为什么这么抠】2026.ip138.com（实测 2026-02）是一张极简页，正文形如：
//
//	您的IP地址是：27.187.130.163 您的iP地址是： [ 27.187.130.163 ] 来自：中国 河北 保定 莲池 电信
//
// IP 用 ipV4Re 从整页文本里抠（页面里那串 IP 就是它自己，
// title 与正文两处都是同一个值），"来自："只用来记一行地区备注。
// 地区正则写成 `来自：\s*([^<\r\n]+)`：以全角冒号为准，
// 到换行或下一个标签为止 —— 不贪婪，改版后最多是抠不到，不会把整页吞进来。
//
// 【改版即失效】这类页面没有契约，改版后这里一定解析不出东西；
// 解析失败必须当**该源失败**参与规则，绝不能返回空字符串当成功 ——
// 否则"两个源一致"会变成"两个空字符串一致"，结论会错得毫无痕迹。
var ip138BodyRe = regexp.MustCompile(`来自：\s*([^<\r\n]+)`)

// guazhanIPRe 抓 guazhan 大字块里的 IP：<div class="ip-address" id="ipAddress">27.187.130.163</div>
//
// 【为什么锚 id 而不是"页面里第一个 IP"】该页正文另有 3 处同一个 IP
// （详情表、复制按钮的 onclick），锚 id 取到的一定是"您的公网IP地址"那一处；
// 页面以后若在别处插入无关的 IP（统计脚本、示例文本），锚点不会跟着跑偏。
// 实测（2026-02）：id="ipAddress" 全页出现 1 次。
var guazhanIPRe = regexp.MustCompile(`(?is)id\s*=\s*["']ipAddress["'][^>]*>\s*([^<]{1,64})`)

// errNoIPInPage 表示页面拿到了、但里面没有可用的公网 IP（多半是改版）。
var errNoIPInPage = errors.New("页面里没解析出公网 IP（页面可能改版了）")

// ipSource 是"到哪里取 IP、怎么从响应里解析"的描述。
//
// 为什么要这张表而不是三个写死的函数：解析方式与地址是数据，
// 规则与并发是逻辑。测试可以直接换掉地址与解析器（httptest 假站），
// 不必碰真实站点。
type ipSource struct {
	// name 是稳定标识（日志、ChosenBy、测试断言都用它），不是域名。
	name string
	url  string
	// parse 从响应正文里解析出一个 IP；解析不出必须返回错误，
	// **不能**返回空字符串当成功（见 errNoIPInPage 的注释）。
	// 第二个返回值是"顺带看到的备注"（例如 ip138 的地区行），只用日志，
	// **绝不参与判决**：地区各站口径不同，掺进共识只会让规则变浑。
	parse func(body string, allowTestNet bool) (ip, note string, err error)
}

// defaultIPSources 是三个取证源，顺序即优先级（A 最高）。
//
// A = 2026.ip138.com：老牌 IP 页，纯 HTML、正文直接印 IP（实测 200/249ms/1012B）。
//
//	它同时是规则里的"平票优先者"，所以排第一。
//
// B = ip.3322.net：纯文本，正文就是一行 IP（实测 200/125ms/15B），最省事也最稳。
//
//	【为什么不是 ip.cn】用户指定先确认 ip.cn 的"我的 IP"页。实测结论是**不可用**：
//	  - https://ip.cn/ 的 HTML 里没有 IP，是 JS 渲染的
//	    （<span id="tab0_ip">加载中...</span>），正则抠不到任何东西；
//	  - 它背后的数据口 //my.ip.cn/json/ 直接返回 "auth error"（已试 https 与 http）。
//	既然抠不出来，就只能换 cn 系备选：ip.3322.net 是 3322.org（花生壳/动态域名）
//	的老接口，纯文本一行 IP，比 ip.cn 更快也更不容易改版。
//
// C = ip.guazhan.cn：实测 200/542ms/19983B，IP 印在 id="ipAddress" 里。
//
//	【为什么不是 ip.xxir.com】同样是用户给的候选，实测 200/362ms，但它的
//	"本机IPv4：--"是 JS 事后填的，HTML 里根本没有 IP（连页面上其它 IP 都没有），
//	与 ip.cn 是同一类问题。两个候选里只有 guazhan 能静态解析，故选它。
var defaultIPSources = []ipSource{
	{name: "ip138", url: "https://2026.ip138.com/", parse: parseIP138},
	{name: "ip3322", url: "https://ip.3322.net/", parse: parsePlainIP},
	{name: "guazhan", url: "https://ip.guazhan.cn/", parse: parseGuazhan},
}

// ------------------------------------------------------------------
// 纯规则：三个源 → 一个 IP
// ------------------------------------------------------------------

// pickLocalIP 是"定 IP"的**唯一**一处规则，纯函数、无 IO、可单测。
//
// 结构分三段，正好对应规则的三种情形：
//
//  1. 先数票（每个 IP 被几个源答出）；
//  2. 按优先级 A→B→C，取第一个达到票数线的源 —— 这就是"共识优先"；
//  3. 谁也没凑够票时先看 C 在不在（"A 挂了两异 → 取 C"），
//     再退回优先级最高的可用源（"三异 → 取 A"）。
//
// 为什么不干脆多数投票 + A 兜底，而要强调"共识优先、优先级兜底"：
// 三个源各自连的是不同的站，只有两个（或三个）**字面相同**才说明
// "不管经过哪条路，出口都是这个 IP"；只要只有一个源这么说，
// 那它就可能是那个源自己的缓存错误、或者被那层代理接走后的出口 IP。
// 所以一对票比"优先级最高的一家之言"可信；而三家各说各话时没有共识可依，
// 才退回优先级最高的 A（这是"三异用 A"的由来）。
//
// 规则表（与需求逐条对应）：
//
//	三同            → 用该值（票数 3）
//	两同一异        → 用那个相同值（票数 2，无论 A 是多数还是异类）
//	三异            → 用 A
//	A 失败 + 两同   → 用那个相同值（票数 2）
//	A 失败 + 两异   → 用 C（降级链的最后一级）
//	没有可用 IP     → 返回空串+来源，由调用方决定怎么显示错误
//
// results 是**定长 3** 的切片，下标 0/1/2 分别是源 A/B/C（哪怕名字换了，
// 优先级次序不变）；长度不足时只在前 len(results) 个源里选。
//
// endpointsCount 是这一轮**一共问了几个源**（渐进中间态里它会大于 len(results)：
// 未到达的源还不在 results 里）。【为什么要单独传它】"三同"必须按"一共三个源
// 都这么说"判定，不能按"我手上这几个结果都这么说" —— 后者在只到了两个源时
// 就把 2/2 说成"三个源一致"，理由栏会撒谎（值没错，但排查时会被这句话误导）。
func pickLocalIP(results []sourceResult, endpointsCount int) (ip, source, reason string) {
	const quorum = 2 // 两个源字面相同才算共识
	if endpointsCount < 1 {
		endpointsCount = len(results)
	}

	// 先统计每个有效 IP 被几个源答出（自带去重，统计与算术合一）
	tally := map[string]int{}
	for _, r := range results {
		if !r.OK || !validPublicIP(r.IP, false) {
			continue
		}
		tally[r.IP]++
	}
	if len(tally) == 0 {
		// 【措辞要准】这里既可能是"三家全失败"，也可能是"答了但答的不是公网
		// 地址"（内网地址、错误页里的示例地址）。说成前者会把排查方向指反，
		// 所以只说结果："没有可用的公网 IP"。
		return "", "", "没有可用的公网 IP"
	}

	// 按优先级 A→B→C，取第一个达到票数线的源
	for _, r := range results {
		if !r.OK || !validPublicIP(r.IP, false) {
			continue
		}
		if tally[r.IP] >= quorum {
			if tally[r.IP] == endpointsCount {
				// 注意这里要求票数等于**源头总数**（一共问了三家、三家都这么说），
				// 而不只是等于我手上这几个结果：只有"所有源都这么说"才配得上"一致"。
				return r.IP, r.name, "三个源一致，取该值"
			}
			return r.IP, r.name, fmt.Sprintf("有 %d 个源一致（%s），取那个相同值", tally[r.IP], r.name)
		}
	}

	// 走到这里说明谁也没凑够票。分两种情形：
	//
	//	1. A 不可用（失败/没给出可用 IP）→ 一律降级到 C。
	//	   按需求，降级链的最后一级就是 C；这时哪怕 B 还活着也不取 B ——
	//	   两个源各执一词时，先到的那个不值得优先信任。
	//	2. A 可用但三个各不相同（"三异"）→ 用 A（优先级兜底）。
	//
	// 【为什么先判 C 再判 A】之前写成"按优先级取第一个可用"会把情形 1 误判成 B：
	// 那时 B 排在 C 前面、也确实可用。所以必须先认出"A 已经出局"这个前提。
	aOK := len(results) > 0 && results[0].OK && validPublicIP(results[0].IP, false)
	if !aOK {
		for _, r := range results {
			if r.OK && validPublicIP(r.IP, false) && r.name == defaultIPSources[2].name {
				return r.IP, r.name, "A 不可用且剩下两个不同，降级取 C"
			}
		}
	}
	if ip, name := highestPriorityValid(results); name != "" {
		return ip, name, "三个源各不相同，按优先级取 A"
	}
	// 走到这里：有源答了，但**没有一个答出可用的公网 IP**（例如只有 A 答了、
	// 而它答的是内网地址或根本没答）。措辞与上面的分支保持一致 —— 两处的
	// 事实都是"手上没有可用的公网 IP"，不该一句说"三家全没答"、一句说别的。
	return "", "", "没有可用的公网 IP"
}

// highestPriorityValid 返回按优先级第一个可用的源（"三异用 A"就落在这里）。
//
// 单独拆一个函数是因为它读起来就是"优先级"三个字：规则里凡是
// "没有共识"的分支，语义都是"退回优先级最高的那个可用源"。
func highestPriorityValid(results []sourceResult) (ip, source string) {
	for _, r := range results {
		if r.OK && validPublicIP(r.IP, false) {
			return r.IP, r.name
		}
	}
	return "", ""
}

// sourceResult 是喂给 pickLocalIP 的单源结果（纯数据，不含耗时/URL 这些展示项）。
type sourceResult struct {
	name string // 源标识
	IP   string // 该源答出的 IP
	OK   bool   // 该源是否成功（页面拿到**且**解析出了 IP）
	err  string // 失败原因（成功时为空）
}

// ------------------------------------------------------------------
// 详情（按 IP 查地区）
// ------------------------------------------------------------------

// detailTemplate 是详情接口模板 + 它的填写方式。
type detailTemplate struct {
	// base 是去掉占位符后的模板；填 IP 时直接把它和 IP 接起来。
	base string
	// ipFirst 为真表示 base 形如 "https://ipinfo.io/"（IP 要走中间一段），
	// 为假表示 base 是完整地址、IP 直接拼在后面。
	ipFirst bool
}

// splitDetailTemplate 把详情接口模板拆成"前缀 + IP 放哪"。
//
// 支持两种写法：
//
//	https://ipinfo.io/{ip}/json → 前缀 https://ipinfo.io/，IP 走中间，再补 /json
//	https://ipinfo.io/json      → 没有占位符，IP 直接接在后面（"查调用方"的语义）
//
// 这是唯一一处"配置怎么变成 URL"的逻辑，单独拆出来是为了能直接单测 ——
// 拼错了就是个 404，而 404 只会表现为"详情查不到"，很容易被当成网络问题。
func splitDetailTemplate(tmpl string) detailTemplate {
	if i := strings.Index(tmpl, "{ip}"); i >= 0 {
		return detailTemplate{base: tmpl[:i] + tmpl[i+4:], ipFirst: true}
	}
	return detailTemplate{base: tmpl}
}

// detailURL 把定出来的 IP 填进详情模板，得到真正要请求的地址。
func detailURL(tmpl, ip string) string {
	if strings.Contains(tmpl, "{ip}") {
		return strings.ReplaceAll(tmpl, "{ip}", ip)
	}
	t := splitDetailTemplate(tmpl)
	sep := ""
	if !strings.HasSuffix(t.base, "/") {
		sep = "/"
	}
	return t.base + sep + ip
}

// ipinfoRaw 对齐 ipinfo.io 的响应字段（该接口是扁平的）。
type ipinfoRaw struct {
	IP       string `json:"ip"`
	City     string `json:"city"`
	Region   string `json:"region"`
	Country  string `json:"country"`
	Loc      string `json:"loc"`
	Org      string `json:"org"`
	Postal   string `json:"postal"`
	Timezone string `json:"timezone"`
}

// queryIPDetail 按**给定 IP** 查地区/城市/经纬度/运营商/时区。
//
// 【为什么单独查而不是顺手从取证页面里抠】见文件头注释：那些页面的地区字段
// 粒度不一致，凑出来的值不可信；而 ipinfo.io/<ip>/json 查的是**给定 IP**，
// 不受本机这层代理影响 —— 取证的结论是什么，这里就查什么，两者不会打架。
//
// 它失败**不影响 IP 显示**。返回的 IP 只是详情服务的回显，供调用方核对；
// 实际探测的 IP 仍由调用方保留。
func (a *App) queryIPDetail(ctx context.Context, tmpl, ip string) (IPInfo, error) {
	tmpl = strings.TrimSpace(tmpl)
	if tmpl == "" {
		tmpl = defaultIPInfoDetailURL
	}
	url := detailURL(tmpl, ip)

	ctx, cancel := context.WithTimeout(ctx, ipDetailTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return IPInfo{}, err
	}
	req.Header.Set("User-Agent", "PicoHop")

	resp, err := ipHTTPClient.Do(req)
	if err != nil {
		return IPInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return IPInfo{}, fmt.Errorf("详情接口返回 %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return IPInfo{}, err
	}

	var raw ipinfoRaw
	if err := json.Unmarshal(body, &raw); err != nil {
		return IPInfo{}, fmt.Errorf("详情返回的内容无法解析: %w", err)
	}

	info := IPInfo{
		IP:       raw.IP,
		Country:  strings.ToUpper(raw.Country),
		Region:   raw.Region,
		City:     raw.City,
		Postal:   raw.Postal,
		Org:      raw.Org,
		Timezone: raw.Timezone,
	}
	// loc 形如 "38.0414,114.4786"
	if lat, lon, ok := strings.Cut(raw.Loc, ","); ok {
		info.Lat = strings.TrimSpace(lat)
		info.Lon = strings.TrimSpace(lon)
	}
	// org 形如 "AS4134 CHINANET BACKBONE"：把自治域拆出来单独显示
	if asn, rest, ok := strings.Cut(raw.Org, " "); ok && strings.HasPrefix(strings.ToUpper(asn), "AS") {
		info.ASN = asn
		info.Org = rest
	}
	return info, nil
}

// ------------------------------------------------------------------
// 取证（三个源并行）
// ------------------------------------------------------------------

// ipHTTPClient 是取证与详情共用的客户端。
//
// 【核心】Proxy 显式设为 nil：不设它的话，http.Transport 默认会用
// ProxyFromEnvironment，环境里若有 HTTP(S)_PROXY 就会被带走 —— 那拿到的
// 就是出口 IP，与"本机自己的 IP"正好相反。
//
// 这里**不**设 Client.Timeout，超时一律交给每个源自己的 context 预算
// （见 ipSourceTimeout）：一个总超时会让"最慢的源"决定整体，
// 而每源独立超时才能做到"谁慢谁出局，其余照常出结论"。
// 连接复用保留（默认行为），三个源与详情各是一次 GET。
var ipHTTPClient = &http.Client{
	Transport: &http.Transport{Proxy: nil},
}

// FetchIPInfo 并行取证本机 IP，再用按 IP 查询的接口补详情。
//
// 探活/默认配置用这个（一次性拿最终结论）；界面走 IPInfoState（带渐进缓存）。
//
// 渐进显示的两点在**返回结构**里就成立，与谁调用它无关：
//   - 任意一个源先回来就立刻定一次 IP（不等三个都回来）；
//   - 详情拿到后再补一次，两次都能被调用方看到（见 IPInfoState 与它的缓存）。
func (a *App) FetchIPInfo(ctx context.Context) IPInfo {
	return a.fetchIPInfo(ctx, nil, nil, defaultIPSources, a.detailTemplate(), nil)
}

// detailTemplate 解析出详情接口模板：配置优先，空则用内置默认。
//
// 【语义】Settings.IPInfoURL 现在只表示"详情/地区查询接口"，
// **不参与** IP 取证 —— 取证一律走 defaultIPSources 那三个站。
// 这样就不会出现"改了配置、IP 结果跟着变"这种两套行为并存的情况。
// 若以后需要"只用某一个取证源"的开关，应当另加字段，而不是复用这个 URL。
func (a *App) detailTemplate() string {
	url := strings.TrimSpace(a.Settings().IPInfoURL)
	if url == "" {
		return defaultIPInfoDetailURL
	}
	return url
}

// fetchIPInfo 是取证主流程。
//
// 两个回调分工明确（这是渐进显示的全部出口）：
//
//	onProgress：只在"第一个源到达"以及之后**定出来的 IP 变了**时调用 ——
//	            让调用方（界面缓存）能立刻先有一个可显示的值。
//	onFinal   ：三个源与详情都处理完后调用一次，参数是最终快照。
//
// 为什么不合成一个"每次都调"的回调：合成之后调用方分不清"这是中间态"
// 还是"这是收口了"，只好靠再比一次 IP 来猜。分开写就没有这个歧义。
//
// endpoints 参数化是为了可测：测试传 httptest 假站，绝不碰真实站点。
//
// 渐进显示为什么非要中间回调、而不是直接把最终值返回：
// 三个源里最慢的那个可能要到 2.5 秒才出局，详情还要再花几百毫秒。
// 若只有"最终值"这一种出口，界面在这段时间里就是空白 —— 而第一个源
// 往往 100 毫秒就答了，且它答的 IP 很可能就是最终结论。
// 所以先推中间态，最后再推一次收口（宁可多刷几次，也不要长时间空白）。
func (a *App) fetchIPInfo(
	ctx context.Context,
	onProgress func(IPInfo),
	onFinal func(IPInfo),
	endpoints []ipSource,
	detailTmpl string,
	client *http.Client,
) IPInfo {
	if client == nil {
		client = ipHTTPClient
	}
	n := len(endpoints)
	type outcome struct {
		idx  int
		res  sourceResult
		note string // 该源顺带看到的备注（如 ip138 的地区行），只进日志
		ms   int64
		url  string
	}
	ch := make(chan outcome, n)
	for i, ep := range endpoints {
		go func(i int, ep ipSource) {
			start := time.Now()
			ip, note, err := fetchOneIPSource(ctx, client, ep)
			res := sourceResult{name: ep.name, IP: ip, OK: err == nil && ip != ""}
			if !res.OK {
				res.err = "没有可用的 IP"
				if err != nil {
					res.err = err.Error()
				}
			}
			ch <- outcome{idx: i, res: res, note: note, ms: time.Since(start).Milliseconds(), url: ep.url}
		}(i, ep)
	}

	results := make([]sourceResult, n)
	outcomes := make([]IPSourceResult, n)
	seen := make([]bool, n)
	remaining := n
	pushedIP := "" // 已经推出去的 IP（空 = 还没推过，下一次到达就推）

	// snapshot 把目前已经到的源摊成一份快照。
	// 【为什么可以不等齐】规则只依赖"每个源答了什么"，还没到的源视为"尚未返回"，
	// 先到的源已经足够定出一个**可用**的 IP —— 这就是渐进的依据。
	snapshot := func() IPInfo {
		pending := make([]sourceResult, 0, n)
		for i := range endpoints {
			if seen[i] {
				pending = append(pending, results[i])
			} else {
				pending = append(pending, sourceResult{name: endpoints[i].name})
			}
		}
		return snapshotFrom(pending, outcomes, endpoints)
	}

	// 收齐三个源（或上层取消）。上层取消时把已经拿到的结论交出去，别丢。
	for remaining > 0 {
		select {
		case <-ctx.Done():
			remaining = 0
		case o := <-ch:
			remaining--
			seen[o.idx] = true
			results[o.idx] = o.res
			outcomes[o.idx] = IPSourceResult{
				Name: o.res.name, URL: o.url, IP: o.res.IP, Note: o.note,
				OK: o.res.OK, Err: o.res.err, MS: o.ms,
			}
			// 【渐进第一次】最早到达的源只要定出了 IP，就先把这一刻的结论推出去，
			// 不必等最慢的那个源（它最多还要等到 ipSourceTimeout 才出局）。
			if onProgress != nil && pushedIP == "" {
				if snap := snapshot(); snap.IP != "" {
					pushedIP = snap.IP
					onProgress(snap)
				}
			}
		}
	}

	info := snapshot()
	info.Err = pickErrMsg(info)
	// 【渐进第二次】最终结论与已推出的中间态不一致（换了 IP）就再推一次。
	if onProgress != nil && info.IP != "" && info.IP != pushedIP {
		pushedIP = info.IP
		onProgress(info)
	}

	// 详情按**最终定出来的那个 IP** 查。
	//
	// 【为什么放最后、也为什么失败无所谓】详情只补地区那几列，
	// 它查的是"给定 IP"，所以必须等 IP 定了才有意义；
	// 而它一旦慢/挂，IP 本身早已可显示 —— 失败只落到 DetailErr。
	if info.IP != "" {
		detail, err := a.queryIPDetail(ctx, detailTmpl, info.IP)
		if err != nil {
			info.DetailErr = shortenNetErr(err)
		} else {
			// 只覆盖详情相关字段，**绝不**动 IP / ChosenBy / Sources：
			// 否则"取证定出来的 IP"会被详情接口回显的 IP 悄悄换掉。
			info.Country, info.Region, info.City = detail.Country, detail.Region, detail.City
			info.Postal, info.Org, info.ASN = detail.Postal, detail.Org, detail.ASN
			info.Timezone, info.Lat, info.Lon = detail.Timezone, detail.Lat, detail.Lon
		}
		// 【渐进第三次】详情到位（或确认拿不到）后收口再推一次：
		// 界面此时才从"有 IP"变成"IP + 地区"，值得一次刷新。
		if onProgress != nil {
			onProgress(info)
		}
	}

	a.logIPDecision(outcomes, info)
	if onFinal != nil {
		onFinal(info)
	}
	return info
}

// pickErrMsg 把"定不出 IP"翻译成界面能显示的一句话；定出来了就返回空。
func pickErrMsg(info IPInfo) string {
	if info.IP != "" {
		return ""
	}
	if info.Reason != "" {
		return info.Reason
	}
	return "三个源都没能定出本机 IP"
}

// fetchOneIPSource 取单个源，成功返回 IP 与该源的顺带备注，失败返回原因。
//
// 它自己的 2.5 秒预算是**每源独立**的：一个源卡住只让它自己出局，
// 其余两个照常出结论（总耗时因此约等于最慢的那个源，而不是三者相加）。
func fetchOneIPSource(parent context.Context, client *http.Client, ep ipSource) (string, string, error) {
	ctx, cancel := context.WithTimeout(parent, ipSourceTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep.url, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", "PicoHop")

	resp, err := client.Do(req)
	if err != nil {
		// 用 wraps 把 net/http 那串长错误压成一句人话（"超时"/"连接被拒绝"…），
		// 但仍然是个 error —— 上层的失败判定只看 err 是否为空。
		return "", "", errors.New(shortenNetErr(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("返回 %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return "", "", err
	}
	if ep.parse == nil {
		return "", "", errNoIPInPage
	}
	return ep.parse(string(body), false)
}

// snapshotFrom 把"已到的源结果 + 全部源的结果记录"拼成一份对外快照。
//
// 【为什么未到的源也要放进 Sources】用户看到的应当是"三个源各自答了什么"，
// 包括"还没答"（此刻 = 失败但原因是暂无结论）。少放一项反而会让人以为只查了两个源。
func snapshotFrom(pending []sourceResult, outcomes []IPSourceResult, endpoints []ipSource) IPInfo {
	ips, source, reason := pickLocalIP(pending, len(endpoints))
	info := IPInfo{
		IP:       ips,
		At:       time.Now().UnixMilli(),
		ChosenBy: source,
		Reason:   reason,
		Sources:  make([]IPSourceResult, 0, len(outcomes)),
	}
	for i := range outcomes {
		o := outcomes[i]
		if o.Name == "" {
			o = IPSourceResult{Name: endpoints[i].name, URL: endpoints[i].url, Err: "尚未返回"}
		}
		o.Agree = o.OK && o.IP != "" && o.IP == ips
		info.Sources = append(info.Sources, o)
	}
	return info
}

// logIPDecision 一行说清"哪个源答了什么、最终为什么选了它"。
//
// 排查这类问题的第一个问题永远是"这个 IP 是谁说的"，而三个源的成败
// 只在这一刻齐全 —— 所以在这里记一次，而不是等到用户来问。
func (a *App) logIPDecision(outcomes []IPSourceResult, info IPInfo) {
	if a == nil {
		return
	}
	var b strings.Builder
	for i, o := range outcomes {
		if i > 0 {
			b.WriteString("；")
		}
		if o.OK {
			fmt.Fprintf(&b, "%s=%s(%dms)", o.Name, o.IP, o.MS)
			if o.Note != "" {
				fmt.Fprintf(&b, "[%s]", o.Note)
			}
		} else if o.Err == "" {
			fmt.Fprintf(&b, "%s=未返回", o.Name)
		} else {
			fmt.Fprintf(&b, "%s=失败(%s)", o.Name, o.Err)
		}
	}
	if info.IP == "" {
		fmt.Fprintf(&b, " → 未能定出本机 IP（%s）", info.Reason)
	} else {
		fmt.Fprintf(&b, " → 取 %s（来源 %s：%s）", info.IP, info.ChosenBy, info.Reason)
	}
	a.Logf("本机 IP 取证：%s", b.String())
}

// ------------------------------------------------------------------
// 解析器（页面改版即失效 → 必须当该源失败）
// ------------------------------------------------------------------

// parseIP138 从 2026.ip138.com 的 HTML 里解析 IP，顺带回一个地区备注。
//
// 【为什么这么抠】见 ipV4Re / ip138BodyRe 的注释：页面是一张极简 HTML，
// 正文直接印着 IP（title 里也有同一个值），"来自："后面是地区。
// 地区**只进日志**，不参与判决 —— 三方取证的共识建立在 IP 字符串上，
// 地区各站口径不同，掺进来只会让规则变浑。
// 抠不到地区不算失败（IP 才是这个源存在的意义）。
func parseIP138(body string, allowTestNet bool) (string, string, error) {
	text := htmlToText(body)
	note := ""
	if m := ip138BodyRe.FindStringSubmatch(text); len(m) > 1 {
		note = strings.TrimSpace(m[1])
	}
	if ip := firstPublicIPv4(text, allowTestNet); ip != "" {
		return ip, note, nil
	}
	return "", "", errNoIPInPage
}

// parseGuazhan 从 ip.guazhan.cn 的 HTML 里解析 IP。
//
// 先锚 id="ipAddress"（大字块"您的公网IP地址"），锚不到再退回"N 段 DOM 文本里
// 第一个公网 IP"。两道都过是为了**改版容忍**：只要 IP 还在页面上，就还有救；
// 都不行就报错当该源失败。
func parseGuazhan(body string, allowTestNet bool) (string, string, error) {
	if m := guazhanIPRe.FindStringSubmatch(body); len(m) > 1 {
		if ip := firstPublicIPv4(htmlToText(m[1]), allowTestNet); ip != "" {
			return ip, "", nil
		}
	}
	if ip := firstPublicIPv4(htmlToText(body), allowTestNet); ip != "" {
		return ip, "", nil
	}
	return "", "", errNoIPInPage
}

// parsePlainIP 解析"正文就是一行 IP"的纯文本接口（ip.3322.net）。
//
// 这类接口没有 HTML 可讲，抠法就是"取第一个公网 IP"；
// 但同样必须校验，否则一个把错误信息（如 "403 Forbidden from 10.0.0.1"）
// 当正文返回的接口会被当成"成功答出了一个内网 IP"。
func parsePlainIP(body string, allowTestNet bool) (string, string, error) {
	if ip := firstPublicIPv4(body, allowTestNet); ip != "" {
		return ip, "", nil
	}
	return "", "", errNoIPInPage
}

// firstPublicIPv4 在文本里找第一个**像样的公网 IPv4**。
func firstPublicIPv4(text string, allowTestNet bool) string {
	for _, m := range ipV4Re.FindAllString(text, -1) {
		ip := parseIPv4(m)
		if ip == "" {
			continue
		}
		if validPublicIP(ip, allowTestNet) {
			return ip
		}
	}
	return ""
}

// parseIPv4 把 "27.187.130.163" 规范化成 "27.187.130.163"；不像 IPv4 就返回空串。
//
// 逐段做数值校验（每段 ≤255），这样 999.1.1.1 会被**整体拒绝**，
// 而不是被正则退化成 99.1.1.1。
func parseIPv4(s string) string {
	parts := strings.Split(strings.TrimSpace(s), ".")
	if len(parts) != 4 {
		return ""
	}
	out := make([]string, 4)
	for i, p := range parts {
		if p == "" || len(p) > 3 {
			return ""
		}
		n := 0
		for _, c := range p {
			if c < '0' || c > '9' {
				return ""
			}
			n = n*10 + int(c-'0')
		}
		if n > 255 {
			return ""
		}
		out[i] = fmt.Sprint(n) // 去掉前导零，便于跨源字面比较
	}
	return strings.Join(out, ".")
}

// validPublicIP 判定一个 IP 是否**可以作为本机公网出口**。
//
// 【为什么要这一层】三个源的共识是建立在"字面相同"上的，如果某个源把
// 127.0.0.1 或 10.x 这种内网地址当成结果返回（示例文本、错误页里的内网地址），
// 字面比较会把它当成有效答案参与投票。公网出口不可能是这些段，直接判为不可用。
//
// allowTestNet 供测试用：httptest 假站的响应里只能写文档保留段
// （RFC 5737 的 198.51.100.0/24 等），真实规则把它们当无效 ——
// 这个开关让同一套解析逻辑既能被测试，又不放松真实判定。
func validPublicIP(s string, allowTestNet bool) bool {
	ip := net.ParseIP(strings.TrimSpace(s))
	if ip == nil {
		return false
	}
	v4 := ip.To4()
	if v4 == nil {
		// 本机 IPv6 出口确实存在，但三个源都只答 IPv4（见 parseIP138 等），
		// 所以这里不做 IPv6 判定：真遇到原生 IPv6 出口，三个源都失败，
		// 结论是"三个源都没给出可用 IP"，比编一个 IPv6 出来诚实。
		return false
	}
	switch {
	case v4[0] == 0, v4[0] == 10, v4[0] == 127:
		return false
	case v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31:
		return false
	case v4[0] == 192 && v4[1] == 168:
		return false
	case v4[0] == 169 && v4[1] == 254: // link-local
		return false
	case v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127: // CGNAT
		return false
	case v4[0] >= 224: // 组播 / 保留
		return false
	}
	if !allowTestNet {
		// RFC 5737 文档段 + 192.0.2.0/24 等：只有测试会拿它们当"公网 IP"。
		switch {
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 2:
			return false
		case v4[0] == 198 && v4[1] == 51 && v4[2] == 100:
			return false
		case v4[0] == 203 && v4[1] == 0 && v4[2] == 113:
			return false
		}
	}
	return true
}

// htmlToText 把 HTML 压成"只有可见文字"的一行文本。
//
// 【为什么要压】ip138 的正文里 IP 是被标签隔开的（`[ 27.187.130.163 ]`、
// 换行、缩进），直接在原 HTML 上做正则要么被标签截断，要么得写很脆的
// 跨标签表达式。先剥 script/style（它们里面可能有无关 IP 或干扰数字），
// 再去标签、把空白合成一格，剩下的就是"页面读起来是什么样"。
func htmlToText(s string) string {
	s = scriptStyleRe.ReplaceAllString(s, " ")
	s = htmlTagRe.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, "&nbsp;", " ")
	s = strings.ReplaceAll(s, "&amp;", "&")
	return strings.Join(strings.Fields(s), " ")
}

var (
	scriptStyleRe = regexp.MustCompile(`(?is)<(script|style)\b[^>]*>.*?</\s*(script|style)\s*>`)
	htmlTagRe     = regexp.MustCompile(`(?s)<[^>]*>`)
)

// ------------------------------------------------------------------

// SiteTestResult 是一个"站点 × 节点"的测试结果。
//
// 之所以带 NodeID：这个结构同时喂两个界面 —— 普通的网站测试列表（按当前节点），
// 以及"网站 × 节点可达性矩阵"（同一个站点经不同节点通不通）。
type SiteTestResult struct {
	Site   string `json:"site"`
	URL    string `json:"url"`
	NodeID string `json:"nodeId"`
	Node   string `json:"node"`
	OK     bool   `json:"ok"`
	MS     int64  `json:"ms"`
	Status int    `json:"status"`
	Err    string `json:"err,omitempty"`
}

// TestSites 通过各节点的**本地监听端口**逐个测站点。
//
// 为什么走本地端口而不是直接调上游：这条路径和浏览器走的完全一样
// （监听口 → 前置 → 出口），测出来的才是用户真正会遇到的延迟。
//
// 节点之间并行、同一节点内串行：既不让总耗时等于"站点数×节点数×超时"，
// 也不至于把某一个节点的连接数打爆。
func (a *App) TestSites(ctx context.Context, sites []string, nodeIDs []string, timeout time.Duration) []SiteTestResult {
	if timeout <= 0 {
		timeout = 6 * time.Second
	}
	// 挑出要测的节点（没指定就测全部运行中的）
	type target struct {
		id   string
		name string
		port int
	}
	var targets []target
	views := a.Nodes()
	want := map[string]bool{}
	for _, id := range nodeIDs {
		want[id] = true
	}
	for _, v := range views {
		if v.State != StateRunning || v.ListenPort == 0 {
			continue
		}
		if len(want) > 0 && !want[v.ID] {
			continue
		}
		targets = append(targets, target{id: v.ID, name: v.Name, port: v.ListenPort})
	}
	if len(targets) == 0 {
		return []SiteTestResult{{Err: "没有正在运行的节点"}}
	}

	var (
		mu      sync.Mutex
		results []SiteTestResult
		wg      sync.WaitGroup
	)
	for _, tg := range targets {
		wg.Add(1)
		go func(tg target) {
			defer wg.Done()
			for _, site := range sites {
				r := testOneSite(ctx, tg.id, tg.name, tg.port, site, timeout)
				mu.Lock()
				results = append(results, r)
				mu.Unlock()
			}
		}(tg)
	}
	wg.Wait()
	return results
}

func testOneSite(ctx context.Context, nodeID, nodeName string, port int, site string, timeout time.Duration) SiteTestResult {
	url := site
	if !strings.Contains(url, "://") {
		url = "https://" + url
	}
	r := SiteTestResult{Site: site, URL: url, NodeID: nodeID, Node: nodeName}

	parsed, err := parseHostPort(url)
	if err != nil {
		r.Err = "地址不合法"
		return r
	}
	proxyAddr := net.JoinHostPort("127.0.0.1", fmt.Sprint(port))

	start := time.Now()
	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			// 只走这一个节点，绝不回退到直连 —— 否则"测试失败"会被直连成功掩盖
			Proxy: nil,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return proxy.DialSOCKS5(ctx, proxyAddr, addr, timeout)
			},
			// 有些站点对 HTTP/2 或连接复用敏感，测延迟用最朴素的方式
			DisableKeepAlives: true,
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err == nil {
		req.Header.Set("User-Agent", "PicoHop")
		req.Header.Set("Range", "bytes=0-2047") // 只要头一点点，测的是连通性不是带宽
		var resp *http.Response
		resp, err = client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			r.Status = resp.StatusCode
			// 2xx/3xx/4xx 都算"通了"（404 也说明链路是通的）；5xx 也不算链路问题
			r.OK = resp.StatusCode > 0 && resp.StatusCode < 600
		}
	}
	r.MS = time.Since(start).Milliseconds()
	if err != nil {
		r.Err = shortenNetErr(err)
	}
	_ = parsed
	return r
}

func parseHostPort(raw string) (string, error) {
	u := raw
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
	}
	if i := strings.IndexAny(u, "/?#"); i >= 0 {
		u = u[:i]
	}
	return u, nil
}

// shortenNetErr 把 net/http 那串很长的错误压成一句人话。
func shortenNetErr(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "context deadline exceeded"), strings.Contains(msg, "timeout"):
		return "超时"
	case strings.Contains(msg, "connection refused"):
		return "连接被拒绝"
	case strings.Contains(msg, "certificate"), strings.Contains(msg, "tls"):
		return "证书/TLS 失败"
	case strings.Contains(msg, "socks5"), strings.Contains(msg, "SOCKS5"):
		return msg
	}
	// 其余取最后一段（通常是 "dial tcp ...: xxx"）
	if i := strings.LastIndex(msg, ": "); i >= 0 && i+2 < len(msg) {
		return msg[i+2:]
	}
	return msg
}
