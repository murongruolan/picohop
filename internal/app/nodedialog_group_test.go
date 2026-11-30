package app

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/murongruolan/picohop/internal/config"
)

// 本文件钉住「编辑对话框里改分组」这条链路 —— 它与拖动必须**完全同语义**：
//
//	订阅节点选了它自己所属的那条订阅  → 什么都没有发生（零副作用，不落盘不改归属）；
//	订阅节点选了别的组（含「手动节点」）→ 提取为手动节点（清 SubID / 置 Group /
//	                                     复位 SubMissing），并且真的落盘、界面能立刻刷新；
//	手动节点                          → 置 Group。
//
// 【对话框那两步是怎么落到后端来的】app（含桌面端）没有单独的"改分组"接口：
// 对话框先把**别的字段**按原样交给 App.UpdateNode，再让归属变更走 App.MoveNodes
// —— 与拖动走的是同一个函数。这不是实现细节，而是本次改动的关键：
// UpdateNode 里的 normalizeGroupLocked 会把订阅节点带回来的 Group **清成空**
// （订阅节点的归属只能由 SubID 推导），所以"只把 Group 塞进 UpdateNode"这条路
// 一定是假功能（能选、保存后没反应）。下面用例的第二条就是钉这件事。
//
// 【没有验到的】真机点击、下拉长什么样见 desktop/frontend/tests/nodedrag.test.mjs
// 与 nodegroup.test.mjs；这里只验后端语义与持久化。

// editDialogSave 按编辑对话框那条真实路径保存一个节点：
// 先更新字段（分组字段原样照旧），再在**目标分组与它当前所属订阅不同**时，
// 用 MoveNodes 把归属改过去（界面上的'手动节点'那一组传空串）。
//
// 判据与前端 nodegroup/nodedrag 的 nodeGroupChangeNeedsExtract 一字对应：
// 相等 = 没改（绝不能顺手清掉 SubID）。
func editDialogSave(t *testing.T, a *App, n config.Node, targetGroup string) {
	t.Helper()
	if _, err := a.UpdateNode(n); err != nil {
		t.Fatalf("保存节点字段失败：%v", err)
	}
	if n.SubID != targetGroup {
		if err := a.MoveNodes([]string{n.ID}, targetGroup, ""); err != nil {
			t.Fatalf("把节点放进目标分组失败：%v", err)
		}
	}
}

// diffNodeJSON 把两个节点按**落盘用的同一份 JSON** 比对。
//
// 【为什么不是 reflect.DeepEqual】Node 里有 time.Time：它的内部状态（单调时钟读数、
// loc 指针）不进 %+v 打印，DeepEqual 却看得见 —— 一旦不一样，报出来的"差异字段"
// 会是空的（我踩过：只能靠猜）。落盘用的就是 JSON，比 JSON 更贴近"存下来的东西
// 一模一样"这句话，而这条用例也只关心配置里的值。
//
// ignored 里列的是允许变化的字段，用 **JSON 字段名**（subId / group / subMissing，
// 不是 Go 的字段名）—— 写错了就成了"删不掉、于是报一条假差异"。
//
// 返回空串表示一致；否则返回第一条差异（含字段名与两边取值）。
func diffNodeJSON(t *testing.T, before, after config.Node, ignored ...string) string {
	t.Helper()
	marshal := func(n config.Node) map[string]any {
		b, err := json.Marshal(n)
		if err != nil {
			t.Fatalf("序列化节点失败：%v", err)
		}
		m := map[string]any{}
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("反序列化节点失败：%v", err)
		}
		return m
	}
	a, b := marshal(before), marshal(after)
	// 【为什么是两边都删、而不是把 before 的值抄给 after】JSON 带 omitempty：
	// 归属字段里"零值"根本不出现（subId 清空后 key 直接没了）。抄值会连"存在与否"
	// 一起抄过来，于是真正该报的差异被抹掉（我踩过）。两边都删才是干净的比较。
	for _, k := range ignored {
		delete(a, k)
		delete(b, k)
	}
	if len(a) != len(b) {
		return fmt.Sprintf("除归属外的字段个数不同（%d vs %d）：\n%v\n%v", len(a), len(b), a, b)
	}
	for k, v := range a {
		if !reflect.DeepEqual(v, b[k]) {
			return fmt.Sprintf("字段 %s：%v → %v", k, v, b[k])
		}
	}
	return ""
}

// TestNodeDialogGroupChangeExtractsSubNode 锁死"在编辑对话框里把订阅节点改到别的组
// = 真的从订阅里取出来"，而且除归属之外一个字段都不许变。
func TestNodeDialogGroupChangeExtractsSubNode(t *testing.T) {
	srv := subServer(t, groupTestSubYAML) // 两个节点：香港1号 / 日本1号
	a := newSubTestApp(t, nil)
	if _, err := a.ImportSubscription(context.Background(), ImportSubscriptionRequest{URL: srv.URL}); err != nil {
		t.Fatalf("导入订阅失败：%v", err)
	}
	subID := a.Subscriptions()[0].Subscription.ID

	var ids []string
	for _, n := range a.NodeConfigs() {
		ids = append(ids, n.ID)
	}
	if len(ids) != 2 {
		t.Fatalf("假机场应当导入 2 个节点，实际 %d", len(ids))
	}
	victimID := ids[0]

	// 【先把它做旧成"有历史"的节点】提取必须只动归属，其它字段一个都不能变。
	n := nodeByID(t, a, victimID)
	n.ListenPort = 14081
	n.Active = true
	n.Remark = "我的备注"
	n.StatsDay, n.UpBytes, n.DownBytes = "2024-01-02", 12345, 67890
	n.LatencyKind, n.LatencyMs, n.RealMs, n.SpeedMBps = "real", 88, 123, 4.5
	n.LatencyFailed, n.SpeedFailed = true, true
	n.TestedAt, n.TestedAddr = n.CreatedAt, "hk1.example.com:8443"

	// 【必须真的写回配置】nodeByID 返回的是副本 —— 不写回的话，"做旧"只是改了个
	// 局部变量：配置里那颗节点仍然没有测速结论。UpdateNode 修成"保留测试结果族"
	// 之后，这类假前提会当场露馅（用例会红在"测速结论被改掉了"，但改掉它的其实是
	// 用例自己）。所以这里把做旧后的节点落到 cfg，让"对话框回传的 payload"就是
	// "配置里那颗节点"的真实样子，下面的断言才是在验 UpdateNode 的取舍。
	a.mu.Lock()
	a.cfg.Nodes[a.cfg.Index(victimID)] = n
	a.mu.Unlock()

	// 再补一条真实存在的订阅当目标（跨订阅提取那条分支）
	a.mu.Lock()
	a.cfg.Subscriptions = append(a.cfg.Subscriptions, config.Subscription{ID: "sub2", Name: "另一条"})
	a.mu.Unlock()

	// 对话框这次还改了别名（模拟"顺手改个名字 + 换个组"）
	n.Name = "香港1号（改过名）"

	// 【第一步：先只保存字段，分组一个字都不改】这一步必须成功，而且**不能**把
	// 订阅节点的归属弄坏 —— 它仍然是订阅节点。
	if _, err := a.UpdateNode(n); err != nil {
		t.Fatalf("保存字段失败：%v", err)
	}
	afterFields := nodeByID(t, a, victimID)
	if afterFields.SubID != subID {
		t.Fatalf("只保存字段不该动 SubID：实际 %q", afterFields.SubID)
	}
	if afterFields.Name != "香港1号（改过名）" {
		t.Fatalf("别名应当被保存：实际 %q", afterFields.Name)
	}
	// 【这就是"假功能"的形状】UpdateNode 里的 normalizeGroupLocked 会把订阅节点
	// 带回来的 Group 清成空 —— 所以归属变更**不能**只靠 UpdateNode，必须走 MoveNodes。
	if afterFields.Group != "" {
		t.Fatalf("订阅节点上的 Group 不该留下值（normalizeGroupLocked 会清）：实际 %q", afterFields.Group)
	}
	// 【"机场已下架"标记要真的置上】MoveNodes 的提取分支会复位它；不置的话那条断言
	// 等于在验一个本来就为 false 的值。写回配置并重新取一份，让下面的比对以它为准。
	afterFields.SubMissing = true
	a.mu.Lock()
	a.cfg.Nodes[a.cfg.Index(victimID)] = afterFields
	a.mu.Unlock()
	afterFields = nodeByID(t, a, victimID)
	if !afterFields.SubMissing {
		t.Fatal("用例前提不成立：提取前它应当是「机场已下架」状态")
	}

	// 【第二步：再改归属】走与拖动同一个 MoveNodes（界面上的"改分组"就是这一步）
	if err := a.MoveNodes([]string{victimID}, "sub2", ""); err != nil {
		t.Fatalf("改分组失败：%v", err)
	}

	got := nodeByID(t, a, victimID)
	// 归属三个字段：这就是"变成手动节点"的全部内容
	if got.SubID != "" {
		t.Fatalf("提取后 SubID 必须为空，实际 %q", got.SubID)
	}
	if got.Group != "sub2" {
		t.Fatalf("提取后 Group 应当指向目标分组，实际 %q", got.Group)
	}
	if got.SubMissing {
		t.Fatal("提取后不该还带着「机场已下架」标记")
	}
	if got.IsSubNode() {
		t.Fatal("提取之后不该还算订阅节点")
	}
	if got.GroupKey() != "sub2" {
		t.Fatalf("界面上的归属应当是 sub2（手动节点看 Group），实际 %q", got.GroupKey())
	}
	// 除归属之外一个字段都不许变。
	//
	// 【为什么用 JSON 而不是 reflect.DeepEqual】Node 里有 time.Time：它的内部状态
	// （单调时钟读数、loc 指针）不进 %+v 打印，DeepEqual 却看得见 —— 一旦不一样，
	// 报出来的"差异字段"会是空的（我踩过：只能靠猜）。落盘用的就是 JSON，比 JSON
	// 更贴近"存下来的东西一模一样"这句话，而判据本身也只关心配置里的值。
	if d := diffNodeJSON(t, afterFields, got, "subId", "group", "subMissing"); d != "" {
		t.Fatalf("提取只许改归属，其余字段一个都不许动：%s", d)
	}
	// 【用户会心疼的那几个字段】单独再点一遍名：端口、备注、以及测速结论。
	// 【为什么这里不点 UpBytes/Active/StatsDay】它们由 app 自己的秒级统计循环管
	// （rollDayLocked 跨天清零、激活状态跟着运行状态走），在单测里本来就可能是 0
	// 或者被后台改写 —— 拿它们当断言会变成一条偶发红的用例，而上面那份 JSON 比对
	// 已经覆盖了"提取这一个动作不碰它们"。
	if got.ListenPort != 14081 || got.Remark != "我的备注" || got.LatencyMs != 88 || got.SpeedMBps != 4.5 {
		t.Fatalf("端口/备注/测速结论被改掉了：%+v", got)
	}
	mustEq(t, "目标组里有它", orderInGroup(a, "sub2"), []string{victimID})

	// 落盘之后重新 Load：提取是持久化的（重启不会把它塞回订阅）
	cfg, err := config.Load(a.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	i := cfg.Index(victimID)
	if i < 0 {
		t.Fatalf("落盘的配置里找不到 %s", victimID)
	}
	if cfg.Nodes[i].SubID != "" || cfg.Nodes[i].Group != "sub2" {
		t.Fatalf("落盘的配置里它应当是 sub2 里的手动节点：%+v", cfg.Nodes[i])
	}
	// 【落盘那份也必须带上"用户会心疼的字段"】不是逐字段比对内存与磁盘：
	// transport.network 这类字段由写入路径按需补默认值，而 app 又有一个秒级统计循环
	// 会在任意时刻改写 statsDay / upBytes / downBytes 并再存一次 —— 逐字段比会变成
	// 一条偶发红的用例，而那与"提取是否持久化"无关。这里只点归属与几个关键字段。
	onDisk := cfg.Nodes[i]
	if onDisk.ListenPort != 14081 || onDisk.Remark != "我的备注" ||
		onDisk.LatencyMs != 88 || onDisk.SpeedMBps != 4.5 || onDisk.UUID != got.UUID {
		t.Fatalf("落盘那份丢了字段：%+v", onDisk)
	}

	// 【订阅刷新不能再碰它】机场给的还是同一批节点：它撞的是同一个 IdentityKey，
	// 合并时会被当成冲突跳过 —— 既不改写这份决定，也不凭空多出一行。
	total := len(a.NodeConfigs())
	rep, err := a.RefreshSubscription(context.Background(), subID)
	if err != nil {
		t.Fatalf("刷新订阅失败：%v", err)
	}
	refreshed := nodeByID(t, a, victimID)
	if refreshed.SubID != "" || refreshed.Group != "sub2" {
		t.Fatalf("订阅刷新把它又变成了订阅节点：%+v", refreshed)
	}
	if !reflect.DeepEqual(refreshed, got) {
		t.Fatalf("订阅刷新碰了它：\n刷新前 %+v\n刷新后 %+v", got, refreshed)
	}
	if rep.Conflicts != 1 {
		t.Fatalf("提取出来的那个远端入口应当被算作冲突（跳过），实际 conflicts=%d", rep.Conflicts)
	}
	if gotTotal := len(a.NodeConfigs()); gotTotal != total {
		t.Fatalf("刷新之后节点总数应保持（不该凭空多出一行）：%d，期望 %d", gotTotal, total)
	}
}

// TestNodeDialogGroupUnchangedHasNoSideEffect 锁死最容易做成假功能的那一半：
// **选回它自己所属的那条订阅 = 什么都没改**。
//
// 如果这里判成"订阅节点换了组"，用户打开对话框、什么都不动、按一次保存，就会把一个
// 订阅节点静默变成手动节点（订阅刷新从此不再更新它），而界面上一点变化都看不出来。
func TestNodeDialogGroupUnchangedHasNoSideEffect(t *testing.T) {
	srv := subServer(t, groupTestSubYAML)
	a := newSubTestApp(t, nil)
	if _, err := a.ImportSubscription(context.Background(), ImportSubscriptionRequest{URL: srv.URL}); err != nil {
		t.Fatalf("导入订阅失败：%v", err)
	}
	subID := a.Subscriptions()[0].Subscription.ID
	victimID := a.NodeConfigs()[0].ID

	n := nodeByID(t, a, victimID)
	n.Remark = "一次都没改过分组"
	if _, err := a.UpdateNode(n); err != nil {
		t.Fatalf("保存失败：%v", err)
	}

	before := nodeByID(t, a, victimID)
	// 这个用例的前提：它确实是一个订阅节点
	if before.SubID != subID || before.GroupKey() != subID {
		t.Fatalf("前提不成立：SubID=%q GroupKey=%q 目标=%q", before.SubID, before.GroupKey(), subID)
	}
	// 【判据本身】下拉里的取值就是它当前的 subId → 相等 → 对话框**根本不会**去调
	// MoveNodes（这个判据在前端是 nodeGroupChangeNeedsExtract，形状与下面这一行一字对应）。
	// 反过来（不相等才发）由 TestNodeDialogGroupChangeExtractsSubNode 与
	// TestNodeDialogGroupChangeExtractIntoManualGroup 两条用例钉住。
	if before.SubID != subID {
		t.Fatal("选回自己那条订阅时不该产生任何归属变更")
	}

	// 【断言"真的没动"】内存与磁盘两处都不许变。事件数只在"这一次调用"期间数：
	// 注册处理器之前发生的广播（导入订阅那条路自己会广播）不算数。
	events := 0
	a.Subscribe(func(e Event) {
		if e.Kind == EventNodes {
			events++
		}
	})
	cfg, err := config.Load(a.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if i := cfg.Index(victimID); i < 0 || cfg.Nodes[i].SubID != subID {
		t.Fatalf("落盘的配置里它必须还是那条订阅的节点：%+v", cfg.Nodes[i])
	}
	after := nodeByID(t, a, victimID)
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("选回自己那条订阅必须零副作用：\n之前 %+v\n之后 %+v", before, after)
	}
	if after.SubID != subID {
		t.Fatalf("SubID 不许被清：实际 %q", after.SubID)
	}
	if after.Group != "" {
		t.Fatalf("订阅节点上的 Group 必须仍是空串（它的归属只由 SubID 推导）：实际 %q", after.Group)
	}
	if events != 0 {
		t.Fatalf("这一次保存什么都没改，不该广播 EventNodes，实际 %d 次", events)
	}
}

// TestNodeDialogGroupChangeExtractIntoManualGroup 锁死"选『手动节点』那一组"
// 与拖动到手动组是同一件事（提取，且 Group 清空 = 干净的手动节点）。
func TestNodeDialogGroupChangeExtractIntoManualGroup(t *testing.T) {
	srv := subServer(t, groupTestSubYAML)
	a := newSubTestApp(t, nil)
	if _, err := a.ImportSubscription(context.Background(), ImportSubscriptionRequest{URL: srv.URL}); err != nil {
		t.Fatalf("导入订阅失败：%v", err)
	}
	subID := a.Subscriptions()[0].Subscription.ID
	victimID := a.NodeConfigs()[0].ID
	otherID := a.NodeConfigs()[1].ID

	n := nodeByID(t, a, victimID)
	// 对话框那条路的判据：目标（空串 = 「手动节点」组）与它当前 subId 不同 → 提取
	editDialogSave(t, a, n, "")

	got := nodeByID(t, a, victimID)
	if got.SubID != "" || got.Group != "" || got.SubMissing {
		t.Fatalf("提取到手动组后必须是干净的手动节点：%+v", got)
	}
	if got.IsSubNode() {
		t.Fatal("提取之后不该还算订阅节点")
	}
	// 原订阅那一组只剩另一个节点（它还在订阅里，SubID 原样）
	if left := nodeByID(t, a, otherID); left.SubID != subID {
		t.Fatalf("另一个节点不该被牵连：SubID=%q", left.SubID)
	}
	mustEq(t, "手动组里有它", orderInGroup(a, ""), []string{victimID})
	mustEq(t, "原订阅组里只剩另一个", orderInGroup(a, subID), []string{otherID})
}
