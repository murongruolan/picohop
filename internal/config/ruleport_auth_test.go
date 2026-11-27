package config

import "testing"

// TestRulePortHostHonoursLocalOnly 锁死监听地址的优先级：
// LocalOnly > AllowLan > 回环。
func TestRulePortHostHonoursLocalOnly(t *testing.T) {
	cases := []struct {
		allowLan  bool
		localOnly bool
		want      string
	}{
		{false, false, "127.0.0.1"},
		{true, false, "0.0.0.0"},
		{true, true, "127.0.0.1"}, // 关键：开局域网也要留在本机
		{false, true, "127.0.0.1"},
	}
	for _, tc := range cases {
		s := Default().Settings
		s.AllowLan, s.RulePortLocalOnly = tc.allowLan, tc.localOnly
		if got := s.RulePortHost(); got != tc.want {
			t.Errorf("allowLan=%v localOnly=%v：RulePortHost=%q，应为 %q", tc.allowLan, tc.localOnly, got, tc.want)
		}
	}
}

// TestRulePortHasAuth 与节点端口同款：两个都非空才算配齐（半套不算）。
func TestRulePortHasAuth(t *testing.T) {
	cases := []struct {
		user, pass string
		want       bool
	}{
		{"", "", false},
		{"u", "", false},
		{"", "p", false},
		{"  ", "  ", false},
		{"u", "p", true},
	}
	for _, tc := range cases {
		s := Default().Settings
		s.RuleListenUsername, s.RuleListenPassword = tc.user, tc.pass
		if got := s.RulePortHasAuth(); got != tc.want {
			t.Errorf("user=%q pass=%q：RulePortHasAuth=%v，应为 %v", tc.user, tc.pass, got, tc.want)
		}
	}
}
