package app

import (
	"context"
	"testing"

	"github.com/murongruolan/picohop/internal/config"
)

// 本文件钉住「手动添加的节点可以放进某个分组」这条链路的几个关键事实：
//
//  1. 归属是**存下来的字段**（Node.Group），能落盘、能读回；
//  2. 它是"显示归属"而不是"订阅归属" —— 被放进订阅分组的手动节点，
//     SubID 仍为空（所以订阅刷新不会用远端字段去写它），Group 仍指向那个分组；
//  3. 订阅节点这一端是只读的：归属由 SubID 推导，写入路径一律拒绝/清空；
//  4. 非法分组不 panic、不静默丢：写入路径清回手动组并记一条日志。

// 假机场 YAML：只有两个节点，用来验证"刷新订阅不会动手动节点"。
const groupTestSubYAML = `
proxies:
  - name: "🇭🇰香港1号"
    type: vless
    server: hk1.example.com
    port: 8443
    uuid: 11111111-2222-3333-4444-555555555555
  - name: "🇯🇵日本1号"
    type: vless
    server: jp1.example.com
    port: 8443
    uuid: 22222222-3333-4444-5555-666666666666
`

// nodeByID 是测试里"找不到就立刻失败"的取值助手。
func nodeByID(t *testing.T, a *App, id string) config.Node {
	t.Helper()
	n, ok := a.GetNode(id)
	if !ok {
		t.Fatalf("节点 %s 不存在", id)
	}
	return n
}

// TestManualNodeGroupPersistsAndSurvivesSubRefresh 锁死整条链路：
// 手动节点设了分组 → 落盘读回一致 → 订阅刷新之后归属还在。
//
// 【为什么"刷新之后还在"是最关键的一条】分组归属一旦也被推导（比如共用 SubID），
// 订阅刷新就会顺手把它改写掉 —— 那种"今天放好了、明天自己回去了"的行为无法解释。
// 所以这里必须真的跑一次 RefreshSubscription（走 mergeSubNodes），而不是只看字段。
func TestManualNodeGroupPersistsAndSurvivesSubRefresh(t *testing.T) {
	srv := subServer(t, groupTestSubYAML)
	a := newSubTestApp(t, nil)

	rep, err := a.ImportSubscription(context.Background(), ImportSubscriptionRequest{URL: srv.URL})
	if err != nil {
		t.Fatalf("导入订阅失败：%v", err)
	}
	if rep.Added != 2 {
		t.Fatalf("导入 %d 个节点，期望 2", rep.Added)
	}
	subID := a.Subscriptions()[0].Subscription.ID

	// 新增一个手动节点，并直接放进订阅分组
	added, err := a.AddNode(config.Node{
		Name:     "手工节点",
		Protocol: config.ProtocolSOCKS5,
		Server:   "manual.example.com",
		Port:     1080,
		Group:    subID,
	})
	if err != nil {
		t.Fatalf("新增节点失败：%v", err)
	}
	if added.Group != subID {
		t.Fatalf("新增时设置的分组没保住：%q，期望 %q", added.Group, subID)
	}

	// 落盘 → 从磁盘重新读一遍：归属必须是持久化字段
	cfg, err := config.Load(a.cfgPath)
	if err != nil {
		t.Fatalf("读回配置失败：%v", err)
	}
	diskIdx := cfg.Index(added.ID)
	if diskIdx < 0 {
		t.Fatal("落盘的配置里找不到刚新增的节点")
	}
	if got := cfg.Nodes[diskIdx].Group; got != subID {
		t.Fatalf("落盘的分组字段是 %q，期望 %q", got, subID)
	}
	// 落盘时它仍然是**手动节点**：SubID 为空
	if cfg.Nodes[diskIdx].SubID != "" {
		t.Fatalf("手动节点的 SubID 不该被填上：%+v", cfg.Nodes[diskIdx])
	}

	// 订阅刷新（机场给的还是同一批节点）：手动节点的归属必须原样留着
	if _, err := a.RefreshSubscription(context.Background(), subID); err != nil {
		t.Fatalf("刷新订阅失败：%v", err)
	}
	after := nodeByID(t, a, added.ID)
	if after.Group != subID {
		t.Fatalf("订阅刷新把手动节点的分组抹掉了：%q，期望 %q", after.Group, subID)
	}
	if after.SubID != "" {
		t.Fatalf("订阅刷新把手动节点变成了订阅节点：SubID=%q", after.SubID)
	}
	if !after.IsSubNode() && after.GroupKey() != subID {
		t.Fatalf("刷新后 GroupKey 应为 %q，实际 %q", subID, after.GroupKey())
	}

	// 界面拿到的视图也必须带上分组（前端按 groupKey 归堆，不再自己推导）
	var view *NodeView
	for _, v := range a.Nodes() {
		if v.ID == added.ID {
			vv := v
			view = &vv
		}
	}
	if view == nil {
		t.Fatal("节点视图里找不到刚新增的节点")
	}
	if view.GroupKey != subID || view.SubID != "" {
		t.Fatalf("视图的分组字段不对：groupKey=%q subId=%q", view.GroupKey, view.SubID)
	}
	if view.GroupName == "" {
		t.Fatal("视图应当带上分组名（界面组头用它）")
	}
}

// TestUpdateNodeCanMoveGroup 锁死"编辑时也能改分组"，以及"改成不存在的分组会被
// 放回手动组、而不是留下一个悬空 ID"（不 panic、不静默丢：日志里会说明原因）。
func TestUpdateNodeCanMoveGroup(t *testing.T) {
	srv := subServer(t, groupTestSubYAML)
	a := newSubTestApp(t, nil)
	if _, err := a.ImportSubscription(context.Background(), ImportSubscriptionRequest{URL: srv.URL}); err != nil {
		t.Fatalf("导入订阅失败：%v", err)
	}
	subID := a.Subscriptions()[0].Subscription.ID

	added, err := a.AddNode(config.Node{
		Name: "随手加的", Protocol: config.ProtocolSOCKS5, Server: "m.example.com", Port: 1080,
	})
	if err != nil {
		t.Fatalf("新增失败：%v", err)
	}
	if added.Group != "" {
		t.Fatalf("不指定分组时应当落在手动组，实际 %q", added.Group)
	}

	// 编辑：改名 + 换分组，两者要一起生效
	moved := added
	moved.Name = "改过名的"
	moved.Group = subID
	out, err := a.UpdateNode(moved)
	if err != nil {
		t.Fatalf("更新失败：%v", err)
	}
	if out.Group != subID || nodeByID(t, a, added.ID).Group != subID {
		t.Fatalf("更新后分组应为 %q，实际 %q", subID, out.Group)
	}

	// 编辑：指向一个不存在的分组 → 清回手动组（不报错、不留下悬空 ID）
	bad := out
	bad.Group = "not-a-real-sub"
	out2, err := a.UpdateNode(bad)
	if err != nil {
		t.Fatalf("分组不存在时不该把整次更新拒掉：%v", err)
	}
	if out2.Group != "" {
		t.Fatalf("不存在的分组应当被清成手动组，实际 %q", out2.Group)
	}
	if got := nodeByID(t, a, added.ID).Group; got != "" {
		t.Fatalf("落盘的分组应当为空，实际 %q", got)
	}
}

// TestAddNodeRejectsUnknownGroup 锁死新增路径对非法分组的处理。
func TestAddNodeRejectsUnknownGroup(t *testing.T) {
	a := newSubTestApp(t, nil)
	added, err := a.AddNode(config.Node{
		Name: "坏分组", Protocol: config.ProtocolSOCKS5, Server: "m.example.com", Port: 1080,
		Group: "sub-does-not-exist",
	})
	if err != nil {
		t.Fatalf("新增失败：%v", err)
	}
	if added.Group != "" {
		t.Fatalf("不存在的分组应当被清成空（手动组），实际 %q", added.Group)
	}
	// 配置里也不能留下那个悬空 ID
	cfg, err := config.Load(a.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if i := cfg.Index(added.ID); i >= 0 && cfg.Nodes[i].Group != "" {
		t.Fatalf("落盘的分组应当为空，实际 %q", cfg.Nodes[i].Group)
	}
	// 而校验（读路径）此时也不该报分组问题 —— 因为写入路径已经收拾干净了
	for _, iss := range a.Validate() {
		if iss.Field == "group" {
			t.Fatalf("写入路径收拾过之后校验不该再报分组问题：%+v", iss)
		}
	}
}

// TestSubNodeGroupFollowsSubscription 锁死"订阅节点的归属只由 SubID 决定"。
//
// 写入路径既不接受给订阅节点设分组，落盘里也不会留下那个字段 —— 否则下次
// 订阅刷新会把它覆盖回去，界面分组就会自己跳回原处。
func TestSubNodeGroupFollowsSubscription(t *testing.T) {
	srv := subServer(t, groupTestSubYAML)
	a := newSubTestApp(t, nil)
	if _, err := a.ImportSubscription(context.Background(), ImportSubscriptionRequest{URL: srv.URL}); err != nil {
		t.Fatalf("导入订阅失败：%v", err)
	}
	subID := a.Subscriptions()[0].Subscription.ID

	var subNode config.Node
	for _, n := range a.NodeConfigs() {
		if n.SubID == subID {
			subNode = n
			break
		}
	}
	if subNode.ID == "" {
		t.Fatal("订阅里没有节点")
	}
	if subNode.GroupKey() != subID {
		t.Fatalf("订阅节点的 GroupKey 应为订阅 ID %q，实际 %q", subID, subNode.GroupKey())
	}

	// 给它塞一个分组（模拟界面/外部调用送来的脏数据）→ 更新后应当被清空。
	// 这里塞的就是它自己那条订阅的 ID，属于"最像合法"的一种脏值。
	dirty := subNode
	dirty.Group = subID

	out, err := a.UpdateNode(dirty)
	if err != nil {
		t.Fatalf("更新订阅节点不该直接失败：%v", err)
	}
	if out.Group != "" {
		t.Fatalf("订阅节点不该带手动分组字段，实际 %q", out.Group)
	}
	if out.GroupKey() != subID {
		t.Fatalf("订阅节点的显示分组仍应是订阅自己：%q", out.GroupKey())
	}
}

// TestNodeHasGroup 钉住"要不要校验分组"这条判据本身。
//
// 它只有一处实现（config.Node.HasGroup），写入路径与校验路径共用：
// 订阅节点上的 Group 是脏数据（归属由 SubID 推导），不能被当成"用户设过的分组"，
// 否则校验会报一个用户根本无从处理的假问题。
func TestNodeHasGroup(t *testing.T) {
	cases := []struct {
		name string
		node config.Node
		want bool
	}{
		{"手动节点没分组", config.Node{ID: "n1", Group: ""}, false},
		{"手动节点有分组", config.Node{ID: "n1", Group: "sub1"}, true},
		{"手动节点只有空白", config.Node{ID: "n1", Group: "   "}, false},
		{"订阅节点带残留分组", config.Node{ID: "n2", SubID: "sub1", Group: "sub2"}, false},
		{"订阅节点没分组", config.Node{ID: "n2", SubID: "sub1"}, false},
	}
	for _, c := range cases {
		if got := c.node.HasGroup(); got != c.want {
			t.Errorf("%s：HasGroup() = %v，期望 %v", c.name, got, c.want)
		}
	}
}

// TestGroupValidationReportsDanglingGroup 钉住读路径的校验：配置被手工改成
// 一个不存在的分组时，要报出来（而不是静默当作手动组）。
func TestGroupValidationReportsDanglingGroup(t *testing.T) {
	cfg := config.Default()
	cfg.Nodes = []config.Node{{
		ID: "n1", Name: "手工", Protocol: config.ProtocolSOCKS5,
		ListenPort: 10810, Server: "m.example.com", Port: 1080,
		Group: "gone-sub",
	}}
	var found bool
	for _, iss := range cfg.Validate() {
		if iss.Field == "group" {
			found = true
		}
	}
	if !found {
		t.Fatal("悬空的分组应当在校验里报出来")
	}
	// 订阅节点上残留的 Group 不报（它的归属由 SubID 推导，报了只是噪音）
	cfg2 := config.Default()
	cfg2.Subscriptions = []config.Subscription{{ID: "sub1", Name: "机场一"}}
	cfg2.Nodes = []config.Node{{
		ID: "n2", Name: "订阅来的", Protocol: config.ProtocolSOCKS5,
		ListenPort: 10811, Server: "m.example.com", Port: 1080,
		SubID: "sub1", Group: "gone-sub",
	}}
	for _, iss := range cfg2.Validate() {
		if iss.Field == "group" {
			t.Fatalf("订阅节点的 Group 不该被当成配置问题：%+v", iss)
		}
	}
}

// TestDeleteSubscriptionClearsManualGroup 锁死"删掉订阅时，被放进它的手动节点
// 要放回手动组"—— 否则那些节点会挂在一个已经不存在的分组 ID 上。
func TestDeleteSubscriptionClearsManualGroup(t *testing.T) {
	srv := subServer(t, groupTestSubYAML)
	a := newSubTestApp(t, nil)
	if _, err := a.ImportSubscription(context.Background(), ImportSubscriptionRequest{URL: srv.URL}); err != nil {
		t.Fatalf("导入订阅失败：%v", err)
	}
	subID := a.Subscriptions()[0].Subscription.ID

	added, err := a.AddNode(config.Node{
		Name: "手工节点", Protocol: config.ProtocolSOCKS5, Server: "m.example.com", Port: 1080, Group: subID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteSubscription(subID, false); err != nil {
		t.Fatalf("删除订阅失败：%v", err)
	}
	after := nodeByID(t, a, added.ID)
	if after.Group != "" {
		t.Fatalf("订阅被删之后应当放回手动组，实际 %q", after.Group)
	}
	if after.GroupKey() != "" {
		t.Fatalf("GroupKey 应当为空（手动组），实际 %q", after.GroupKey())
	}
}
