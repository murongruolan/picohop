package config

import (
	"encoding/json"
	"testing"
)

// TestLanAuthOptionsDefaultsAndJSON 锁死两个新字段的**持久化语义**：
// 默认 false（零值向后兼容），关着的时候不写进 config.json（omitempty）。
//
// 【为什么要测 JSON 而不是只测结构体】这两个字段是"用户显式选择"的记录：
// 真值时必须在文件里看得见（重启/换机器后还能复现用户的决定），
// 假值时不该污染老配置（否则每次升级都多出两行看不懂的键）。
func TestLanAuthOptionsDefaultsAndJSON(t *testing.T) {
	s := Default().Settings
	if s.AllowLanAnonymous || s.LanAuthExemptLoopback {
		t.Fatalf("默认必须两个都是 false：%+v", s)
	}

	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["allowLanAnonymous"]; ok {
		t.Error("默认（false）不该写出 allowLanAnonymous 键")
	}
	if _, ok := m["lanAuthExemptLoopback"]; ok {
		t.Error("默认（false）不该写出 lanAuthExemptLoopback 键")
	}

	s.AllowLanAnonymous, s.LanAuthExemptLoopback = true, true
	raw, err = json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	m = nil
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m["allowLanAnonymous"] != true {
		t.Errorf("打开后必须写成 true，实际 %v", m["allowLanAnonymous"])
	}
	if m["lanAuthExemptLoopback"] != true {
		t.Errorf("打开后必须写成 true，实际 %v", m["lanAuthExemptLoopback"])
	}

	// 回读：老配置（没有这两个键）必须解析成 false，不能报错。
	var old Settings
	if err := json.Unmarshal([]byte(`{"allowLan":true,"portStart":10810}`), &old); err != nil {
		t.Fatalf("老配置应能正常解析：%v", err)
	}
	if old.AllowLanAnonymous || old.LanAuthExemptLoopback {
		t.Fatalf("老配置里没有这两个键时必须回落到 false：%+v", old)
	}
}
