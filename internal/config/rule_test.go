package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// 匹配表：全等 / 后缀逐级 / 关键字
// ---------------------------------------------------------------------------

// ruleTable 造一份编译好的表（不经配置文件的捷径，专测匹配语义）。
func ruleTable(t *testing.T, rules ...Rule) RouteTable {
	t.Helper()
	for i := range rules {
		rules[i].Enabled = true
	}
	return BuildRouteTable(Settings{Rules: rules}, nil)
}

func TestRouteTableDomainExactOnly(t *testing.T) {
	tab := ruleTable(t, Rule{Type: RuleTypeDomain, Value: "example.com", Action: "n1"})

	if _, _, ok := tab.Lookup("example.com"); !ok {
		t.Fatal("全等规则应当命中 example.com")
	}
	// 【为什么这两条必须不命中】"全等"就是全等：子域与"以它结尾的另一个域名"
	// 都不是它。把它们算进来等于悄悄把 domain 变成了 domain-suffix。
	for _, host := range []string{"www.example.com", "notexample.com", "example.com.cn"} {
		if _, _, ok := tab.Lookup(host); ok {
			t.Fatalf("全等规则不该命中 %q", host)
		}
	}
}

func TestRouteTableSuffixStripsLabelsOneByOne(t *testing.T) {
	tab := ruleTable(t, Rule{Type: RuleTypeDomainSuffix, Value: "example.com", Action: "n1"})

	for _, host := range []string{"example.com", "www.example.com", "a.b.c.example.com"} {
		if _, _, ok := tab.Lookup(host); !ok {
			t.Fatalf("后缀规则应当命中 %q", host)
		}
	}
	// 【这几条正是"逐级剥标签"要解决的问题】用 strings.HasSuffix 判的话，
	// notexample.com 会命中（字符串确实以 example.com 结尾），而它是另一个域名。
	for _, host := range []string{"notexample.com", "example.com.cn", "xexample.com", "comexample.com"} {
		if _, _, ok := tab.Lookup(host); ok {
			t.Fatalf("后缀规则不该命中 %q（标签边界不相等）", host)
		}
	}
	// 【为什么 "com" 也命中 example.com】后缀的语义是"以它结尾、且标签边界对齐"：
	// example.com 确实以 .com 结尾。这正是当年用 strings.HasSuffix 踩坑的**正确**
	// 那一面（错的只是它没有检查前导点），所以这里如实断言它命中。
	tab2 := ruleTable(t, Rule{Type: RuleTypeDomainSuffix, Value: "com", Action: "n1"})
	if _, _, ok := tab2.Lookup("example.com"); !ok {
		t.Fatal("后缀规则 \"com\" 应当命中 example.com（.com 就是它的后缀）")
	}
	// 但 "ome" 这种不落在标签边界上的后缀不该命中
	tab3 := ruleTable(t, Rule{Type: RuleTypeDomainSuffix, Value: "ome", Action: "n1"})
	if _, _, ok := tab3.Lookup("example.com"); ok {
		t.Fatal("后缀 \"ome\" 不该命中 example.com（不在标签边界上）")
	}
}

func TestRouteTableKeywordContains(t *testing.T) {
	tab := ruleTable(t, Rule{Type: RuleTypeDomainKeyword, Value: "google", Action: "n1"})

	for _, host := range []string{"google.com", "www.google.co.jp", "notgoogle"} {
		if _, _, ok := tab.Lookup(host); !ok {
			t.Fatalf("关键字规则应当命中 %q", host)
		}
	}
	if _, _, ok := tab.Lookup("gstatic.com"); ok {
		t.Fatal("关键字规则不该命中 gstatic.com")
	}
}

func TestRouteTableLowercasesAndTrims(t *testing.T) {
	// 规则值大小写混合 + 前后空白：编译时必须归一
	tab := ruleTable(t, Rule{Type: RuleTypeDomainSuffix, Value: "  ExAmPle.COM ", Action: "n1"})
	// 目标大小写混合 + FQDN 末尾的点：查表时也必须归一
	for _, host := range []string{"WWW.Example.Com", "www.example.com.", "Example.COM"} {
		if _, _, ok := tab.Lookup(host); !ok {
			t.Fatalf("大小写/末尾点都应被归一，%q 应当命中", host)
		}
	}
	// 空目标不该 panic、也不该命中
	if _, _, ok := tab.Lookup(""); ok {
		t.Fatal("空目标不该命中任何规则")
	}
}

// ---------------------------------------------------------------------------
// 顺序敏感：首个命中
// ---------------------------------------------------------------------------

func TestRouteTableFirstMatchWins(t *testing.T) {
	// 关键字在前、后缀在后：google.com 两条都命中，取**第一条**（关键字）
	tab := ruleTable(t,
		Rule{Type: RuleTypeDomainKeyword, Value: "google", Action: "kw"},
		Rule{Type: RuleTypeDomainSuffix, Value: "google.com", Action: "sfx"},
	)
	action, rule, ok := tab.Lookup("www.google.com")
	if !ok || action != "kw" {
		t.Fatalf("应当命中第一条（关键字），实际 action=%q ok=%v", action, ok)
	}
	if rule.Value != "google" {
		t.Fatalf("命中的规则应当是关键字那条，实际 %+v", rule)
	}

	// 把两条换个位置：同一次查询必须改判成后缀那条 —— 这就是"顺序敏感"
	tab2 := ruleTable(t,
		Rule{Type: RuleTypeDomainSuffix, Value: "google.com", Action: "sfx"},
		Rule{Type: RuleTypeDomainKeyword, Value: "google", Action: "kw"},
	)
	if action, _, _ := tab2.Lookup("www.google.com"); action != "sfx" {
		t.Fatalf("换序之后应当命中后缀那条，实际 %q", action)
	}

	// 同类型之间同样按顺序：两条后缀规则都能命中 a.b.c（c 与 b.c），取靠前的
	tab3 := ruleTable(t,
		Rule{Type: RuleTypeDomainSuffix, Value: "b.c", Action: "second"},
		Rule{Type: RuleTypeDomainSuffix, Value: "c", Action: "third"},
	)
	if action, _, _ := tab3.Lookup("a.b.c"); action != "second" {
		t.Fatalf("同类型规则也应当取靠前的那条，实际 %q", action)
	}
}

func TestRouteTableDisabledRuleDoesNotMatch(t *testing.T) {
	tab := BuildRouteTable(Settings{
		Rules: []Rule{
			{Type: RuleTypeDomainSuffix, Value: "example.com", Action: "off", Enabled: false},
			{Type: RuleTypeDomainSuffix, Value: "example.com", Action: "on", Enabled: true},
		},
	}, nil)
	action, _, ok := tab.Lookup("www.example.com")
	if !ok || action != "on" {
		t.Fatalf("停用的规则不该参与匹配，实际 action=%q ok=%v", action, ok)
	}

	// 整张表都停用 = 一条规则都没有
	tab2 := BuildRouteTable(Settings{
		Rules: []Rule{{Type: RuleTypeDomainSuffix, Value: "example.com", Action: "off", Enabled: false}},
	}, nil)
	if _, _, ok := tab2.Lookup("www.example.com"); ok {
		t.Fatal("全部停用时不该命中任何规则")
	}
	// 空取值的规则也不参与匹配（它会被 Validate 报出来）
	tab3 := BuildRouteTable(Settings{Rules: []Rule{{Type: RuleTypeDomain, Value: "  ", Action: "x", Enabled: true}}}, nil)
	if _, _, ok := tab3.Lookup("x"); ok {
		t.Fatal("空取值规则不该参与匹配")
	}
}

// ---------------------------------------------------------------------------
// 默认动作
// ---------------------------------------------------------------------------

func TestRouteTableDefaultAction(t *testing.T) {
	// 空 = 直连（这条约定收在 RuleDefaultAction 里）
	if d := (Settings{}).RuleDefaultAction(); d != "" {
		t.Fatalf("空默认动作应当是空串（= 直连），实际 %q", d)
	}
	if d := (Settings{RuleDefaultActionRaw: "DIRECT"}).RuleDefaultAction(); d != ActionDirect {
		t.Fatalf("大小写变体应当归一到 %q，实际 %q", ActionDirect, d)
	}
	if d := (Settings{RuleDefaultActionRaw: " node-1 "}).RuleDefaultAction(); d != "node-1" {
		t.Fatalf("动作应当去空白，实际 %q", d)
	}

	tab := BuildRouteTable(Settings{RuleDefaultActionRaw: "n9"}, nil)
	if got := tab.DefaultAction(); got != "n9" {
		t.Fatalf("默认动作应当是 n9，实际 %q", got)
	}
	if _, _, ok := tab.Lookup("nothing.example"); ok {
		t.Fatal("没有规则时不该有命中，调用方应当去问 DefaultAction")
	}
}

func TestBuildRouteTableResolvesDefaultActionByName(t *testing.T) {
	// 默认动作是"节点名"时容忍一次按名字解析（手工编辑过的配置里可能是名字）；
	// 规则自己的动作不这么做 —— 名字会随用户改名而失效（见 Validate 的实现）。
	tab := BuildRouteTable(Settings{RuleDefaultActionRaw: "香港 01"}, func(a string) (string, bool) {
		if a == "香港 01" {
			return "n-hk", true
		}
		return "", false
	})
	if got := tab.DefaultAction(); got != "n-hk" {
		t.Fatalf("默认动作应当解析成节点 ID，实际 %q", got)
	}
	// 解析不出来时保持原样（运行期会 fail-closed 报错，绝不静默直连）
	tab2 := BuildRouteTable(Settings{RuleDefaultActionRaw: "不存在"}, func(string) (string, bool) { return "", false })
	if got := tab2.DefaultAction(); got != "不存在" {
		t.Fatalf("解析不出来时应当保持原样，实际 %q", got)
	}
}

// ---------------------------------------------------------------------------
// 归一化与配置兼容
// ---------------------------------------------------------------------------

func TestNormalizeRulesLowercasesAndKeepsEveryRule(t *testing.T) {
	out := NormalizeRules([]Rule{
		{Type: " domain-suffix ", Value: "  Example.COM  ", Action: " DIRECT ", Enabled: true},
		{Type: "domain", Value: "", Action: "", Enabled: true},
	})
	if out[0].Type != "domain-suffix" || out[0].Value != "example.com" || out[0].Action != ActionDirect {
		t.Fatalf("规则应当被归一化，实际 %+v", out[0])
	}
	// 【为什么"类型不认识 / 值空 / 动作空"的规则必须留下】它们会被 Validate
	// 报出来，用户能看见并修；悄悄删掉等于让用户丢数据。
	if len(out) != 2 {
		t.Fatalf("归一化不许丢规则，实际 %d 条", len(out))
	}
	if out[1].Action != "" {
		t.Fatalf("空动作必须保持为空（不能兜底成 direct），实际 %q", out[1].Action)
	}
	if got := NormalizeRules(nil); got == nil || len(got) != 0 {
		t.Fatalf("nil 应当归一成空切片，实际 %#v", got)
	}
}

// TestOldConfigWithoutRuleKeysKeepsOldBehavior 是老配置的兼容性硬要求。
//
// 【它证明的是什么】一份"这个功能上线之前"的配置载入之后：
//   - rulePort 是 0（不监听任何口）；
//   - 一条规则都没有；
//   - 默认动作是空（= 直连，但因为没有端口，它一点作用都没有）；
//   - 端口清单里凭空多出来的分流口一个都没有；
//   - 校验是全绿的（老配置不该因为新功能开始报错）。
func TestOldConfigWithoutRuleKeysKeepsOldBehavior(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	// 手工写一份"没有 rulePort / rules / ruleDefaultAction 这三个键"的配置
	old := `{
	  "version": 3,
	  "front": {"type": "socks5", "host": "127.0.0.1", "port": 10808, "timeoutMs": 10000},
	  "settings": {"portStart": 10810, "idleTimeoutSec": 300},
	  "nodes": [
	    {"id": "n1", "name": "A", "protocol": "socks5", "listenHost": "127.0.0.1",
	     "listenPort": 10810, "front": "", "server": "h", "port": 1}
	  ]
	}`
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("老配置应当能载入：%v", err)
	}
	if cfg.Settings.RulePort != 0 {
		t.Fatalf("没有 rulePort 这个键 = 0（关闭），实际 %d", cfg.Settings.RulePort)
	}
	if cfg.Settings.RulePortEnabled() {
		t.Fatal("老配置的分流端口必须是关闭的")
	}
	if len(cfg.Settings.Rules) != 0 {
		t.Fatalf("老配置不该有规则，实际 %+v", cfg.Settings.Rules)
	}
	if d := cfg.Settings.RuleDefaultAction(); d != "" {
		t.Fatalf("默认动作应当是空，实际 %q", d)
	}
	// 端口清单里不该出现分流口
	for p, who := range cfg.LocalListenPorts() {
		if who == "分流端口" {
			t.Fatalf("分流口没开，端口清单里不该有它（%d）", p)
		}
	}
	if issues := cfg.Validate(); len(issues) != 0 {
		t.Fatalf("老配置不该因为新功能开始报错：%+v", issues)
	}
}

// TestRulesRoundTripThroughJSON 锁死"字段名与后端契约"。
//
// 前端是按这三个 json 名发回来的（rulePort / ruleDefaultAction / rules 里的
// type,value,action,enabled）；名字写错的话保存会静默丢掉整张规则表。
func TestRulesRoundTripThroughJSON(t *testing.T) {
	cfg := Default()
	if err := json.Unmarshal([]byte(`{
	  "settings": {
	    "rulePort": 10820,
	    "ruleDefaultAction": "direct",
	    "rules": [
	      {"type": "domain-suffix", "value": "example.com", "action": "n1", "enabled": true},
	      {"type": "domain", "value": "a.com", "action": "direct", "enabled": false}
	    ]
	  }
	}`), cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Settings.RulePort != 10820 {
		t.Fatalf("rulePort 没解析出来：%d", cfg.Settings.RulePort)
	}
	if cfg.Settings.RuleDefaultAction() != ActionDirect {
		t.Fatalf("ruleDefaultAction 没解析出来：%q", cfg.Settings.RuleDefaultActionRaw)
	}
	if len(cfg.Settings.Rules) != 2 {
		t.Fatalf("rules 没解析出来：%+v", cfg.Settings.Rules)
	}
	if cfg.Settings.Rules[0].Type != RuleTypeDomainSuffix || cfg.Settings.Rules[0].Enabled != true {
		t.Fatalf("规则字段没解析出来：%+v", cfg.Settings.Rules[0])
	}
	if cfg.Settings.Rules[1].Enabled {
		t.Fatalf("enabled:false 必须是假：%+v", cfg.Settings.Rules[1])
	}

	// 再序列化一次，键名必须还在（否则"保存一次就丢规则"）
	data, err := cfg.Encode()
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, key := range []string{`"rulePort"`, `"rules"`, `"ruleDefaultAction"`, `"domain-suffix"`} {
		if !strings.Contains(text, key) {
			t.Fatalf("序列化结果里少了 %s：\n%s", key, text)
		}
	}
}

// ---------------------------------------------------------------------------
// 校验
// ---------------------------------------------------------------------------

func TestValidateRules(t *testing.T) {
	base := func(rules []Rule, action string, port int) *Config {
		c := Default()
		c.Nodes = []Node{
			{ID: "n1", Name: "A", Protocol: ProtocolSOCKS5, ListenPort: 10810, Server: "h", Port: 1},
		}
		c.Settings.Rules = rules
		c.Settings.RuleDefaultActionRaw = action
		c.Settings.RulePort = port
		return c
	}
	hasField := func(issues []Issue, field string) bool {
		for _, i := range issues {
			if i.Field == field {
				return true
			}
		}
		return false
	}

	t.Run("合法配置一条都不报", func(t *testing.T) {
		c := base([]Rule{
			{Type: RuleTypeDomain, Value: "a.com", Action: "direct", Enabled: true},
			{Type: RuleTypeDomainSuffix, Value: "b.com", Action: "n1", Enabled: true},
			// 停用的规则**不查动作**：它不参与匹配，还没填动作是"先加一行、待会儿再选"
			// 的正常中间态。类型与取值照查（那两样不会因为启用而变），见下面的用例。
			{Type: RuleTypeDomainKeyword, Value: "kw", Action: "", Enabled: false},
		}, "n1", 10820)
		if issues := c.Validate(); len(issues) != 0 {
			t.Fatalf("合法配置不该有问题：%+v", issues)
		}
	})

	t.Run("停用的规则仍然查类型与取值", func(t *testing.T) {
		// 【为什么这两样照查】启停只是"参不参与匹配"；类型写错、取值空着是**永久**
		// 的问题，用户把它打开时会立刻踩到，所以现在就告诉他。
		c := base([]Rule{
			{Type: "geoip", Value: "cn", Action: "direct", Enabled: false},
			{Type: RuleTypeDomain, Value: "  ", Action: "", Enabled: false},
		}, "", 0)
		issues := c.Validate()
		if !hasField(issues, "type") || !hasField(issues, "value") {
			t.Fatalf("停用的规则也要查类型与取值：%+v", issues)
		}
		if hasField(issues, "action") {
			t.Fatalf("停用的规则不该查动作：%+v", issues)
		}
	})

	t.Run("非法类型", func(t *testing.T) {
		c := base([]Rule{{Type: "geoip", Value: "cn", Action: "direct", Enabled: true}}, "", 0)
		issues := c.Validate()
		if !hasField(issues, "type") {
			t.Fatalf("不支持的规则类型必须报出来：%+v", issues)
		}
	})

	t.Run("空取值", func(t *testing.T) {
		c := base([]Rule{{Type: RuleTypeDomain, Value: "   ", Action: "direct", Enabled: true}}, "", 0)
		if issues := c.Validate(); !hasField(issues, "value") {
			t.Fatalf("空取值必须报出来：%+v", issues)
		}
	})

	t.Run("空动作", func(t *testing.T) {
		c := base([]Rule{{Type: RuleTypeDomain, Value: "a.com", Action: "  ", Enabled: true}}, "", 0)
		if issues := c.Validate(); !hasField(issues, "action") {
			t.Fatalf("空动作必须报出来（绝不能当直连）：%+v", issues)
		}
	})

	t.Run("非法节点 id", func(t *testing.T) {
		c := base([]Rule{{Type: RuleTypeDomain, Value: "a.com", Action: "nope", Enabled: true}}, "", 0)
		if issues := c.Validate(); !hasField(issues, "action") {
			t.Fatalf("引用不存在的节点必须报出来：%+v", issues)
		}
		// 默认动作同样要查
		c2 := base(nil, "nope", 0)
		if issues := c2.Validate(); !hasField(issues, "ruleDefaultAction") {
			t.Fatalf("默认动作引用不存在的节点必须报出来：%+v", issues)
		}
		// 空默认动作 = 直连，合法
		c3 := base(nil, "", 0)
		if issues := c3.Validate(); len(issues) != 0 {
			t.Fatalf("空默认动作应当合法：%+v", issues)
		}
	})

	t.Run("端口范围", func(t *testing.T) {
		c := base(nil, "", -1)
		if issues := c.Validate(); !hasField(issues, "rulePort") {
			t.Fatalf("负数端口必须报出来：%+v", issues)
		}
		c2 := base(nil, "", 70000)
		if issues := c2.Validate(); !hasField(issues, "rulePort") {
			t.Fatalf("超范围端口必须报出来：%+v", issues)
		}
		c3 := base(nil, "", 0)
		if issues := c3.Validate(); hasField(issues, "rulePort") {
			t.Fatalf("0 = 关闭，不该报错：%+v", issues)
		}
	})

	t.Run("端口冲突", func(t *testing.T) {
		cases := []struct {
			name string
			mut  func(*Config)
		}{
			{"撞节点端口", func(c *Config) { c.Settings.RulePort = 10810 }},
			{"撞全局前置端口", func(c *Config) {
				c.Front = Front{Type: FrontTypeSocks5, Host: "127.0.0.1", Port: 10808, TimeoutMs: 10000}
				c.Settings.RulePort = 10808
			}},
			{"撞全局节点端口", func(c *Config) {
				c.Settings.GlobalNodePort = 10830
				c.Settings.RulePort = 10830
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				c := base(nil, "", 10820)
				tc.mut(c)
				if issues := c.Validate(); !hasField(issues, "rulePort") {
					t.Fatalf("端口冲突必须报出来：%+v", issues)
				}
			})
		}
	})

	t.Run("分流端口撞上自己不算冲突", func(t *testing.T) {
		// 这条是 validListenOwner 的"排除自己"判据：少了它，分流口永远报冲突
		c := base(nil, "", 10820)
		if issues := c.Validate(); len(issues) != 0 {
			t.Fatalf("分流口不该与自己冲突：%+v", issues)
		}
		// 全局节点端口那边同理（排除自己之后才轮得到查别人）
		c2 := base(nil, "", 0)
		c2.Settings.GlobalNodePort = 10830
		if issues := c2.Validate(); len(issues) != 0 {
			t.Fatalf("全局节点端口不该与自己冲突：%+v", issues)
		}
	})

	t.Run("校验是只读的", func(t *testing.T) {
		c := base([]Rule{{Type: "geoip", Value: "CN", Action: "nope", Enabled: true}}, "nope", -5)
		before, err := c.Encode()
		if err != nil {
			t.Fatal(err)
		}
		_ = c.Validate()
		after, err := c.Encode()
		if err != nil {
			t.Fatal(err)
		}
		// 校验读的是原始值：小写归一、负数端口这些都只能在写入路径（normalize）做
		if string(before) != string(after) {
			t.Fatalf("校验不许改配置：\n前：%s\n后：%s", before, after)
		}
	})

	t.Run("normalize 把坏值收拾干净", func(t *testing.T) {
		cfg := Default()
		cfg.Settings.RulePort = -9
		cfg.Settings.Rules = nil
		cfg.Settings.RuleDefaultActionRaw = " DIRECT "
		cfg.normalize()
		if cfg.Settings.RulePort != 0 {
			t.Fatalf("负数端口应当归 0，实际 %d", cfg.Settings.RulePort)
		}
		if cfg.Settings.Rules == nil {
			t.Fatal("规则表应当归一成空切片（而不是 nil）")
		}
		if cfg.Settings.RuleDefaultActionRaw != ActionDirect {
			t.Fatalf("默认动作应当归一到 %q，实际 %q", ActionDirect, cfg.Settings.RuleDefaultActionRaw)
		}
	})
}

// TestLocalListenPortsIncludesRulePort 把"分流端口也在本地监听口清单里"钉死。
//
// 【为什么值得一条】这张清单是端口冲突的唯一判据；漏了分流口，
// "新增节点自动分配到分流口上"就不会被发现（两个监听器抢同一个端口）。
func TestLocalListenPortsIncludesRulePort(t *testing.T) {
	cfg := Default()
	cfg.Front = Front{Type: FrontTypeSocks5, Host: "127.0.0.1", Port: 10808, TimeoutMs: 10000}
	cfg.Nodes = []Node{{ID: "n1", Name: "A", Protocol: ProtocolSOCKS5, ListenPort: 10810, Server: "h", Port: 1}}
	cfg.Settings.GlobalNodePort = 10820
	cfg.Settings.RulePort = 10830

	got := cfg.LocalListenPorts()
	want := map[int]string{
		10810: "节点「A」",
		10808: "全局前置代理",
		10820: "全局节点端口",
		10830: "分流端口",
	}
	if len(got) != len(want) {
		t.Fatalf("端口清单长度不对：期望 %d 项 %v，实际 %d 项 %v", len(want), want, len(got), got)
	}
	for p, owner := range want {
		if got[p] != owner {
			t.Fatalf("端口 %d 的归属应当是 %q，实际 %q（清单 %v）", p, owner, got[p], got)
		}
	}
}

func TestIsSupportedRuleTypeAndLabels(t *testing.T) {
	for _, tp := range []string{RuleTypeDomain, RuleTypeDomainSuffix, RuleTypeDomainKeyword} {
		if !IsSupportedRuleType(tp) {
			t.Fatalf("%q 应当是受支持的规则类型", tp)
		}
		if RuleTypeLabel(tp) == tp || RuleTypeLabel(tp) == "" {
			t.Fatalf("%q 应当有一个中文显示名，实际 %q", tp, RuleTypeLabel(tp))
		}
	}
	if IsSupportedRuleType("geoip") || IsSupportedRuleType("") {
		t.Fatal("地理规则 / 空类型都不该被当成受支持")
	}
}
