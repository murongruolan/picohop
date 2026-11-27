package app

import (
	"testing"

	"github.com/murongruolan/picohop/internal/config"
)

// TestUnassignNodePorts 「端口置于未分配」：先停服务、清端口，且不碰没选中的节点。
func TestUnassignNodePorts(t *testing.T) {
	a := newTestApp(t, []config.Node{
		{ID: "n1", Name: "A", Protocol: config.ProtocolSOCKS5, ListenHost: "127.0.0.1", Server: "127.0.0.1", Port: 9},
		{ID: "n2", Name: "B", Protocol: config.ProtocolSOCKS5, ListenHost: "127.0.0.1", Server: "127.0.0.1", Port: 9},
	}, config.Front{})

	// 显式激活会给它们各分配一个端口并启动
	if err := a.Activate([]string{"n1", "n2"}); err != nil {
		t.Fatalf("激活失败：%v", err)
	}
	if n, _ := a.GetNode("n1"); n.ListenPort == 0 || !n.Active {
		t.Fatalf("激活后应当已分配端口：%+v", n)
	}

	count, err := a.UnassignNodePorts([]string{"n1"})
	if err != nil {
		t.Fatalf("置未分配失败：%v", err)
	}
	if count != 1 {
		t.Fatalf("应当改动 1 个节点，实际 %d", count)
	}
	n1, _ := a.GetNode("n1")
	if n1.ListenPort != 0 || n1.Active {
		t.Fatalf("应当回到未分配且不再激活：%+v", n1)
	}
	// 没选中的节点不该被动
	if n2, _ := a.GetNode("n2"); n2.ListenPort == 0 || !n2.Active {
		t.Fatalf("没选中的节点不该受影响：%+v", n2)
	}

	// 重复操作不计数（本来就是未分配）
	if c, _ := a.UnassignNodePorts([]string{"n1"}); c != 0 {
		t.Fatalf("重复置未分配不该计数，实际 %d", c)
	}

	// 【关键】未分配的**手动**节点必须能通过配置校验（否则一键置未分配会让配置立刻报错）
	if issues := a.Validate(); len(issues) != 0 {
		t.Fatalf("存在未分配的手动节点时校验不该报错：%+v", issues)
	}

	// 但"未分配却激活"仍然是错误
	a.mu.Lock()
	a.cfg.Nodes[0].Active = true
	a.mu.Unlock()
	bad := false
	for _, is := range a.Validate() {
		if is.Field == "listenPort" {
			bad = true
		}
	}
	if !bad {
		t.Fatal("未分配却激活必须报错")
	}
	a.mu.Lock()
	a.cfg.Nodes[0].Active = false
	a.mu.Unlock()

	_ = a.Deactivate([]string{"n2"})
}

// TestUnassignNodePortsCascadesToDependents 锁死 T2.5 修掉的那条隐患：
//
// B 以 A 为链式前置。把 A 的端口置于未分配时，如果只裸停 A 的 server，
// B 会留在 Active:true、界面显示"运行中"，但它的上游已经没人监听 —— 每条连接
// 静默超时。正确行为是走 Deactivate 的级联口径，把 B 也一起停掉（B 自己的端口保留）。
func TestUnassignNodePortsCascadesToDependents(t *testing.T) {
	a := newTestApp(t, []config.Node{
		{ID: "n1", Name: "A", Protocol: config.ProtocolSOCKS5, ListenHost: "127.0.0.1", Server: "127.0.0.1", Port: 9},
		{ID: "n2", Name: "B", Protocol: config.ProtocolSOCKS5, ListenHost: "127.0.0.1", Server: "127.0.0.1", Port: 9, Front: "n1"},
	}, config.Front{})

	// 激活 B 时会把它的前置 A 一起拉起来
	if err := a.Activate([]string{"n2"}); err != nil {
		t.Fatalf("激活失败：%v", err)
	}
	a.mu.RLock()
	upA, upB := a.servers["n1"] != nil, a.servers["n2"] != nil
	a.mu.RUnlock()
	if !upA || !upB {
		t.Fatalf("前置链应当两个都在跑：A=%v B=%v", upA, upB)
	}

	count, err := a.UnassignNodePorts([]string{"n1"})
	if err != nil {
		t.Fatalf("置未分配失败：%v", err)
	}
	if count != 1 {
		t.Fatalf("只有被选中的 A 算改动，实际 %d", count)
	}

	// A：端口清 0 且不再激活
	if n, _ := a.GetNode("n1"); n.ListenPort != 0 || n.Active {
		t.Fatalf("A 应当回到未分配：%+v", n)
	}
	// B：必须被连带停用（这是本用例的核心断言）
	b, _ := a.GetNode("n2")
	if b.Active {
		t.Fatalf("下游 B 必须被连带停用，否则会静默断流：%+v", b)
	}
	// B 自己的端口保留：级联停用只停服务，不该顺手把别人的端口也抹掉
	if b.ListenPort == 0 {
		t.Fatalf("下游 B 的端口不该被清掉：%+v", b)
	}
	// 服务表里也不该再留着 B 的监听器
	a.mu.RLock()
	leftB := a.servers["n2"] != nil
	a.mu.RUnlock()
	if leftB {
		t.Fatal("B 的监听器应当已被移除")
	}
	// 终态必须过配置校验（不能把"下游有端口但未激活"变成错误）
	if issues := a.Validate(); len(issues) != 0 {
		t.Fatalf("级联停用后校验不该报错：%+v", issues)
	}
}
