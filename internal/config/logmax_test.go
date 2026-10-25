package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLogMaxMiBDefaults 钉死 LogMaxMiB 的三条默认值规则。
//
// 【为什么这三条都要单独钉】0 对这个字段是**合法取值**（用户要求不清理日志），
// 而"老配置里根本没写过这个键"反序列化后同样是 0 —— 两者必须区分开：
//   - Default() 给新用户 20；
//   - 老配置（没有这个键）载入后补 20；
//   - 用户显式写的 0 必须**原样保留**，否则设置里那个开关永远关不掉。
func TestLogMaxMiBDefaults(t *testing.T) {
	if got := Default().Settings.LogMaxMiB; got != DefaultLogMaxMiB {
		t.Fatalf("Default().Settings.LogMaxMiB = %d，期望 %d", got, DefaultLogMaxMiB)
	}
	if DefaultLogMaxMiB != 20 {
		t.Fatalf("DefaultLogMaxMiB = %d，界面说明写的是 20 MiB（4 MiB × 5）", DefaultLogMaxMiB)
	}

	t.Run("老配置缺这个键时补默认值", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.json")
		// 一份"接口冻结之前"的配置：有 logLines，没有 logMaxMiB。
		if err := os.WriteFile(path, []byte(`{"version":3,"settings":{"logLines":500}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Settings.LogMaxMiB != DefaultLogMaxMiB {
			t.Fatalf("老配置载入后 LogMaxMiB = %d，期望补成 %d",
				cfg.Settings.LogMaxMiB, DefaultLogMaxMiB)
		}
	})

	t.Run("用户显式写的 0 要留住", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.json")
		if err := os.WriteFile(path, []byte(`{"version":3,"settings":{"logMaxMiB":0}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Settings.LogMaxMiB != 0 {
			t.Fatalf("用户显式设的 0（= 不清理）被改成了 %d", cfg.Settings.LogMaxMiB)
		}
	})

	t.Run("负数当 0（不清理）", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.json")
		if err := os.WriteFile(path, []byte(`{"version":3,"settings":{"logMaxMiB":-3}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Settings.LogMaxMiB != 0 {
			t.Fatalf("负数应被当成 0，实际 %d", cfg.Settings.LogMaxMiB)
		}
	})

	t.Run("连 settings 都没有的老配置也要补默认值", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.json")
		if err := os.WriteFile(path, []byte(`{"version":3}`), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Settings.LogMaxMiB != DefaultLogMaxMiB {
			t.Fatalf("没有 settings 时 LogMaxMiB = %d，期望 %d",
				cfg.Settings.LogMaxMiB, DefaultLogMaxMiB)
		}
	})
}

// TestLogMaxMiBJSONName 锁死 JSON 字段名 —— 前端按这个名字读写，写错了就是
// "界面上改了、后端没收到"，而且不会有任何报错。
func TestLogMaxMiBJSONName(t *testing.T) {
	data, err := json.Marshal(Settings{LogMaxMiB: 20})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"logMaxMiB":20`) {
		t.Fatalf("序列化结果里没有 logMaxMiB 字段：%s", data)
	}
	// 保存 → 载入一个来回，值不能变。
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	cfg := Default()
	cfg.Settings.LogMaxMiB = 7
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	back, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if back.Settings.LogMaxMiB != 7 {
		t.Fatalf("存盘再读回来 = %d，期望 7", back.Settings.LogMaxMiB)
	}
}
