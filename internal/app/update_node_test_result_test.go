package app

import (
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

// TestUpdateNodeKeepsTestResults 锁死"打开编辑对话框改别的字段，不许动测试结果"。
//
// 【这个 bug 的现场】主人测了 A 节点（真连接 396ms / 3.78MB/s），随后去改 B、C 的
// 端口跳跃间隔，**每保存一个**，那个节点的「延迟(ms)」「速度(MB/s)」两列就被填上
// 396 和 3.78 —— 看着像"测速结果会传染"。
//
// 根因在两层，任何一层单独修都能挡住表象，但两层都得钉住：
//  1. 前端：NodeDialog 用 `Object.assign(form, blankForm())` 复位，而 blankForm 里
//     **没有** realMs / speedMBps 这些运行时字段。上一个节点带进来的键既不被覆盖
//     也不被删除，就粘在表单上；保存时整份 form 深拷贝回传，于是写给了下一个节点。
//  2. 后端：UpdateNode 只保留了 CreatedAt / 统计 / LastUsed / Active，**测试结果这一族
//     一个都没保留**（注释写着"测试结果是节点属性，界面会单独更新，这里保留旧值"，
//     代码里却没做）。于是表单里送来的任何值都会被采信。
//
// 本用例走的是后端那层：payload 里故意塞进"别人的值被清零 + Failed 被置真"，
// 期望 UpdateNode 一个都不采信，同时可编辑字段（跳跃间隔）要真的改到。
func TestUpdateNodeKeepsTestResults(t *testing.T) {
	a := newTestApp(t, []config.Node{{
		ID: "a", Name: "AWS-JP-hy2", Protocol: config.ProtocolHysteria2,
		ListenPort: 10810, Server: "manual.example", Port: 24443,
		Password: "p", TLS: config.TLSOptions{Enabled: true},
		HopInterval: "10-20",
	}}, config.Front{})

	tested := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	a.mu.Lock()
	idx := a.indexOfLocked("a")
	if idx < 0 {
		a.mu.Unlock()
		t.Fatal("测试节点没有建出来")
	}
	n := &a.cfg.Nodes[idx]
	n.LatencyKind, n.LatencyMs, n.RealMs, n.SpeedMBps = "real", 0, 396, 3.78
	n.LatencyAt, n.SpeedAt, n.TestedAt = tested, tested, tested
	n.TestedAddr = "manual.example:24443"
	before := a.cfg.Nodes[idx]
	a.mu.Unlock()

	// 模拟"编辑对话框整份回传"：只改跳跃间隔，测试结果全被表单里的零值覆盖。
	payload := before
	payload.HopInterval = "30-60"
	payload.LatencyKind, payload.LatencyMs, payload.RealMs, payload.SpeedMBps = "", 0, 0, 0
	payload.LatencyAt, payload.SpeedAt, payload.TestedAt = time.Time{}, time.Time{}, time.Time{}
	payload.LatencyFailed, payload.SpeedFailed, payload.TestFailed = true, true, true
	payload.TestedAddr = ""

	got, err := a.UpdateNode(payload)
	if err != nil {
		t.Fatalf("更新节点失败：%v", err)
	}

	// 可编辑字段：必须真的改到
	if got.HopInterval != "30-60" {
		t.Errorf("跳跃间隔没保存：期望 30-60，实际 %q", got.HopInterval)
	}

	// 测试结果族：一个都不许被表单覆盖
	if got.RealMs != 396 || got.SpeedMBps != 3.78 {
		t.Errorf("测试结果被表单覆盖：realMs=%d speedMBps=%v（期望 396 / 3.78）", got.RealMs, got.SpeedMBps)
	}
	if got.LatencyKind != "real" || got.LatencyMs != 0 {
		t.Errorf("延迟口径被改写：kind=%q latencyMs=%d", got.LatencyKind, got.LatencyMs)
	}
	if !got.LatencyAt.Equal(tested) || !got.SpeedAt.Equal(tested) || !got.TestedAt.Equal(tested) {
		t.Errorf("测试时间戳被清空：latencyAt=%v speedAt=%v testedAt=%v", got.LatencyAt, got.SpeedAt, got.TestedAt)
	}
	if got.LatencyFailed || got.SpeedFailed || got.TestFailed {
		t.Errorf("失败标记被表单置真：%v/%v/%v", got.LatencyFailed, got.SpeedFailed, got.TestFailed)
	}
	if got.TestedAddr != "manual.example:24443" {
		t.Errorf("测试地址指纹被清空：%q", got.TestedAddr)
	}

	// 落盘后也必须是保留住的那份（Save 之后重新读一遍内存里的配置即可）
	a.mu.Lock()
	onDisk := a.cfg.Nodes[a.indexOfLocked("a")]
	a.mu.Unlock()
	if onDisk.RealMs != 396 || onDisk.SpeedMBps != 3.78 {
		t.Errorf("写回配置的节点丢了测试结果：realMs=%d speedMBps=%v", onDisk.RealMs, onDisk.SpeedMBps)
	}
}
