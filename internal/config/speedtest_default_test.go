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
