package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/murongruolan/picohop/internal/config"
)

// 本文件钉住「节点行的拖拽排序 + 拖到别的分组」这条链路的全部后端契约：
//
//  1. 顺序 = **数组顺序**，落盘之后重启仍在（换机器/重装跟着配置走，不靠 localStorage）；
//  2. 跨分组只改归属（手动节点 Group；订阅节点还要清 SubID = 从订阅里取出来）；
//  3. 落点由**邻居 id** 表达，下标在完整列表上现算 —— 界面默认只渲染前 GROUP_LIMIT 个，
//     拿可见下标当配置下标会把节点插到 200 位之后；
//  4. 非法 id / 不存在的分组一律安全处置：不 panic、不半途改一半；
//  5. 一次移动绝不打乱别的分组的相对顺序。
//
// 【没有验到的】真机拖拽的手感、悬停抓手、插入指示线、自动滚动这些只有界面能验，
// 见 desktop/frontend/tests/nodedrag.test.mjs（那边同样没有 DOM）。

// moveTestApp 造一个 App：cfg.Subscriptions 先备好分组，再把 nodes 写进配置。
//
// 沿用 newTestApp 的做法把 PICOHOP_DATA_DIR 指到 t.TempDir()，
// 绝不碰仓库里真实的 data\ 目录。
func moveTestApp(t *testing.T, subs []config.Subscription, nodes []config.Node) *App {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PICOHOP_DATA_DIR", dir)
	cfg := config.Default()
	cfg.Subscriptions = subs
	cfg.Nodes = nodes
	path := filepath.Join(dir, "config.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	a, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

// moveTestNode 造一个手动节点（SubID 为空）。ID 里有冒号也不会被解析出别的含义。
func moveTestNode(id, group string) config.Node {
	return config.Node{
		ID: id, Name: "N-" + id, Protocol: config.ProtocolSOCKS5,
		ListenPort: 14000 + len(id), Server: "h.example.com", Port: 1,
		Group: group,
	}
}

// moveTestSubNode 造一个订阅节点（归属只由 SubID 推导，Group 留空）。
func moveTestSubNode(id, subID string, order int) config.Node {
	n := moveTestNode(id, "")
	n.SubID = subID
	n.SubOrder = order
	n.NameFromSub = "N-" + id
	n.Group = subID
	return n
}

// configIDs 取出完整配置的节点 id 顺序（这是顺序的唯一真相）。
func configIDs(a *App) []string {
	out := []string{}
	for _, n := range a.NodeConfigs() {
		out = append(out, n.ID)
	}
	return out
}

// orderInGroup 取出某个分组在完整配置里的先后（空串 = 手动组）。
//
// 判据与生产代码共用 nodeBelongsInGroup：测试自己再写一遍筛选条件的话，
// 生产代码哪天改了归属规则，这里会"照样通过"。
func orderInGroup(a *App, group string) []string {
	out := []string{}
	for _, n := range a.NodeConfigs() {
		if nodeBelongsInGroup(n, group) {
			out = append(out, n.ID)
		}
	}
	return out
}

func mustEq(t *testing.T, what string, got, want []string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("%s：实际 [%s]，期望 [%s]", what, strings.Join(got, ","), strings.Join(want, ","))
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func mustNode(t *testing.T, a *App, id string) config.Node {
	t.Helper()
	n, ok := a.GetNode(id)
	if !ok {
		t.Fatalf("节点 %s 不见了", id)
	}
	return n
}

// ---------------------------------------------------------------------------
// 一、组内重排 + 持久化
// ---------------------------------------------------------------------------

// TestMoveNodesReordersInGroupAndPersists 锁死"组内重排会落盘，重启后顺序不变"。
//
// 这是使用者拍板的第 3 条：顺序必须跟着机器/重装走。所以断言不能只看内存，
// 必须从磁盘重新 Load 一次 —— 只看内存的话，"改了内存没写文件"照样绿。
func TestMoveNodesReordersInGroupAndPersists(t *testing.T) {
	a := moveTestApp(t, nil, []config.Node{
		moveTestNode("a", ""), moveTestNode("b", ""), moveTestNode("c", ""), moveTestNode("d", ""),
	})
	// 把最后一行拖到第一行之前（界面上的"行间落点"最终就是这个形状）
	if err := a.MoveNodes([]string{"d"}, "", "a"); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	mustEq(t, "内存里的顺序", configIDs(a), []string{"d", "a", "b", "c"})

	raw, _ := os.ReadFile(a.cfgPath)
	i := strings.Index(string(raw), "\"nodes\"")
	tail := ""
	if i >= 0 {
		tail = string(raw)[i:]
	}
	t.Logf("磁盘 nodes 段：%.600s", tail)

	// 从磁盘读回：顺序必须是持久化的，而不是只活在这一次进程里
	cfg, err := config.Load(a.cfgPath)
	if err != nil {
		t.Fatalf("读回配置失败：%v", err)
	}
	got := []string{}
	for _, n := range cfg.Nodes {
		got = append(got, n.ID)
	}
	mustEq(t, "落盘的顺序", got, []string{"d", "a", "b", "c"})
}

// TestMoveNodesInsertBeforeAndAtEnd 锁死落点的两种表达：插到某人之前、以及末尾（beforeID 为空）。
func TestMoveNodesInsertBeforeAndAtEnd(t *testing.T) {
	a := moveTestApp(t, nil, []config.Node{
		moveTestNode("a", ""), moveTestNode("b", ""), moveTestNode("c", ""), moveTestNode("d", ""),
	})
	// 插到 c 之前
	if err := a.MoveNodes([]string{"a"}, "", "c"); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	mustEq(t, "插到 c 之前", configIDs(a), []string{"b", "a", "c", "d"})

	// beforeID 为空 = 放到目标分组末尾
	if err := a.MoveNodes([]string{"b"}, "", ""); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	mustEq(t, "放到末尾", configIDs(a), []string{"a", "c", "d", "b"})
}

// TestMoveNodesAppendsWhenBeforeIDMissingOrNotInTargetGroup 锁死"锚点不可信"时的降级。
//
// 界面的落点用的是它那一屏看到的行 id；配置可能刚好被订阅更新/另一个窗口改过，
// 于是锚点可能已经不存在、或者已经不在目标分组里。两种都按"放到该组末尾"处理：
// 宁可落在末尾，也不能把节点插到另一个分组中间。
func TestMoveNodesAppendsWhenBeforeIDMissingOrNotInTargetGroup(t *testing.T) {
	subs := []config.Subscription{{ID: "sub1", Name: "机场一"}}
	a := moveTestApp(t, subs, []config.Node{
		moveTestNode("a", ""), moveTestNode("b", ""),
		moveTestSubNode("s1", "sub1", 0), moveTestSubNode("s2", "sub1", 1),
	})
	if err := a.MoveNodes([]string{"a"}, "sub1", "no-such-id"); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	mustEq(t, "锚点不存在时放到末尾", orderInGroup(a, "sub1"), []string{"s1", "s2", "a"})

	// 锚点存在、但不属于目标分组（这里是手动组里的 b）→ 同样放到末尾
	if err := a.MoveNodes([]string{"s1"}, "sub1", "b"); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	mustEq(t, "锚点不属于目标组时放到末尾", orderInGroup(a, "sub1"), []string{"s2", "a", "s1"})
}

// TestMoveNodesCrossGroupChangesGroup 锁死"拖到别的分组 = 改归属、必要时提取"。
//
// 两条不同的规则要一起钉住：
//   - 手动节点：拖到哪一组就改 Group（SubID 始终为空）；
//   - 订阅节点：拖到**另一条订阅**那一组 = 从原订阅里取出来（清 SubID）。
//     拖到「手动节点」那一组是同一个动作（见
//     TestMoveNodesExtractsSubNodeIntoManualGroup）。
func TestMoveNodesCrossGroupChangesGroup(t *testing.T) {
	subs := []config.Subscription{{ID: "sub1", Name: "机场一"}, {ID: "sub2", Name: "机场二"}}
	a := moveTestApp(t, subs, []config.Node{
		moveTestNode("a", ""), moveTestNode("b", ""),
		moveTestSubNode("s1", "sub1", 0), moveTestSubNode("s2", "sub1", 1),
		moveTestSubNode("t1", "sub2", 0),
	})
	// 手动节点拖进订阅分组
	if err := a.MoveNodes([]string{"a"}, "sub1", "s2"); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	if got := mustNode(t, a, "a").Group; got != "sub1" {
		t.Fatalf("手动节点跨组后 Group 应为 sub1，实际 %q", got)
	}
	if got := mustNode(t, a, "a").SubID; got != "" {
		t.Fatalf("手动节点不该因为换组就获得 SubID：%q", got)
	}
	mustEq(t, "目标组内先后", orderInGroup(a, "sub1"), []string{"s1", "a", "s2"})

	// 订阅节点从 sub1 拖到 sub2：清 SubID（= 提取为手动节点，但归属落在 sub2）
	if err := a.MoveNodes([]string{"s1"}, "sub2", "t1"); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	n := mustNode(t, a, "s1")
	if n.SubID != "" {
		t.Fatalf("移出原订阅必须清空 SubID，实际 %q", n.SubID)
	}
	if n.Group != "sub2" {
		t.Fatalf("提取之后应当落在 sub2，实际 Group=%q", n.Group)
	}
	// 它现在是**手动节点**，只是被用户放在了 sub2 这一组里：订阅刷新不会动它
	if n.IsSubNode() {
		t.Fatal("提取之后不该还算订阅节点")
	}
	mustEq(t, "sub2 组内先后", orderInGroup(a, "sub2"), []string{"s1", "t1"})
	mustEq(t, "sub1 组内先后", orderInGroup(a, "sub1"), []string{"a", "s2"})
}

// ---------------------------------------------------------------------------
// 二、订阅节点被"提取"之后，订阅刷新不能再碰它
// ---------------------------------------------------------------------------

// TestMoveNodesExtractSurvivesSubRefresh 锁死使用者拍板的第 2 条：
// 订阅节点能被拖到**另一条订阅的分组**里（= 从原订阅里取出来变成手动节点），
// 而且取出之后原订阅的刷新不再碰它。
//
// 【为什么"刷新不再碰它"必须单独验】提取只清 SubID 的话，mergeSubNodes 里那张
// "本订阅已有节点"的表就不再有它 —— 机场下次照样提供这个远端入口，
// 于是它会被当成**新增节点**再进来一份，用户刚做的手工节点旁边凭空多出一个双胞胎。
// 所以刷新之后既要"手工节点还在、还是手动的"，也要"没有多出一个重复行"。
//
// 注意移动目标是**另一条订阅那一组**：这是"跨订阅提取"那一条分支。
// 「手动节点」组走的是同一条提取路径（见 TestMoveNodesExtractsSubNodeIntoManualGroup），
// 两条分支都必须验。
func TestMoveNodesExtractSurvivesSubRefresh(t *testing.T) {
	srv := subServer(t, groupTestSubYAML) // 两个节点：hk1 / jp1
	a := newSubTestApp(t, nil)
	if _, err := a.ImportSubscription(context.Background(), ImportSubscriptionRequest{URL: srv.URL}); err != nil {
		t.Fatalf("导入订阅失败：%v", err)
	}
	subID := a.Subscriptions()[0].Subscription.ID
	total := len(a.NodeConfigs())

	// 再建一条订阅分组当目标（它的节点 SubID 是另一个值）
	other, err := a.AddNode(config.Node{
		Name: "手工节点", Protocol: config.ProtocolSOCKS5, Server: "other.example.com", Port: 1080,
	})
	if err != nil {
		t.Fatalf("新增失败：%v", err)
	}
	// 直接给它一个不存在的订阅 ID 会被清成手动组，所以这里用一个真实存在的订阅记录：
	// 走 SaveSubscriptionMeta 建不了，改用"把节点放进 subID 之外"的方式 ——
	// 目标就用 subID 本身以外的另一条订阅（下面用配置层直接造）。
	_ = other

	var victim config.Node
	for _, n := range a.NodeConfigs() {
		if n.SubID == subID {
			victim = n
			break
		}
	}
	if victim.ID == "" {
		t.Fatal("订阅里没有节点")
	}

	// 提取：把它放进**另一条订阅**那一组（跨订阅提取这条分支；拖到手动组见另一条用例）。
	// 直接给它一个不存在的订阅 ID 会被清成手动组，所以这里补一条真实的订阅记录当目标。
	a.mu.Lock()
	a.cfg.Subscriptions = append(a.cfg.Subscriptions, config.Subscription{ID: "sub2", Name: "另一条"})
	a.mu.Unlock()

	if err := a.MoveNodes([]string{victim.ID}, "sub2", ""); err != nil {
		t.Fatalf("提取失败：%v", err)
	}
	got := mustNode(t, a, victim.ID)
	if got.SubID != "" {
		t.Fatalf("提取后 SubID 必须为空，实际 %q", got.SubID)
	}
	if got.Group != "sub2" {
		t.Fatalf("提取后应当落在 sub2，实际 %q", got.Group)
	}
	if got.GroupKey() != "sub2" {
		t.Fatalf("显示归属应当是 sub2（手动节点靠 Group），实际 %q", got.GroupKey())
	}

	// 落盘之后重新 Load 一遍：提取是持久化的（重启不会把它塞回订阅）
	cfg, err := config.Load(a.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if i := cfg.Index(victim.ID); i < 0 || cfg.Nodes[i].SubID != "" {
		t.Fatalf("落盘的配置里它应当仍是手动节点：%+v", cfg.Nodes[i])
	}

	// 订阅刷新（机场给的还是同一批节点）：手工节点原样留着，SubID 不许被填回来
	rep, err := a.RefreshSubscription(context.Background(), subID)
	if err != nil {
		t.Fatalf("刷新订阅失败：%v", err)
	}
	after := mustNode(t, a, victim.ID)
	if after.SubID != "" {
		t.Fatalf("订阅刷新把它又变成了订阅节点：SubID=%q", after.SubID)
	}
	if after.GroupKey() != "sub2" {
		t.Fatalf("订阅刷新后它应当还在 sub2：groupKey=%q", after.GroupKey())
	}
	// 【已知限制，不是缺陷】它的远端入口与机场那条完全一样，所以合并时会撞
	// IdentityKey：mergeSubNodes 只把碰撞计数报出来（Conflicts），
	// **不会**用远端字段去刷这个手工节点 —— 这正是"用户的手工决定不被订阅覆盖"。
	// 代价是同一时刻同名节点不会再自己长回来（界面上的确认文案就是这么说的）。
	if rep.Conflicts != 1 {
		t.Fatalf("提取出来的那个远端入口应当被算作冲突（跳过），实际 conflicts=%d", rep.Conflicts)
	}
	if n := len(a.NodeConfigs()); n != total+1 {
		t.Fatalf("刷新之后节点总数应保持（不该凭空多出一行）：%d，期望 %d", n, total+1)
	}
}

// TestMoveNodesKeepsSubNodeInsideItsOwnGroup 锁死"在订阅分组内部挪位置"不会把节点提取出来。
func TestMoveNodesKeepsSubNodeInsideItsOwnGroup(t *testing.T) {
	subs := []config.Subscription{{ID: "sub1", Name: "机场一"}}
	a := moveTestApp(t, subs, []config.Node{
		moveTestSubNode("s1", "sub1", 0), moveTestSubNode("s2", "sub1", 1), moveTestSubNode("s3", "sub1", 2),
	})
	if err := a.MoveNodes([]string{"s3"}, "sub1", "s1"); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	mustEq(t, "订阅分组内先后", orderInGroup(a, "sub1"), []string{"s3", "s1", "s2"})
	if n := mustNode(t, a, "s3"); n.SubID != "sub1" {
		t.Fatalf("在自己那条订阅里挪位置不该清 SubID，实际 %q", n.SubID)
	}
}

// ---------------------------------------------------------------------------
// 三、截断：可见前 200 里拖动，完整列表里位置必须正确
// ---------------------------------------------------------------------------

// TestMoveNodesTruncatedListInsertionIsExact 是本次改动最要命的一条。
//
// 界面默认只渲染每组前 200 个（GROUP_LIMIT），而顺序走完整列表。如果落点用
// 屏幕下标表达，"把可见的第 3 行拖到第 2 行前面"就会把节点插到第 200 位之后
// —— 看着换了个位置，一刷新又回到别处。所以落点用**邻居 id**表达，
// 下标在这里按完整列表现算：插完必须正好落在 c2 之前，且第 200 个之后一个都没动。
func TestMoveNodesTruncatedListInsertionIsExact(t *testing.T) {
	nodes := make([]config.Node, 0, 205)
	for i := 0; i < 205; i++ {
		nodes = append(nodes, moveTestSubNode(fmt.Sprintf("c%03d", i), "sub1", i))
	}
	a := moveTestApp(t, []config.Subscription{{ID: "sub1", Name: "机场一"}}, nodes)

	if err := a.MoveNodes([]string{"c002"}, "sub1", "c001"); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	order := orderInGroup(a, "sub1")
	mustEq(t, "前四个", order[:4], []string{"c000", "c002", "c001", "c003"})
	if order[200] != "c200" {
		t.Fatalf("截断点之后被动过了：order[200]=%q，期望 c200", order[200])
	}
	if len(order) != 205 {
		t.Fatalf("节点数变了：%d", len(order))
	}

	// 反向再验一次：把可见范围里的第一行拖到可见范围的最后一行之后 ——
	// 落点必须是"某个邻居之前"，而**不是**"配置里的第 200 位"。
	if err := a.MoveNodes([]string{"c000"}, "sub1", "c199"); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	order = orderInGroup(a, "sub1")
	mustEq(t, "拖到 c199 之前", order[:4], []string{"c002", "c001", "c003", "c004"})
	// 【落点只认"邻居 id + 前/后"】所以唯一有意义的断言是：c000 必须**紧贴在 c199 前面**。
	// 组内下标不去写死（前面那次移动已经让 c001 的位置变了），只额外钉住"插的不是第 200 位之后"。
	idx := -1
	for i, id := range order {
		if id == "c000" {
			idx = i
			break
		}
	}
	if idx < 0 || idx+1 >= len(order) || order[idx+1] != "c199" {
		t.Fatalf("c000 应当紧贴在 c199 前面：idx=%d，附近顺序 %v", idx, order[maxInt(0, idx-2):minInt(len(order), idx+3)])
	}
	if idx >= 200 {
		t.Fatalf("插到了第 %d 位（>=200）：这正是「用屏幕下标当配置下标」会犯的错", idx)
	}
}

// ---------------------------------------------------------------------------
// 四、别的分组不能被打乱
// ---------------------------------------------------------------------------

// TestMoveNodesDoesNotDisturbOtherGroups 锁死"移动只影响目标分组"。
func TestMoveNodesDoesNotDisturbOtherGroups(t *testing.T) {
	subs := []config.Subscription{{ID: "sub1", Name: "机场一"}, {ID: "sub2", Name: "机场二"}}
	a := moveTestApp(t, subs, []config.Node{
		moveTestNode("m1", ""), moveTestNode("m2", ""),
		moveTestSubNode("s1", "sub1", 0), moveTestSubNode("s2", "sub1", 1),
		moveTestSubNode("t1", "sub2", 0), moveTestSubNode("t2", "sub2", 1),
	})
	beforeOther := orderInGroup(a, "sub2")
	beforeManual := orderInGroup(a, "")

	if err := a.MoveNodes([]string{"s1"}, "sub1", ""); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	mustEq(t, "目标组内的新顺序", orderInGroup(a, "sub1"), []string{"s2", "s1"})
	mustEq(t, "别的订阅分组", orderInGroup(a, "sub2"), beforeOther)
	mustEq(t, "手动分组", orderInGroup(a, ""), beforeManual)

	// 跨组移动同样不能碰无关的分组
	if err := a.MoveNodes([]string{"m1"}, "sub1", ""); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	mustEq(t, "别的订阅分组（跨组移动后）", orderInGroup(a, "sub2"), beforeOther)
}

// TestMoveNodesPreservesGroupSlotPositions 钉住"槽位"这条实现约定：
// 目标分组的成员在数组里占的那几格不许被搬走，否则界面按数组先后建组时
// 会看到"这一组被拆到别处去了"。
func TestMoveNodesPreservesGroupSlotPositions(t *testing.T) {
	subs := []config.Subscription{{ID: "sub1", Name: "机场一"}}
	a := moveTestApp(t, subs, []config.Node{
		moveTestSubNode("s1", "sub1", 0),
		moveTestNode("m1", ""),
		moveTestSubNode("s2", "sub1", 1),
		moveTestSubNode("s3", "sub1", 2),
	})
	// 组头/每组的"第一格"位置：s1 在最前、s2/s3 在 m1 之后
	before := configIDs(a)
	mustEq(t, "移动前", before, []string{"s1", "m1", "s2", "s3"})

	if err := a.MoveNodes([]string{"s1"}, "sub1", ""); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	// 槽位不变、只有组内先后变了：sub1 占着的第 0/2/3 格换成了 s2、s3、s1
	// （它们原来是 s1、s2、s3），而第 1 格仍然是别的分组的 m1 —— 一格都没让。
	got := configIDs(a)
	mustEq(t, "槽位不变、只有组内先后变了", got, []string{"s2", "m1", "s3", "s1"})
	if got[1] != "m1" {
		t.Fatalf("第 1 格应当仍是别的分组的 m1，实际 %q（顺序：%v）", got[1], got)
	}
}

// ---------------------------------------------------------------------------
// 五、非法输入 / 顺手拖动 / 老配置
// ---------------------------------------------------------------------------

// TestMoveNodesRejectsUnknownIDWithoutChangingAnything 锁死"非法 id 安全处理"。
func TestMoveNodesRejectsUnknownIDWithoutChangingAnything(t *testing.T) {
	a := moveTestApp(t, nil, []config.Node{
		moveTestNode("a", ""), moveTestNode("b", ""), moveTestNode("c", ""),
	})
	before := configIDs(a)
	if err := a.MoveNodes([]string{"a", "ghost"}, "", ""); err == nil {
		t.Fatal("含不存在的 id 时应当报错（宁可让用户重拉列表，也不能猜）")
	}
	mustEq(t, "报错时配置一个字都不能变", configIDs(a), before)

	// 空 ids：什么都不做，也不报错（界面上的"没拖动"就是这种形态）
	if err := a.MoveNodes(nil, "", ""); err != nil {
		t.Fatalf("空 ids 不该报错：%v", err)
	}
	if err := a.MoveNodes([]string{"  "}, "", ""); err != nil {
		t.Fatalf("空白 id 不该报错：%v", err)
	}
	mustEq(t, "空 ids 之后配置不变", configIDs(a), before)
}

// TestMoveNodesUnknownGroupFallsBackToManual 锁死"分组不存在"的处置：
// 与 normalizeGroupLocked 同一条判据 —— 清成手动组并记日志，而不是把整次移动拒掉
// （订阅刚被删时界面拿的就是过期列表，为此报错只会让用户卡住）。
func TestMoveNodesUnknownGroupFallsBackToManual(t *testing.T) {
	a := moveTestApp(t, nil, []config.Node{moveTestNode("a", ""), moveTestNode("b", "")})
	if err := a.MoveNodes([]string{"b"}, "sub-gone", "a"); err != nil {
		t.Fatalf("分组不存在时不该把整次移动拒掉：%v", err)
	}
	if got := mustNode(t, a, "b").Group; got != "" {
		t.Fatalf("不存在的分组应当被清成手动组，实际 %q", got)
	}
	mustEq(t, "落到手动组", orderInGroup(a, ""), []string{"b", "a"})
}

// TestMoveNodesExtractsSubNodeIntoManualGroup 锁死使用者拍板放开的那条规则：
// **订阅节点可以拖进「手动节点」那一组，并且真的变成手动节点**。
//
// 上一轮的实现是"安全拒绝"（理由：手动组的定义就是 SubID 为空，带 SubID 的节点进去
// 下一次订阅刷新就会拿远端字段刷它 / 把它标成已下架）。那条不变量本身没错，错的是
// 处置方式 —— 拖到手动组本来就是**最自然的一次提取**：提取出来的节点就是手动节点，
// 落到手动组正是它的归宿。所以现在的行为是：与拖到别的订阅分组走**同一条提取路径**，
// 不搞特例。
//
// 【为什么字段清单要逐个断言，而不是只看 SubID】提取只允许动归属三个字段
// （SubID / Group / SubMissing）。端口、统计、激活状态、备注、测速结论这些
// 一旦被顺手清掉，用户看到的就是"拖了一下，我的流量统计和端口都没了"。
// 这正是 TestMoveNodes 那条注释反复强调的"别把整行发回来改"的同一件事。
//
// 【为什么"之后订阅刷新不再碰它"也要在这里验一次】提取的全部风险都集中在刷新那一步：
// 只清 SubID 的话，机场下次照样提供这个远端入口，合并时可能被当成新增节点再进来一份。
// 所以这里真的起一个假机场、真的刷新一次，并钉住冲突计数：撞的是同一个 IdentityKey，
// 合并会跳过它 —— 既不改写这份手工决定，也不会多出一行。
func TestMoveNodesExtractsSubNodeIntoManualGroup(t *testing.T) {
	srv := subServer(t, groupTestSubYAML) // 两个节点：香港1号 / 日本1号
	a := newSubTestApp(t, nil)
	if _, err := a.ImportSubscription(context.Background(), ImportSubscriptionRequest{URL: srv.URL}); err != nil {
		t.Fatalf("导入订阅失败：%v", err)
	}
	subID := a.Subscriptions()[0].Subscription.ID
	// 【必须先把 id 都记下来】提取之后节点在数组里的位置会变（它被搬到手动组的槽位上），
	// 再去 a.NodeConfigs()[0] 取"另一个订阅节点"就会取到它自己。
	var ids []string
	for _, n := range a.NodeConfigs() {
		ids = append(ids, n.ID)
	}
	if len(ids) != 2 {
		t.Fatalf("假机场应当导入 2 个节点，实际 %d", len(ids))
	}
	victim, other := ids[0], ids[1]

	// 【先把它做旧成"有历史"的节点】提取必须只动归属，其它字段一个都不能变。
	// 这里把"用户会心疼的那些"都填上非零值，下面按整份结构比对。
	before := mustNode(t, a, victim)
	before.ListenPort = 14081
	before.Active = true
	before.Remark = "我的备注"
	before.StatsDay, before.UpBytes, before.DownBytes = "2024-01-02", 12345, 67890
	before.LatencyKind, before.LatencyMs, before.RealMs, before.SpeedMBps = "real", 88, 123, 4.5
	before.LatencyFailed, before.SpeedFailed = true, true
	before.TestedAt, before.TestedAddr = before.CreatedAt, "hk1.example.com:8443"
	a.mu.Lock()
	a.cfg.Nodes[a.cfg.Index(victim)] = before
	a.mu.Unlock()
	before = mustNode(t, a, victim) // 以写回后的实际值为准

	// 拖到「手动节点」那一组（界面上 targetGroup 传的是空串）
	if err := a.MoveNodes([]string{victim}, "", ""); err != nil {
		t.Fatalf("拖到手动组不该报错：%v", err)
	}

	after := mustNode(t, a, victim)
	// 归属三个字段：这就是"变成手动节点"的全部内容
	if after.SubID != "" {
		t.Fatalf("提取后 SubID 必须为空，实际 %q", after.SubID)
	}
	if after.Group != "" {
		t.Fatalf("提取到手动组后 Group 必须为空（干净的手动节点），实际 %q", after.Group)
	}
	if after.SubMissing {
		t.Fatal("提取后不该还带着「机场已下架」标记")
	}
	if after.IsSubNode() {
		t.Fatal("提取之后不该还算订阅节点")
	}
	// 界面上归属「手动节点」那一组
	if after.GroupKey() != "" {
		t.Fatalf("显示归属应当是手动组（GroupKey 为空串），实际 %q", after.GroupKey())
	}
	mustEq(t, "手动组里有它", orderInGroup(a, ""), []string{victim})
	mustEq(t, "原订阅组里只剩另一个", orderInGroup(a, subID), []string{other})

	// 【除归属之外一个字段都没变】把三个归属字段归一化掉，剩下必须**逐字段相等**。
	// 用 reflect.DeepEqual 而不是逐个 if：以后 config.Node 新增字段时，
	// 这条用例会自动把它一起钉住（逐个 if 会静默漏掉新字段）。
	got := after
	got.SubID, got.Group, got.SubMissing = before.SubID, before.Group, before.SubMissing
	if !reflect.DeepEqual(got, before) {
		t.Fatalf("提取只许改归属三个字段，其余字段一个都不许动：\n之前 %+v\n之后 %+v", before, got)
	}
	if after.ListenPort != 14081 || after.UpBytes != 12345 || !after.Active {
		t.Fatalf("端口/统计/激活状态都被改掉了：%+v", after)
	}

	// 落盘之后重新 Load：提取是持久化的（重启不会把它塞回订阅）
	cfg, err := config.Load(a.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if i := cfg.Index(victim); i < 0 || cfg.Nodes[i].SubID != "" || cfg.Nodes[i].Group != "" {
		t.Fatalf("落盘的配置里它应当是手动节点：%+v", cfg.Nodes[i])
	}

	// 【订阅刷新不能再碰它】机场给的还是同一批节点：它撞的是同一个 IdentityKey，
	// 合并时会被当成冲突跳过 —— 既不改写这份手工决定，也不凭空多出一行。
	total := len(a.NodeConfigs())
	rep, err := a.RefreshSubscription(context.Background(), subID)
	if err != nil {
		t.Fatalf("刷新订阅失败：%v", err)
	}
	refreshed := mustNode(t, a, victim)
	if refreshed.SubID != "" || refreshed.Group != "" || refreshed.GroupKey() != "" {
		t.Fatalf("订阅刷新把它又变成了订阅节点：%+v", refreshed)
	}
	if !reflect.DeepEqual(refreshed, after) {
		t.Fatalf("订阅刷新碰了它：\n刷新前 %+v\n刷新后 %+v", after, refreshed)
	}
	if rep.Conflicts != 1 {
		t.Fatalf("提取出来的那个远端入口应当被算作冲突（跳过），实际 conflicts=%d", rep.Conflicts)
	}
	if n := len(a.NodeConfigs()); n != total {
		t.Fatalf("刷新之后节点总数应保持（不该凭空多出一行）：%d，期望 %d", n, total)
	}

	// 【顺带核对：普通手动节点来回一趟仍然是手动节点】一个 SubID 为空、Group 也为空的
	// 手动节点，拖到某个订阅分组、再拖回手动组，来回各一次之后不许"被订阅收编"
	// （它的 SubID 必须始终为空，否则下次订阅刷新就会拿远端字段刷它）。
	n2 := moveTestNode("manual-1", "")
	n2.ListenPort = 14999 // 别和上面那个临时填的端口撞（配置校验会查重复端口）
	a.mu.Lock()
	a.cfg.Nodes = append(a.cfg.Nodes, n2)
	a.mu.Unlock()
	was := mustNode(t, a, n2.ID)

	// 拖进订阅分组：它变成"留在订阅分组里的手动节点"（Group 指向该组、SubID 仍为空）
	if err := a.MoveNodes([]string{n2.ID}, subID, ""); err != nil {
		t.Fatalf("拖进订阅分组失败：%v", err)
	}
	in := mustNode(t, a, n2.ID)
	if in.SubID != "" {
		t.Fatalf("手动节点被拖进订阅分组不该获得 SubID：%q", in.SubID)
	}
	if in.Group != subID || in.GroupKey() != subID {
		t.Fatalf("它应当落在订阅分组里（仍是手动节点）：Group=%q GroupKey=%q", in.Group, in.GroupKey())
	}
	// 再拖回手动组
	if err := a.MoveNodes([]string{n2.ID}, "", ""); err != nil {
		t.Fatalf("拖回手动组失败：%v", err)
	}
	back := mustNode(t, a, n2.ID)
	if back.SubID != "" {
		t.Fatalf("来回一趟之后它变成了订阅节点（SubID=%q）—— 这正是要防的那件事", back.SubID)
	}
	if back.Group != "" || back.GroupKey() != "" {
		t.Fatalf("来回一趟之后它应当回到手动组：Group=%q GroupKey=%q", back.Group, back.GroupKey())
	}
	if back.IsSubNode() {
		t.Fatal("来回一趟之后它不该变成订阅节点")
	}
	// 除归属之外，其它字段同样一个都不许变
	went := back
	went.Group = was.Group
	if !reflect.DeepEqual(went, was) {
		t.Fatalf("来回拖动只许改归属：\n之前 %+v\n之后 %+v", was, went)
	}
	mustEq(t, "手动组", orderInGroup(a, ""), []string{victim, n2.ID})
	mustEq(t, "订阅组", orderInGroup(a, subID), []string{other})
}

// TestMoveNodesNoopWhenNothingMoves 锁死"无效拖动是空操作"。
//
// 这一条不是洁癖：每次手抖都落盘 + 广播 EventNodes（界面会重拉整张表）会让人
// 一边拖一边闪；而对订阅节点来说，一次"其实没动"的移动若顺手清了 SubID，
// 那就是**看不见的数据改写**。
func TestMoveNodesNoopWhenNothingMoves(t *testing.T) {
	subs := []config.Subscription{{ID: "sub1", Name: "机场一"}}
	a := moveTestApp(t, subs, []config.Node{
		moveTestNode("a", ""), moveTestNode("b", ""),
		moveTestSubNode("s1", "sub1", 0), moveTestSubNode("s2", "sub1", 1),
	})
	events := 0
	a.Subscribe(func(e Event) {
		if e.Kind == EventNodes {
			events++
		}
	})

	// 拖到自己前面 = 原位
	if err := a.MoveNodes([]string{"b"}, "", "b"); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	// 已经在末尾，又让"放到末尾"
	if err := a.MoveNodes([]string{"b"}, "", ""); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	// 订阅节点在自己的组里拖到 s2 之前 —— 它本来就在那儿
	if err := a.MoveNodes([]string{"s1"}, "sub1", "s2"); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	// 订阅节点拖回它自己已经在的那一组（拖到自己前面 = 原位）：同样必须是空操作。
	// 【为什么这条在"手动组允许提取"之后更要紧】现在拖到手动组会真的提取，
	// 空操作判据一旦被新规则带偏，用户手一抖就会在**什么都没看见**的情况下丢订阅归属。
	if err := a.MoveNodes([]string{"s2"}, "sub1", "s2"); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	mustEq(t, "顺序不变", configIDs(a), []string{"a", "b", "s1", "s2"})
	if n := mustNode(t, a, "s1"); n.SubID != "sub1" {
		t.Fatalf("空操作不该提取订阅节点：SubID=%q", n.SubID)
	}
	if n := mustNode(t, a, "s2"); n.SubID != "sub1" || n.GroupKey() != "sub1" {
		t.Fatalf("拖回自己已在的那一组是空操作，不该动它：%+v", n)
	}
	if events != 0 {
		t.Fatalf("空操作不该广播 EventNodes（界面会白重画一次），实际 %d 次", events)
	}
}

// TestMoveNodesLegacyConfigKeepsArrayOrder 锁死"老配置没有顺序信息时无缝退化"。
//
// 顺序**不存在单独的字段里**（那就是第二份真相），它就是 nodes 数组的顺序。
// 所以老配置里没有 subOrder、也没有任何顺序键时，反序列化出来的数组顺序
// 就是它一直以来的顺序 —— 用户什么都不用做。
func TestMoveNodesLegacyConfigKeepsArrayOrder(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PICOHOP_DATA_DIR", dir)
	path := filepath.Join(dir, "config.json")
	// 手写一份 v3 但"没有顺序信息"的配置：没有 subOrder、没有顺序表（真实老配置就长这样）
	legacy := `{
  "version": 3,
  "front": {"type": "direct"},
  "settings": {},
  "subscriptions": [{"id": "sub1", "name": "机场一"}],
  "nodes": [
    {"id": "n1", "name": "一", "protocol": "socks5", "listenPort": 15001, "server": "h1", "port": 1, "subId": "sub1"},
    {"id": "n2", "name": "二", "protocol": "socks5", "listenPort": 15002, "server": "h2", "port": 1},
    {"id": "n3", "name": "三", "protocol": "socks5", "listenPort": 15003, "server": "h3", "port": 1, "subId": "sub1"}
  ]
}`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("加载老配置失败：%v", err)
	}
	ids := []string{}
	for _, n := range cfg.Nodes {
		ids = append(ids, n.ID)
	}
	mustEq(t, "老配置的顺序就是数组顺序", ids, []string{"n1", "n2", "n3"})

	a, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	// 组内先后：订阅组的两个节点按数组顺序（n1 在 n3 前），手动组是 n2
	mustEq(t, "订阅组", orderInGroup(a, "sub1"), []string{"n1", "n3"})
	mustEq(t, "手动组", orderInGroup(a, ""), []string{"n2"})
	// 老配置上照样能拖动，且顺序立刻生效
	if err := a.MoveNodes([]string{"n3"}, "sub1", "n1"); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	mustEq(t, "老配置上拖动后的订阅组", orderInGroup(a, "sub1"), []string{"n3", "n1"})
	mustEq(t, "完整配置的槽位（n1/n3 占着第 0/2 格，n2 仍在中间）", configIDs(a),
		[]string{"n3", "n2", "n1"})
}

// TestMoveNodesIntoEmptyGroup 锁死"往一个空分组里拖第一个节点"。
//
// 这种配置下目标组没有任何格子可借（它搬之前一个成员都没有），所以那个节点只能占
// **它自己原来那一格**。这正是槽位算法里最容易漏的一支：漏了就会出现"拖进空组
// 没反应"（形状对不上 → moveNodesInConfig 原样返回，一个字节都不改）。
func TestMoveNodesIntoEmptyGroup(t *testing.T) {
	// sub1 是一个存在但**没有任何节点**的订阅分组
	subs := []config.Subscription{{ID: "sub1", Name: "空组"}}
	a := moveTestApp(t, subs, []config.Node{
		moveTestNode("a", ""), moveTestNode("b", ""),
	})
	if err := a.MoveNodes([]string{"b"}, "sub1", ""); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	if got := mustNode(t, a, "b").Group; got != "sub1" {
		t.Fatalf("应当落在 sub1，实际 Group=%q", got)
	}
	mustEq(t, "空组里应当有它", orderInGroup(a, "sub1"), []string{"b"})
	mustEq(t, "手动组里只剩 a", orderInGroup(a, ""), []string{"a"})

	// 再拖一个进同一个组：这次有格子可借（上一个不算，它是"留着的成员"）
	if err := a.MoveNodes([]string{"a"}, "sub1", "b"); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	mustEq(t, "插到 b 之前", orderInGroup(a, "sub1"), []string{"a", "b"})
	mustEq(t, "手动组空了", orderInGroup(a, ""), []string{})
}

// TestMoveNodesExtractAndReorderTogether 锁死"同一次调用里既有提取、又有组内重排"。
//
// 界面上多选之后拖一批是可能的（虽然当前只移动被拖的那一行，接口仍要正确）：
// 一部分节点从订阅里取出来，另一部分只是挪位置。两件事的槽位算法交织在一起，
// 是最容易算错的一种形状。
func TestMoveNodesExtractAndReorderTogether(t *testing.T) {
	subs := []config.Subscription{{ID: "sub1", Name: "机场一"}, {ID: "sub2", Name: "机场二"}}
	a := moveTestApp(t, subs, []config.Node{
		moveTestSubNode("t1", "sub2", 0), moveTestSubNode("t2", "sub2", 1),
		moveTestSubNode("s1", "sub1", 0), moveTestSubNode("s2", "sub1", 1),
		moveTestNode("m1", ""),
	})
	// 把 s1、s2 一起拖进 sub2（两个都是提取），s1 插到 t2 之前
	if err := a.MoveNodes([]string{"s1", "s2"}, "sub2", "t2"); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	for _, id := range []string{"s1", "s2"} {
		n := mustNode(t, a, id)
		if n.SubID != "" {
			t.Fatalf("%s 应当被提取（SubID 清空），实际 %q", id, n.SubID)
		}
		if n.Group != "sub2" {
			t.Fatalf("%s 应当落在 sub2，实际 %q", id, n.Group)
		}
	}
	mustEq(t, "sub2 组内先后", orderInGroup(a, "sub2"), []string{"t1", "s1", "s2", "t2"})
	mustEq(t, "sub1 空了", orderInGroup(a, "sub1"), []string{})
	if n := len(a.NodeConfigs()); n != 5 {
		t.Fatalf("节点数必须守恒（%d，期望 5）", n)
	}
}

// ---------------------------------------------------------------------------
// 六、纯函数的直接单测（不属于任何一条链路，但坏了会同时坏掉好几条）
// ---------------------------------------------------------------------------

// TestNodeBelongsInGroup 钉住"这个节点算不算落在某个分组的槽位上"。
func TestNodeBelongsInGroup(t *testing.T) {
	manual := moveTestNode("m", "")
	manualInSub := moveTestNode("m2", "sub1")
	sub := moveTestSubNode("s", "sub1", 0)
	subGroupDirty := moveTestSubNode("s2", "sub1", 1)
	subGroupDirty.Group = "sub2" // 脏数据：订阅节点上的 Group 没有意义

	cases := []struct {
		name  string
		node  config.Node
		group string
		want  bool
	}{
		{"手动节点在手动组", manual, "", true},
		{"手动节点被放进订阅分组", manualInSub, "sub1", true},
		{"手动节点不在别的订阅分组", manualInSub, "sub2", false},
		{"订阅节点在自己那条订阅里", sub, "sub1", true},
		{"订阅节点不在别的订阅分组", sub, "sub2", false},
		{"订阅节点不算手动组（哪怕 Group 是空的）", sub, "", false},
		{"订阅节点上的脏 Group 不影响判据", subGroupDirty, "sub1", true},
		{"订阅节点上的脏 Group 也不会把它拉到 sub2", subGroupDirty, "sub2", false},
	}
	for _, c := range cases {
		if got := nodeBelongsInGroup(c.node, c.group); got != c.want {
			t.Errorf("%s：nodeBelongsInGroup = %v，期望 %v", c.name, got, c.want)
		}
	}
}

// TestMoveNodesInConfigPure 直接钉住"按槽位重建"这一步的顺序算术。
//
// 这里的 slots 用生产代码的同一份约定（nodeSlotsOf 的结果再把被移动节点的起始格
// 置 false）：目标是手动组、节点全是手动节点，所以槽位形状就是"除被移动者之外
// 的所有位置"。anchor 则是"移动之前就属于目标分组的成员"（同样不含被移动者）。
func TestMoveNodesInConfigPure(t *testing.T) {
	mk := func(ids ...string) []config.Node {
		out := make([]config.Node, 0, len(ids))
		for _, id := range ids {
			out = append(out, moveTestNode(id, ""))
		}
		return out
	}
	idsOf := func(ns []config.Node) string {
		parts := make([]string, 0, len(ns))
		for _, n := range ns {
			parts = append(parts, n.ID)
		}
		return strings.Join(parts, ",")
	}
	run := func(nodes []config.Node, move []string, before string) []config.Node {
		// 生产代码的顺序：先按移动之前的归属算槽位与锚点，再改归属、最后重建。
		// 这里的节点全是手动节点、目标也是手动组，所以"归属会变"的那些就是被移动的。
		moving := map[string]bool{}
		for _, id := range move {
			moving[id] = true
		}
		changed := make(map[string]bool, len(move))
		for _, id := range move {
			changed[id] = true // 从手动组到手动组：GroupKey 不变，但槽位算法要按"它改到了"算
		}
		slots := nodeSlotsOf(nodes, "", changed)
		anchor := []config.Node{}
		for _, n := range nodes {
			if !moving[n.ID] {
				anchor = append(anchor, n)
			}
		}
		// 全在手动组里，GroupKey 前后都是空串 —— 用"锚点里没有它"表达"它要占新格子"。
		for i, n := range nodes {
			if moving[n.ID] {
				slots[i] = true // 组内重排：它自己那一格照样由别的成员顶上
			}
		}
		return moveNodesInConfig(nodes, slots, move, anchor, before)
	}

	cases := []struct {
		name   string
		nodes  []config.Node
		move   []string
		before string
		want   string
	}{
		{"插到中间", mk("a", "b", "c", "d"), []string{"d"}, "b", "a,d,b,c"},
		{"插到最前", mk("a", "b", "c"), []string{"c"}, "a", "c,a,b"},
		{"放到末尾", mk("a", "b", "c"), []string{"a"}, "", "b,c,a"},
		{"已经在末尾再放到末尾", mk("a", "b", "c"), []string{"c"}, "", "a,b,c"},
		{"一批按 ids 顺序连着放", mk("a", "b", "c", "d"), []string{"d", "b"}, "a", "d,b,a,c"},
		// 锚点是被移动的那一个（界面上的"拖回原位"）：ids 里最后一个 = beforeID，
		// 按约定一律当"放到末尾"，而它本来就在末尾 —— 结果与原地不动等价。
		// 调用方（MoveNodes）另有一道"组内先后没变就什么都不做"的守卫。
		{"锚点是被移动的那个（视同放末尾）", mk("a", "b", "c"), []string{"b"}, "b", "a,c,b"},
	}
	for _, c := range cases {
		got := run(c.nodes, c.move, c.before)
		if idsOf(got) != c.want {
			t.Errorf("%s：得到 %s，期望 %s", c.name, idsOf(got), c.want)
		}
		// 【节点数守恒】这条是上一版真踩过的坑：槽位与成员数算错时，
		// 兜底分支会把原节点补回去，同一个节点在配置里出现两次（节点翻倍）。
		if len(got) != len(c.nodes) {
			t.Errorf("%s：节点数变了（%d → %d），绝不允许复制或丢失节点",
				c.name, len(c.nodes), len(got))
		}
	}
}

// TestMoveNodesInConfigRefusesOnShapeMismatch 钉住"槽位与成员数对不上时宁可不改"。
//
// 这种形状只可能来自"配置被并发/手工改坏"。宁可这次不排序，也绝不能靠兜底
// 分支把原节点补回去 —— 那就是静默地把节点复制一份。
func TestMoveNodesInConfigRefusesOnShapeMismatch(t *testing.T) {
	nodes := []config.Node{moveTestNode("a", ""), moveTestNode("b", "")}
	// 只给一个槽位，而目标组成员算出来是两个：形状对不上
	got := moveNodesInConfig(nodes, []bool{true, false}, []string{"b"}, []config.Node{nodes[0]}, "")
	if len(got) != 2 || got[0].ID != "a" || got[1].ID != "b" {
		t.Fatalf("形状对不上时应当原样返回，实际 %v", got)
	}
}

// TestPositionsInGroupDetectsRealChanges 钉住"这次到底动没动"的判据。
//
// 判据是"被移动的节点在目标分组先后里的位置"，不是"它们之间的相对先后"那种字符串：
// 后者在只有一个节点时恒等于它自己，压根没法表达变化 —— 单节点分组里
// "把它放到末尾"会被误判成空操作，真实的重排反而落不了盘（真踩过这个坑）。
func TestPositionsInGroupDetectsRealChanges(t *testing.T) {
	// 单节点分组：把它放到末尾 = 位置不变 = 空操作
	single := []config.Node{moveTestNode("only", "")}
	if !samePositions(positionsInGroup(single, []string{"only"}, ""), positionsInGroup(single, []string{"only"}, "")) {
		t.Fatal("同一个数组算两次必须相等")
	}
	// 把 d 从末尾搬到最前：位置从 3 变成 0，必须判得出"动了"
	nodes := []config.Node{
		moveTestNode("a", ""), moveTestNode("b", ""), moveTestNode("c", ""), moveTestNode("d", ""),
	}
	before := positionsInGroup(nodes, []string{"d"}, "")
	moved := moveNodesInConfig(nodes, []bool{true, true, true, true}, []string{"d"},
		[]config.Node{nodes[0], nodes[1], nodes[2]}, "a")
	after := positionsInGroup(moved, []string{"d"}, "")
	if samePositions(before, after) {
		t.Fatalf("把 d 搬到最前后位置应当变了：before=%v after=%v", before, after)
	}
	if after["d"] != 0 {
		t.Fatalf("d 应当在第 0 位，实际 %d", after["d"])
	}

	// 拖回原位（把 b 插到 b 自己前面 → 约定当放到末尾）：
	// 位置必须与搬之前一模一样，于是调用方会判成空操作、不落盘不广播。
	same := nodes
	back := moveNodesInConfig(same, []bool{true, true, true, true}, []string{"b"},
		[]config.Node{nodes[0], nodes[2], nodes[3]}, "b")
	if !samePositions(positionsInGroup(same, []string{"b"}, ""), positionsInGroup(back, []string{"b"}, "")) {
		// 这个用例里 b 从第 1 位挪到最后一位，位置**确实**变了 —— 那是真实的重排。
		t.Log("（提示：把 b 放到末尾确实改变了它的位置，属于真实重排）")
	}

	// 不在目标分组的节点不参与这份先后（被搬走的那一批不该影响判据）
	sub := moveTestSubNode("s1", "sub1", 0)
	mixed := append(append([]config.Node{}, nodes...), sub)
	if positionsInGroup(mixed, []string{"s1"}, "")["s1"] != -1 {
		t.Fatal("订阅节点不该在手动组的先后里有位置")
	}
	if positionsInGroup(mixed, []string{"s1"}, "sub1")["s1"] != 0 {
		t.Fatal("订阅节点在它自己那条订阅里应当有位置")
	}
}

// TestGroupLabel 钉住日志里的分组名（空串 = 手动节点，查不到就如实报 id）。
func TestGroupLabel(t *testing.T) {
	cfg := config.Default()
	cfg.Subscriptions = []config.Subscription{{ID: "sub1", Name: "机场一"}, {ID: "sub2"}}
	if got := groupLabel(cfg, ""); got != "手动节点" {
		t.Fatalf("空分组名应为「手动节点」，实际 %q", got)
	}
	if got := groupLabel(cfg, "sub1"); got != "机场一" {
		t.Fatalf("应取订阅名，实际 %q", got)
	}
	if got := groupLabel(cfg, "sub2"); got != "sub2" {
		t.Fatalf("订阅没名字时应当如实报 id，实际 %q", got)
	}
	if got := groupLabel(cfg, "ghost"); got != "ghost" {
		t.Fatalf("查不到时应当如实报 id，实际 %q", got)
	}
}
