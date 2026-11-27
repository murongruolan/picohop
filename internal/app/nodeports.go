package app

import "strings"

// UnassignNodePorts 把若干节点的本地端口「置于未分配」：先停掉正在跑的，再把端口清成 0。
//
// 【为什么要先停】端口为 0 的节点起不来（net.Listen 遇到 0 会随便挑一个临时端口，
// 审查 #21 记过这个坑），所以拿掉端口之前必须先把服务停掉；否则会留下
// "激活中却没有端口"的坏状态，配置校验会直接报这个错。
//
// 【T2.5 修掉的老隐患】原先这里对每个运行中的 server 直接 `s.Stop()`。但节点有
// "链式前置"：B 把 A 当前置时，B 的监听器里存着指向 A 端口的出口链路。裸 Stop
// 只关掉 A 自己的监听口，B 仍 Active:true、界面显示"运行中"，可它的上游已经没人
// 监听 —— B 的每条连接都会静默超时（无报错、无通知），属于"表面正常、实际断流"。
// 现在改成复用 Deactivate：级联口径只有一处（它会把"以这些节点为前置且正在运行"
// 的下游一并停掉并发通知），将来新增依赖关系也不必在这里再补一遍。
//
// 返回真正被改动的节点数（本来就是未分配的重复操作不会计数）。
func (a *App) UnassignNodePorts(ids []string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}

	// 先走正规级联停用：它不持锁做 Stop，会把下游一并停掉并发通知、落盘。
	// 即使这些节点本来就没在跑，Deactivate 也只是把 Active 清成 false —— 与"置未分配"
	// 想要的终态一致，所以无条件调用比先判"有没有在跑"更省事，也不容易漏掉下游。
	if err := a.Deactivate(ids); err != nil {
		return 0, err
	}

	a.mu.Lock()
	count := 0
	var names []string
	for i := range a.cfg.Nodes {
		id := a.cfg.Nodes[i].ID
		if !want[id] {
			continue
		}
		if a.cfg.Nodes[i].ListenPort == 0 && !a.cfg.Nodes[i].Active {
			continue // 本来就是"未分配"，不重复计数
		}
		a.cfg.Nodes[i].ListenPort = 0
		a.cfg.Nodes[i].Active = false
		delete(a.servers, id)
		delete(a.errs, id)
		count++
		names = append(names, a.cfg.Nodes[i].Name)
	}
	a.mu.Unlock()

	if count == 0 {
		return 0, nil
	}
	a.Logf("已把 %d 个节点的本地端口置于未分配：%s", count, strings.Join(names, "、"))
	a.emit(EventNodes, "")
	// 端口被拿掉也可能影响「全局节点端口」：如果被拿掉的是全局节点自己、
	// 或它与全局端口撞过，现实都必须重新对齐一次（判据在状态机里）。
	a.syncGlobalNodePort()
	// 同理，「分流端口」的规则表可能正指着这个节点：它的端口一变（前置是以
	// 另一个节点的方式引用时会跟着变），那条出口链路就要重建。
	a.syncRulesPort()
	return count, a.Save()
}
