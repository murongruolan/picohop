//go:build windows

package main

import (
	"testing"

	"github.com/murongruolan/picohop/internal/app"
	"github.com/murongruolan/picohop/internal/config"
)

// newGlobalPortAPI 造一个干净的绑定层实例（数据目录指到 t.TempDir()）。
func newGlobalPortAPI(t *testing.T) *API {
	t.Helper()
	t.Setenv("PICOHOP_DATA_DIR", t.TempDir())
	inst, err := app.New(config.ConfigPath())
	if err != nil {
		t.Fatalf("创建应用失败：%v", err)
	}
	t.Cleanup(inst.Close)
	return &API{app: inst}
}

// TestSetGlobalNodeAllocatesPortOnFirstUse 钉死"首次设置全局节点自动分配端口"这条绑定。
//
// 【为什么要在绑定层再测一遍】internal/app 里已经测过 EnsureGlobalNodePort 的
// 判据；这里测的是**这一层有没有真的调它** —— 用户点的是右键菜单
// 「设为全局节点」，那条路最终走到 API.SetGlobalNode。少调一步，
// 底层测得再对也没用（现象是"第一次设置全局节点之后，那个端口还是 0"）。
func TestSetGlobalNodeAllocatesPortOnFirstUse(t *testing.T) {
	api := newGlobalPortAPI(t)

	before := api.GetSettings()
	if before.GlobalNodePort != 0 {
		t.Fatalf("前提不成立：初始端口应当是 0，实际 %d", before.GlobalNodePort)
	}

	if err := api.SetGlobalNode("node-x"); err != nil {
		t.Fatalf("设置全局节点失败：%v", err)
	}

	got := api.GetSettings()
	if got.GlobalNodeID != "node-x" {
		t.Fatalf("全局节点没设上：%+v", got)
	}
	if got.GlobalNodePort < 1 || got.GlobalNodePort > 65535 {
		t.Fatalf("首次设置全局节点应当自动分配一个合法端口，实际 %d", got.GlobalNodePort)
	}
	if !got.GlobalNodePortExplicit {
		t.Fatal("自动分配之后应当标记成「用户已设置过」，否则下次会被重新分配")
	}

	// 绑定层的状态查询也得能用：这个口现在不该在跑（节点不存在），
	// 而且要说得出原因 —— 界面就靠它显示在输入框下面。
	st := api.GetGlobalNodePortStatus()
	if !st.Enabled {
		t.Fatalf("端口已设置，状态里应当是「开着」：%+v", st)
	}
	if st.Running {
		t.Fatalf("全局节点不存在，不该真的在监听：%+v", st)
	}
	if st.Error == "" {
		t.Fatal("全局节点不存在时必须给出原因")
	}

	// 分配出来的端口本身必须是空闲的。
	//
	// 【为什么要先把设置里的那一位置回 0 再查】端口分配器把"本项目已占用的端口"
	// 也登记在内（全局节点端口就是其中之一，见 internal/app/ports.go 的
	// allocatorLocked）—— 所以直接 CheckPort 会查到它自己，永远是"被占用"。
	// 退回去再查，问的才是"这个号在本机上真的没人用吗"。
	allocated := got.GlobalNodePort
	restore := api.GetSettings()
	restore.GlobalNodePort = 0
	restore.GlobalNodePortExplicit = false
	if err := api.SaveSettings(restore); err != nil {
		t.Fatalf("还原设置失败：%v", err)
	}
	if st := api.CheckPort(allocated, ""); !st.Free {
		t.Fatalf("自动分配出来的端口不是空闲的：%+v", st)
	}
}

// TestSetGlobalNodeKeepsManualPort 已手动填过端口 → 设置全局节点时不许改。
func TestSetGlobalNodeKeepsManualPort(t *testing.T) {
	api := newGlobalPortAPI(t)

	const manual = 10833
	s := api.GetSettings()
	s.GlobalNodePort = manual
	if err := api.SaveSettings(s); err != nil {
		t.Fatalf("保存设置失败：%v", err)
	}

	if err := api.SetGlobalNode("node-y"); err != nil {
		t.Fatalf("设置全局节点失败：%v", err)
	}
	if got := api.GetSettings().GlobalNodePort; got != manual {
		t.Fatalf("手动填的端口被改掉了：期望 %d，实际 %d", manual, got)
	}
}

// TestSetGlobalNodeRespectsExplicitZero 用户把端口设成 0（关闭）→ 设置全局节点时不许自动分配。
//
// 【为什么这条必须单独钉】"保存一次设置"就会把这一位置真（见 SaveSettings）。
// 少了这一条，用户明确关掉的端口会在下次设置全局节点时自己长回来。
func TestSetGlobalNodeRespectsExplicitZero(t *testing.T) {
	api := newGlobalPortAPI(t)

	s := api.GetSettings()
	s.GlobalNodePort = 0
	if err := api.SaveSettings(s); err != nil {
		t.Fatalf("保存设置失败：%v", err)
	}
	if !api.GetSettings().GlobalNodePortExplicit {
		t.Fatal("按下保存就表示对这两个字段表过态了，应当被标记成「显式设置过」")
	}

	if err := api.SetGlobalNode("node-z"); err != nil {
		t.Fatalf("设置全局节点失败：%v", err)
	}
	if got := api.GetSettings().GlobalNodePort; got != 0 {
		t.Fatalf("用户显式设成 0 之后不该再自动分配，实际 %d", got)
	}
}
