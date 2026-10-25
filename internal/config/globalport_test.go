package config

import (
	"os"
	"path/filepath"
	"testing"
)

// ---------------------------------------------------------------------------
// 「全局节点端口」的取值、范围与冲突
//
// 【为什么要在这个包里单独测一遍】它是这个功能里唯一"配置层说了算"的部分：
//   - 范围（0 = 关闭，负数/超界都是错）；
//   - 与节点 listenPort、前置端口的**冲突**必须在这里报错
//     （运行期那种冲突只能记一条日志、把端口标为不可用，
//     因为配置自己没毛病 —— 见 internal/app/globalport.go）；
//   - "从没设过"与"显式设成 0"必须能区分（自动分配的判据）。
// ---------------------------------------------------------------------------

// TestGlobalNodePortDefaults 默认值必须是 0（关闭），且旧配置载入后仍是 0。
func TestGlobalNodePortDefaults(t *testing.T) {
	if got := Default().Settings.GlobalNodePort; got != 0 {
		t.Fatalf("Default().Settings.GlobalNodePort = %d，期望 0（关闭）", got)
	}
	if Default().Settings.GlobalNodePortEnabled() {
		t.Fatal("默认状态下不该是「开着」")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	// 一份"这个功能上线之前"的配置：settings 里压根没有 globalNodePort
	if err := os.WriteFile(path, []byte(`{"version":3,"settings":{"logLines":500}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Settings.GlobalNodePort != 0 {
		t.Fatalf("老配置载入后应当仍然是 0，实际 %d", cfg.Settings.GlobalNodePort)
	}
	if cfg.Settings.GlobalNodePortExplicit {
		t.Fatal("老配置里没有这个键时，应当算「从没设过」（否则首次设置全局节点不会自动分配端口）")
	}
}

// TestGlobalNodePortExplicitZeroRoundTrip 显式 0 与从没设过必须能区分，且经得起重启。
//
// 【为什么不能只测内存】两者在内存里都是 0，区别只在"用户表过态没有"。
// 这一位不落盘的话，用户明确关掉的端口会在下次设置全局节点时自己长回来。
func TestGlobalNodePortExplicitZeroRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	// ① 用户显式设成 0（关闭）
	cfg := Default()
	cfg.Settings.GlobalNodePort = 0
	cfg.Settings.GlobalNodePortExplicit = true
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	back, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !back.Settings.GlobalNodePortExplicit {
		t.Fatal("显式 0 重启之后丢了：那个被关掉的端口会在下次设置全局节点时自己长回来")
	}
	if back.Settings.GlobalNodePort != 0 {
		t.Fatalf("端口应当保持 0，实际 %d", back.Settings.GlobalNodePort)
	}

	// ② 反过来：从没设过（默认配置直接存）
	fresh := filepath.Join(dir, "fresh.json")
	cfg2 := Default()
	cfg2.Settings.GlobalNodePortExplicit = false
	if err := cfg2.Save(fresh); err != nil {
		t.Fatal(err)
	}
	back2, err := Load(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if back2.Settings.GlobalNodePortExplicit {
		t.Fatal("从没设过的配置不该被算成「显式设置过」")
	}
}

// TestGlobalNodePortValidateRange 范围：0 = 关闭（合法）；负数与超界报错。
func TestGlobalNodePortValidateRange(t *testing.T) {
	cases := []struct {
		name      string
		port      int
		wantIssue bool
	}{
		{"0 = 关闭，合法", 0, false},
		{"正常端口", 10820, false},
		{"边界 1", 1, false},
		{"边界 65535", 65535, false},
		{"负数报错", -1, true},
		{"超过 65535 报错", 65536, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := Default()
			cfg.Settings.GlobalNodePort = c.port
			found := false
			for _, is := range cfg.Validate() {
				if is.Field == "globalNodePort" {
					found = true
				}
			}
			if found != c.wantIssue {
				t.Fatalf("端口 %d：期望报错=%v，实际=%v（%+v）", c.port, c.wantIssue, found, cfg.Validate())
			}
		})
	}
}

// TestGlobalNodePortValidateConflicts 冲突：撞上节点端口 / 前置端口必须报错。
//
// 【为什么必须报错而不是运行期记日志】撞上本项目自己的监听口时，两个监听器
// **注定有一个起不来**，而起不来的是哪一个取决于启动顺序 —— 用户看到的是
// "有时能用、重启一下又不行"。这种冲突没有正确的运行时处置方式。
// 反过来，"被本机别的程序占着"不是配置冲突（配置自己没毛病），
// 那种由运行期记日志并标为不可用。
func TestGlobalNodePortValidateConflicts(t *testing.T) {
	hasIssue := func(cfg *Config) bool {
		for _, is := range cfg.Validate() {
			if is.Field == "globalNodePort" {
				return true
			}
		}
		return false
	}

	t.Run("撞上节点 listenPort", func(t *testing.T) {
		cfg := Default()
		cfg.Nodes = []Node{{ID: "n1", Name: "A", Protocol: ProtocolSOCKS5, ListenPort: 10820, Server: "h", Port: 1}}
		cfg.Settings.GlobalNodePort = 10820
		if !hasIssue(cfg) {
			t.Fatal("撞上节点端口必须报错（否则两个监听器必有一个起不来）")
		}
	})

	t.Run("撞上全局前置端口", func(t *testing.T) {
		cfg := Default()
		cfg.Front = Front{Type: FrontTypeSocks5, Host: "127.0.0.1", Port: 10808, TimeoutMs: 10000}
		cfg.Settings.GlobalNodePort = 10808
		if !hasIssue(cfg) {
			t.Fatal("撞上前置端口必须报错")
		}
	})

	t.Run("与前缀无关：端口不同就干净", func(t *testing.T) {
		cfg := Default()
		cfg.Nodes = []Node{{ID: "n1", Name: "A", Protocol: ProtocolSOCKS5, ListenPort: 10820, Server: "h", Port: 1}}
		cfg.Front = Front{Type: FrontTypeSocks5, Host: "127.0.0.1", Port: 10808, TimeoutMs: 10000}
		cfg.Settings.GlobalNodePort = 10821
		if hasIssue(cfg) {
			t.Fatalf("端口都不冲突时不该报错：%+v", cfg.Validate())
		}
	})

	t.Run("未分配端口的订阅节点不占端口", func(t *testing.T) {
		cfg := Default()
		// ListenPort = 0 的节点不会 bind，所以"全局端口 = 0"这种组合不该报冲突
		cfg.Nodes = []Node{{ID: "n1", Name: "A", Protocol: ProtocolSOCKS5, ListenPort: 0, SubID: "s1", Server: "h", Port: 1}}
		cfg.Settings.GlobalNodePort = 0
		if hasIssue(cfg) {
			t.Fatalf("0 = 关闭，不该有冲突：%+v", cfg.Validate())
		}
	})
}

// TestLocalListenPortsCoversEveryListener 锁死"本项目会 bind 哪些端口"这份清单。
//
// 全局节点端口的冲突判据完全建立在这张表上：将来再有人加一个本地监听口，
// 忘了加进这里，冲突就会漏判（两个监听器抢同一个端口）。
func TestLocalListenPortsCoversEveryListener(t *testing.T) {
	cfg := Default()
	cfg.Front = Front{Type: FrontTypeSocks5, Host: "127.0.0.1", Port: 10808, TimeoutMs: 10000}
	cfg.Nodes = []Node{
		{ID: "n1", Name: "A", Protocol: ProtocolSOCKS5, ListenPort: 10810, Server: "h", Port: 1},
		{ID: "n2", Name: "B", Protocol: ProtocolSOCKS5, ListenPort: 0, SubID: "s1", Server: "h", Port: 1},
	}
	cfg.Settings.GlobalNodePort = 10820

	got := cfg.LocalListenPorts()
	want := map[int]string{
		10810: "节点「A」",
		10808: "全局前置代理",
		10820: "全局节点端口",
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
