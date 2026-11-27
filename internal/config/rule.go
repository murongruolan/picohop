package config

import (
	"strings"
)

// ------------------------------------------------------------------
// 域名分流规则（第一期）
//
// 【它是什么】给「分流端口」（Settings.RulePort）用的一张域名规则表：从那个口
// 进来的连接，按目标域名决定**走哪条出口**——直连，或者走某个节点。
//
// 【为什么只有域名一种判据】第一期的范围就是"域名分流"。DNS 分流（国内域名用
// 国内 DNS、节点侧解析）与进程/应用分流（PROCESS-NAME 那类）**都不在这一期**：
//   - DNS 分流要动解析路径，是另一条链路；
//   - 进程匹配要先按客户端来源端口反查 PID（Windows 上还要过一遍
//     GetExtendedTcpTable），判据与生命周期都和域名规则完全不同。
//
// 所以这里刻意**没有**留下"以后好扩展"的空壳字段（协议、端口范围、进程名……）：
// 一个用不上的字段就是一处会漂移的真相。但 Rule 的形状留了余地 —— 将来的
// 规则类型只是多一个 Type 取值、多一张表，主结构（顺序 + 首个命中 + 默认动作）
// 不用动。
//
// 【为什么这些纯函数在 config 包】"规则长什么样、怎么写才合法、怎么匹配"是配置
// 语义；proxy 包只应该问"这条连接该走谁"。把匹配放在 config，proxy 才能只依赖
// 一个 Router 接口（见 internal/proxy/handler.go），单测也不必起真的监听器。
// ------------------------------------------------------------------

// 规则的匹配类型。
//
// 【为什么直接用字符串落盘，而不是整数枚举】配置文件是给人看的（用户会手工编辑、
// 会贴到 issue 里）。整数枚举在文件里是 "type": 2 这种谁都不认识的东西，
// 而字符串 "domain-suffix" 一眼就是它自己的文档。
const (
	// RuleTypeDomain 全等匹配：值 "example.com" 只命中 example.com 本身。
	RuleTypeDomain = "domain"
	// RuleTypeDomainSuffix 后缀匹配：值 "example.com" 命中 example.com
	// 以及它的任意层级子域（a.example.com、a.b.example.com）。
	//
	// 【为什么后缀要逐级剥标签，而不是 hasSuffix 一下】字符串后缀是**错的**：
	// "notexample.com" 以 "example.com" 结尾，但它完全是另一个域名。正确做法是
	// 按标签逐级剥（a.b.c.d → a.b.c.d / b.c.d / c.d / d），只认**标签边界**上的
	// 相等 —— 这也正好把单次匹配变成 O(标签数)（域名标签最多几个），
	// 与规则条数无关。
	RuleTypeDomainSuffix = "domain-suffix"
	// RuleTypeDomainKeyword 关键字匹配：值 "google" 命中任何含它的域名。
	RuleTypeDomainKeyword = "domain-keyword"
)

// ActionDirect 是规则动作里的"直连"。
//
// 【为什么不是空字符串】空串在这个项目里已经被"没设过"占用了
// （Node.Front 的空串 = 没选前置 = 直连；但那是**结构体零值**的语义）。
// 规则动作要能明确表达"用户就是要直连"，而且要和"用户什么都没填"分开 ——
// 后者是配置写坏了，必须报出来（见 Validate），不能被当成一个静默的直连。
//
// 【为什么直连要走**显式**出口】"配了节点却从本机 IP 出去"是这个项目最不能
// 接受的失败方式（见 internal/proxy/upstream.go 里 NewUpstream 的那段注释）。
// 所以直连不是"没有出口"，而是一个**被明确选中**的出口：日志与连接表里都能
// 看到"直连"这两个字，绝不静默发生。
const ActionDirect = "direct"

// Rule 是一条域名分流规则。
//
// 【顺序敏感】规则自上而下、**首个命中**生效（与主流实现一致）。所以它在
// 配置里是一条有序列表，界面上也必须是可拖拽排序的列表。
type Rule struct {
	// Type 取 RuleTypeDomain / RuleTypeDomainSuffix / RuleTypeDomainKeyword。
	Type string `json:"type"`
	// Value 是域名/后缀/关键字原文（小写，落盘可读）。
	Value string `json:"value"`
	// Action 是命中之后走哪儿：ActionDirect 或某个节点的 ID。
	//
	// 【为什么用节点 ID 而不是节点名】名字是用户随时会改的显示字段，而规则要
	// 长期有效；用名字会让"改个别名"静默改掉分流结果。ID 与 Node.Front 引用
	// 前置节点是同一套表示法。
	Action string `json:"action"`
	// Enabled 为 false 时这条规则**保留在配置里但不参与匹配**
	// （用户常常是"先关掉看看效果"，直接删掉等于逼他重打一遍）。
	Enabled bool `json:"enabled"`
}

// IsSupportedRuleType 判断规则类型是否是本期支持的那三种。
func IsSupportedRuleType(t string) bool {
	switch t {
	case RuleTypeDomain, RuleTypeDomainSuffix, RuleTypeDomainKeyword:
		return true
	default:
		return false
	}
}

// RuleTypeLabel 返回规则类型的界面显示名。
func RuleTypeLabel(t string) string {
	switch t {
	case RuleTypeDomain:
		return "全等域名"
	case RuleTypeDomainSuffix:
		return "域名后缀"
	case RuleTypeDomainKeyword:
		return "域名关键字"
	default:
		return t
	}
}

// NormalizeRuleValue 归一化规则取值：去空白 + 转小写。
//
// 【域名与小写】域名大小写不敏感（RFC 4343），统一小写之后
//   - 匹配不必每次都做大小写折叠；
//   - 配置里同一条规则不会因为大小写不同而看起来像两条。
//
// 【注意：这一条只对域名成立】将来若加进程名规则，那是"忽略大小写全等"，
// 语义与域名后缀/关键字都不同（Windows 的进程名不区分大小写，但没有"后缀"
// 这回事）。别把这里的归一化顺手复用到那类规则上。
func NormalizeRuleValue(v string) string {
	return strings.ToLower(strings.TrimSpace(v))
}

// NormalizeRuleAction 归一化规则动作。
//
// 空串是"没填"——**保留为空**，由 Validate 报出来。绝不在这里兜底成 direct：
// 那会把"配置写坏了"变成一个静默的直连（正是红线要防的那种事）。
// 只有显式写成 direct / DIRECT 这类大小写变体时才归一到 ActionDirect。
func NormalizeRuleAction(a string) string {
	v := strings.TrimSpace(a)
	if strings.EqualFold(v, ActionDirect) {
		return ActionDirect
	}
	return v
}

// NormalizeRules 就地归一化整张规则表（写入路径专用）。
//
// 【为什么只归一化、不丢弃】类型不认识、值为空、动作没填的规则都**原样留下**：
// 它们会被 Validate 报出来，用户能看见并修。悄悄删掉等于让用户丢数据，
// 而他只会觉得"我加的规则自己没了"。
//
// 【为什么 nil 补成空切片】配置文件里 rules: null 与 rules: [] 对使用者是
// 同一件事，但序列化出来一个是 null、一个是 []。统一成 []，界面拿到的永远是
// 一个能直接 v-for 的数组。
func NormalizeRules(rules []Rule) []Rule {
	out := make([]Rule, 0, len(rules))
	for _, r := range rules {
		r.Type = strings.TrimSpace(r.Type)
		r.Value = NormalizeRuleValue(r.Value)
		r.Action = NormalizeRuleAction(r.Action)
		out = append(out, r)
	}
	return out
}

// RuleDefaultAction 返回规则表的"全不命中"动作，空 = 直连。
//
// 【为什么默认是直连】与主流实现一致，也是"最不意外"的那一边：用户还没配任何
// 规则时，分流端口的表现应该与"直接连"一样。界面上必须把当前取值写清楚
// （见「域名分流」页里的说明），因为"默认动作"一旦被用户改成某个节点，
// 所有不命中的流量都会从那里出去 —— 那是要让他一眼看到的事。
func (s Settings) RuleDefaultAction() string {
	return NormalizeRuleAction(s.RuleDefaultActionRaw)
}

// RulePortEnabled 说明「分流端口」是不是开着。
//
// 【0 = 关闭是**显式**语义，不需要"键在不在"这一位】与 GlobalNodePort 不同：
// 那个端口有"首次设置全局节点时自动分配"的行为，所以必须区分"从没设过"与
// "用户显式设成 0"（见 Settings.GlobalNodePortExplicit 的长注释）。分流端口
// **没有**任何自动分配 —— 它一定得由用户自己填一个号。于是两种情况的行为完全
// 相同（都=关闭），再多存一位"设过没有"只是多一处会漂移的状态。
//
// 负数一律当关闭（多半是手工把配置文件改坏了，Validate 会报出来；运行期不因为
// 一个坏值把整条启动路径拖崩）。
func (s Settings) RulePortEnabled() bool { return s.RulePort > 0 }

// RulePortHost 返回分流端口实际监听的地址。
//
// 【为什么与节点端口用同一套规则】分流端口就是一个"mixed 口"（SOCKS5 + HTTP），
// 对局域网的暴露程度必须与节点端口一致：打开「允许局域网」时一起开放，
// 关着时一起只监听回环。规则只能有一份，否则就会出现"节点拉回了回环、
// 分流口却还开在 0.0.0.0 上"的缝（与 Settings.GlobalNodePortHost 同一个理由）。
//
// 【RulePortLocalOnly 的优先级**高于** AllowLan】用户勾了"仅本机监听"就是
// 明确不想让分流口对局域网开放：哪怕他已经打开「允许局域网」共享别的节点，
// 这个口也必须留在回环上。否则"开局域网共享一个节点"会顺带把本机分流口
// 炸停（缺鉴权时被审查 #22 拒绝），这正是 T2.3 要修的那条。
func (s Settings) RulePortHost() string {
	if s.RulePortLocalOnly {
		return "127.0.0.1"
	}
	if s.AllowLan {
		return "0.0.0.0"
	}
	return "127.0.0.1"
}

// RulePortHasAuth 说明分流端口是否**配齐**了本地端口鉴权。
//
// 判据与 config.Node.HasListenAuth 完全一致：用户名与密码都非空白才算配齐。
// 半套凭据（只填用户名或只填密码）不算 —— 否则局域网里任何人猜到用户名
// 就能用（与节点端口那条注释同一个理由）。
func (s Settings) RulePortHasAuth() bool {
	return strings.TrimSpace(s.RuleListenUsername) != "" && strings.TrimSpace(s.RuleListenPassword) != ""
}

// ------------------------------------------------------------------
// 编译一次、整体替换的匹配表
// ------------------------------------------------------------------

// compiledRule 是一条已归一化、已编号的规则。
//
// index 是它在配置里的下标 —— **顺序敏感靠的就是它**：三类匹配各查各的表，
// 拿到候选之后取下标最小的那一条，就等价于"自上而下、首个命中"。
type compiledRule struct {
	index int
	rule  Rule
}

// RouteTable 是编译好的分流规则表：匹配一次是 O(标签数 + 关键字数)，
// 与规则总条数无关（关键字那一档除外，见下面的说明）。
//
// 【为什么"编译一次、整体替换"】与本项目其它状态（配置快照、端口状态机）
// 是同一个风格：编译期只发生在配置变更时，拨号路径上只有纯查表 ——
// 没有锁、没有惰性初始化、也不会在拨号途中文案变一半。
type RouteTable struct {
	byDomain  map[string]compiledRule // 全等：值 -> 规则
	bySuffix  map[string]compiledRule // 后缀：**整段后缀**（含点）-> 规则，查表时逐级剥标签
	keywords  []compiledRule          // 关键字：按配置顺序
	defaultTo string                  // 全不命中时的动作（空 = 直连）
}

// BuildRouteTable 把配置里的规则表编译成匹配表。
//
// 传入的 lookupAction 用来把动作解析成"节点 ID"，只服务于**默认动作**：
// 默认动作若填了节点名（用户在界面上选了某个节点，而界面提交的本来就是 ID，
// 但手工编辑过的配置里可能是名字），这里容忍一次 —— 而规则自己的动作不这么做，
// 它必须与界面写进去的表示法完全一致（见 Validate 里的报错）。
func BuildRouteTable(s Settings, lookupAction func(string) (string, bool)) RouteTable {
	t := RouteTable{
		byDomain: map[string]compiledRule{},
		bySuffix: map[string]compiledRule{},
	}
	for i, r := range s.Rules {
		// 关闭的规则**不进表**（保留在配置里，但不参与匹配）。
		if !r.Enabled {
			continue
		}
		v := NormalizeRuleValue(r.Value)
		if v == "" {
			continue // 空值规则不参与匹配（Validate 会报出来）
		}
		// 归一化后的取值也写回规则副本：匹配与日志里用的必须是同一份文本。
		r.Value = v
		r.Action = NormalizeRuleAction(r.Action)
		cr := compiledRule{index: i, rule: r}
		switch r.Type {
		case RuleTypeDomain:
			if prev, ok := t.byDomain[v]; !ok || cr.index < prev.index {
				t.byDomain[v] = cr
			}
		case RuleTypeDomainSuffix:
			key := suffixKey(v)
			if prev, ok := t.bySuffix[key]; !ok || cr.index < prev.index {
				t.bySuffix[key] = cr
			}
		case RuleTypeDomainKeyword:
			t.keywords = append(t.keywords, cr)
		}
	}
	t.defaultTo = NormalizeRuleAction(s.RuleDefaultActionRaw)
	// 默认动作解析不出节点时**保持原样**（那份节点可能只是暂时不在，比如配置
	// 刚被手工改过）。运行期发现它不是一个存在的节点时会 fail-closed 报错，
	// 绝不静默直连 —— 见 internal/app/rulesport.go 的 route。
	if lookupAction != nil && t.defaultTo != "" && t.defaultTo != ActionDirect {
		if id, ok := lookupAction(t.defaultTo); ok {
			t.defaultTo = id
		}
	}
	return t
}

// suffixKey 把后缀规则的值补成"以点开头"的形式，让查表可以直接用
// ".example.com" 去匹配剥出来的后缀 ".example.com"。
//
// 【为什么要带前导点】不带点的话，"example.com" 会命中 "notexample.com"
// （字符串前缀的经典错误）。带上点之后，只有标签边界上的相等才会命中。
func suffixKey(v string) string {
	if strings.HasPrefix(v, ".") {
		return v
	}
	return "." + v
}

// Lookup 在表里找出作用于 host 的那条规则。
//
// 返回 (动作, 规则配置, true)；一个都没命中时返回 ("", Rule{}, false)。
// 调用方拿到 false 时应该去问 DefaultAction()。
//
// 【顺序语义】三类匹配的结果合起来按下标取最小 —— 也就是"自上而下、
// 首个命中"，与配置里的书写顺序完全一致（用户把关键字规则拖到后缀规则
// 前面，就应该先命中关键字那一条）。
func (t *RouteTable) Lookup(host string) (string, Rule, bool) {
	// 【为什么在拨号那一刻才做这个归一化】目标地址的形式由客户端决定：
	// SOCKS5 可能给域名，也可能直接给 IP；HTTP CONNECT 给的 host 还可能带
	// 方括号（IPv6）或末尾的点（FQDN 的根）。这里统一成"纯小写域名"。
	// IP 字面量也照样走这条路：它不会命中任何域名规则，于是落进默认动作 ——
	// 这是对的（第一期没有 IP 规则）。
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" {
		return "", Rule{}, false
	}

	best := compiledRule{index: -1}
	keep := func(cr compiledRule) {
		if best.index < 0 || cr.index < best.index {
			best = cr
		}
	}

	// 1) 全等
	if cr, ok := t.byDomain[h]; ok {
		keep(cr)
	}

	// 2) 后缀
	//
	// 【为什么先拿整个 host 查一次后缀表】后缀规则要同时命中"域名本身"与它的
	// 子域：example.com 自己也得被 domain-suffix: example.com 命中（主流实现都是
	// 这个语义：suffix 是"以它结尾"）。下面那个循环只查点之后的部分，够不到
	// 整个 host，所以这里补一次。
	if cr, ok := t.bySuffix[suffixKey(h)]; ok {
		keep(cr)
	}
	// 逐级剥标签：a.b.c.d 依次试 .b.c.d、.c.d、.d（.a.b.c.d 上面已经查过）。
	if len(t.bySuffix) > 0 {
		for i := 0; i < len(h); i++ {
			if h[i] != '.' {
				continue
			}
			if cr, ok := t.bySuffix[h[i:]]; ok {
				keep(cr)
			}
		}
	}

	// 3) 关键字：少量 strings.Contains。
	//
	// 【为什么 v1 用 Contains 就够，以及将来怎么升级】这一期的规则量是"用户
	// 手打的几条到几十条"，Contains 的成本（每条一次子串搜索）远小于一次
	// 拨号。真到了几百上千条（导入规则集）时，正确做法不是"把 Contains 写快
	// 一点"，而是**换掉这一档的表示**：为关键字建立 Aho-Corasick 自动机，
	// 一次扫描找出全部命中，再按下标取最小；那时这个函数的外部契约
	// （Lookup(host) -> 首个命中）一个字都不用改。
	for _, cr := range t.keywords {
		if strings.Contains(h, cr.rule.Value) {
			keep(cr)
		}
	}

	if best.index < 0 {
		return "", Rule{}, false
	}
	return NormalizeRuleAction(best.rule.Action), best.rule, true
}

// DefaultAction 返回"全不命中"时的动作：空串 = 直连。
func (t *RouteTable) DefaultAction() string { return t.defaultTo }
