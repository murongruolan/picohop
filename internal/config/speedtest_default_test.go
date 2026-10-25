package config

import (
	"net/url"
	"strings"
	"testing"
)

// TestDefaultSpeedTestURLIsUsableShape 钉死默认测速地址的**形状**。
//
// 【为什么不测"它现在返回 200"】那是一个需要外网、且随时会变的观察，
// 放进 go test 只会变成一条随机变红的用例。这里钉的是能预防缺陷复发的、
// 与网络无关的那部分性质：
//
//   - https：明文 HTTP 在部分网络里会被中间设备缓存/改写，量出来的是缓存；
//   - 有主机名与具体路径：避免"地址写错也看不出来"；
//   - **没有查询参数**：缺陷的根因就是一条参数化端点（Cloudflare 的 __down
//     需要 bytes=），参数一变/规则一改就是 4xx，而 4xx 极易被用户读成"节点坏了"。
//     无参数端点没有这个余地 —— 默认值不该依赖任何会变的东西。
//   - 落在 Default() 里：界面上显示的默认值与实际生效的默认值必须是同一个，
//     这条以前分叉过一次（真连接地址两处各写一个），所以一并钉住。
//
// 本机直连实测（2026-10）见 DefaultSpeedTestURL 的注释：200 + content-length
// 104857600 + accept-ranges: bytes。
func TestDefaultSpeedTestURLIsUsableShape(t *testing.T) {
	raw := DefaultSpeedTestURL
	if strings.TrimSpace(raw) == "" {
		t.Fatal("默认测速地址不能为空")
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("默认测速地址不是合法 URL：%v", err)
	}
	if u.Scheme != "https" {
		t.Errorf("默认测速地址应当是 https（明文会被中间设备缓存/改写），实际 %q", u.Scheme)
	}
	if u.Hostname() == "" {
		t.Error("默认测速地址缺少主机名")
	}
	if strings.Trim(u.Path, "/") == "" {
		t.Errorf("默认测速地址应当指向一个具体的大文件，实际路径为空：%q", raw)
	}
	if u.RawQuery != "" {
		t.Errorf("默认测速地址不应带查询参数（参数变化就是 4xx，而 4xx 会被误读成节点坏了）：%q", raw)
	}

	if got := Default().Settings.SpeedTestURL; got != raw {
		t.Errorf("Default() 应当使用 DefaultSpeedTestURL，实际 %q", got)
	}
}

// TestNormalizeKeepsOrFillsSpeedTest 钉死"空用默认、非空原样保留"。
//
// 用户的 config.json 里已经显式写着一条地址（本缺陷现场就是那条 Cloudflare 的），
// normalize **不能**把它改成新的默认值：那是替用户改配置。改默认值只影响
// "从没设过"的人，这也正是我们做不到"一次升级就修好所有受影响用户"的原因 ——
// 所以才必须同时有 4xx 兜底（见 internal/app/test.go）。
func TestNormalizeKeepsOrFillsSpeedTest(t *testing.T) {
	custom := "https://example.com/speed.bin"

	var empty Config
	empty.normalize()
	if empty.Settings.SpeedTestURL != DefaultSpeedTestURL {
		t.Errorf("空地址应当补默认值，实际 %q", empty.Settings.SpeedTestURL)
	}
	if empty.Settings.SpeedTestSeconds != DefaultSpeedTestSeconds {
		t.Errorf("0 秒应当补默认值 %d，实际 %d", DefaultSpeedTestSeconds, empty.Settings.SpeedTestSeconds)
	}

	var custom3 Config
	custom3.Settings.SpeedTestURL = custom
	custom3.Settings.SpeedTestSeconds = 5
	custom3.normalize()
	if custom3.Settings.SpeedTestURL != custom {
		t.Errorf("用户显式配置的地址必须原样保留（不许悄悄改成默认值），实际 %q", custom3.Settings.SpeedTestURL)
	}
	if custom3.Settings.SpeedTestSeconds != 5 {
		t.Errorf("用户显式配置的时长必须原样保留，实际 %d", custom3.Settings.SpeedTestSeconds)
	}

	// 负数（非法值）拉回默认：原样留着的话，界面设置里会显示一个负数秒数，
	// 用户无从判断真正生效的是几秒。
	var negative Config
	negative.Settings.SpeedTestSeconds = -3
	negative.normalize()
	if negative.Settings.SpeedTestSeconds != DefaultSpeedTestSeconds {
		t.Errorf("负数时长应当拉回默认值 %d，实际 %d", DefaultSpeedTestSeconds, negative.Settings.SpeedTestSeconds)
	}
}

// TestDefaultSpeedTestMaxMiB 钉死字节上限的默认值、落位与归一化规则。
//
// 【为什么这一条很重要】它是"省流量"这件事的唯一执行者：默认值没进 Default()、
// 或者 normalize 把它清成了 0（下游 0 = 不限量），用户升级之后流量照旧 ——
// 而界面上什么都看不出来。
func TestDefaultSpeedTestMaxMiB(t *testing.T) {
	// 默认值必须真的落在 Default() 里：界面上显示的默认值与实际生效的必须是同一个
	//（真连接地址在这里分叉过一次，所以一并钉住）。
	if got := Default().Settings.SpeedTestMaxMiB; got != DefaultSpeedTestMaxMiB {
		t.Errorf("Default() 应当使用 DefaultSpeedTestMaxMiB=%d，实际 %d",
			DefaultSpeedTestMaxMiB, got)
	}
	// 省流量是这个默认值存在的理由：它必须小于参考实现那份 50 MB 的固定测速文件，
	// 否则"对齐参照物"就变成了"跟它一样贵"。
	if DefaultSpeedTestMaxMiB > 50 {
		t.Errorf("默认字节上限 %d MiB 不小于一份 50 MB 的固定测速文件，省不下来流量",
			DefaultSpeedTestMaxMiB)
	}
	// 也要大到在 10 秒窗口里能测出 1 MB/s 以上的速度：太小的话读数会被
	// "第一块突发"主导（10 秒 × 1 MB/s = 10 MiB）。
	if DefaultSpeedTestMaxMiB < 10 {
		t.Errorf("默认字节上限 %d MiB 太小：10 秒窗口里连 1 MB/s 的链路都测不准",
			DefaultSpeedTestMaxMiB)
	}

	var empty Config
	empty.normalize()
	if empty.Settings.SpeedTestMaxMiB != DefaultSpeedTestMaxMiB {
		t.Errorf("0（没设过）应当补默认值 %d，实际 %d",
			DefaultSpeedTestMaxMiB, empty.Settings.SpeedTestMaxMiB)
	}

	// 用户显式配置的值必须原样保留，且不设上限之外的上限（上限由 Validate 报错，
	// 但 normalize 不许悄悄改小 —— 那等于替用户改配置）。
	var custom Config
	custom.Settings.SpeedTestMaxMiB = 200
	custom.normalize()
	if custom.Settings.SpeedTestMaxMiB != 200 {
		t.Errorf("用户显式配置的字节上限必须原样保留，实际 %d", custom.Settings.SpeedTestMaxMiB)
	}

	// 【负数不能原样留着】下游把它当"上限 <= 0 = 不限量"，一次配置写坏就等于
	// 把这道闸门彻底关掉；而界面会显示负数 MiB，用户无从判断生效的是什么。
	var negative Config
	negative.Settings.SpeedTestMaxMiB = -5
	negative.normalize()
	if negative.Settings.SpeedTestMaxMiB != DefaultSpeedTestMaxMiB {
		t.Errorf("负数字节上限应当拉回默认值 %d，实际 %d",
			DefaultSpeedTestMaxMiB, negative.Settings.SpeedTestMaxMiB)
	}
}

// TestValidateSpeedTestMaxMiB 钉死"0 是合法的、越界要报"。
//
// 0 表示"用默认值"（normalize 会填），所以它不是配置错误；而超过防呆上限
// （数值写错一个数量级）必须报出来 —— 那等于把省流量这件事静默关掉。
func TestValidateSpeedTestMaxMiB(t *testing.T) {
	cases := []struct {
		name     string
		value    int
		wantBad  bool
		alsoNote string
	}{
		{"0 = 用默认值，不算错", 0, false, ""},
		{"正常值", 32, false, ""},
		{"正好等于防呆上限", MaxSpeedTestMiB, false, ""},
		{"超过防呆上限", MaxSpeedTestMiB + 1, true, "写错一个数量级就等于关掉省流量"},
		{"负数", -1, true, "下游会把它当成不限量"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := Default()
			cfg.Settings.SpeedTestMaxMiB = c.value
			bad := false
			for _, is := range cfg.Validate() {
				if is.Field == "speedTestMaxMiB" {
					bad = true
				}
			}
			if bad != c.wantBad {
				t.Errorf("Validate 对 speedTestMaxMiB=%d 的判定 = %v, want %v（%s）",
					c.value, bad, c.wantBad, c.alsoNote)
			}
		})
	}
}
