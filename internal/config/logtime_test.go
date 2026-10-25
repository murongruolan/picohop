package config

import (
	"testing"
	"time"
)

// TestFormatLogTimeThreeTiers 钉死日志行首时间前缀的三档格式。
//
// 【为什么用固定时间而不是"相对现在"构造】三档的判据是"同一天 / 同年 / 更早"，
// 用相对 now 构造的话，测试在半夜跑、或者跨年那一刻跑，期望值就会跟着变 ——
// 这里全部给绝对时刻，任何时候跑结论都一样。
//
// 【为什么用 time.Local 而不是 time.UTC】要求就是本地时区的时间前缀：
// 东八区用户在 UTC 08:00 之前看到的必须是当天的本地时刻，不能因为
// 实现里混了一次 UTC() 就集体错档。
func TestFormatLogTimeThreeTiers(t *testing.T) {
	now := time.Date(2026, 10, 25, 12, 8, 14, 0, time.Local)

	cases := []struct {
		name string
		t    time.Time
		want string
	}{
		{
			name: "今天 → 只有时刻",
			t:    time.Date(2026, 10, 25, 12, 8, 14, 0, time.Local),
			want: "12:08:14",
		},
		{
			name: "今天（当天最早一刻，边界）",
			t:    time.Date(2026, 10, 25, 0, 0, 0, 0, time.Local),
			want: "00:00:00",
		},
		{
			name: "今天（当天最后一刻，边界：不能因为快跨天就变成昨天）",
			t:    time.Date(2026, 10, 25, 23, 59, 59, 0, time.Local),
			want: "23:59:59",
		},
		{
			name: "今年但不是今天（昨天）→ 加月日",
			t:    time.Date(2026, 10, 24, 23, 59, 59, 0, time.Local),
			want: "10/24 23:59:59",
		},
		{
			name: "今年但不是今天（元旦，月与日都要补零）",
			t:    time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local),
			want: "01/02 03:04:05",
		},
		{
			name: "跨年（去年最后一天）→ 加年份",
			t:    time.Date(2025, 12, 31, 23, 59, 59, 0, time.Local),
			want: "2025/12/31 23:59:59",
		},
		{
			name: "跨年（很多年以前，位数不能少）",
			t:    time.Date(2020, 1, 2, 3, 4, 5, 0, time.Local),
			want: "2020/01/02 03:04:05",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := FormatLogTime(c.t, now)
			if got != c.want {
				t.Fatalf("FormatLogTime(%s) = %q，期望 %q", c.t, got, c.want)
			}
		})
	}
}

// TestFormatLogTimeMidnightBoundary 专门盯"跨天那一秒"。
//
// "今天"这个判断最典型的错法就是只比日期字符串、用 UTC 比、或者比较到"小时"为止 ——
// 三种错法都会在这一秒露出来。
func TestFormatLogTimeMidnightBoundary(t *testing.T) {
	// 刚过零点：这时候"今天"的判据如果掺了 UTC，东八区会整体错一档。
	justAfterMidnight := time.Date(2026, 10, 25, 0, 0, 5, 0, time.Local)
	if got, want := FormatLogTime(justAfterMidnight, justAfterMidnight), "00:00:05"; got != want {
		t.Fatalf("零点刚过应当是今天档：got %q want %q", got, want)
	}
	// 同一天里"现在"在晚上、日志在凌晨：仍然是今天，不该变成带月日的那一档。
	now := time.Date(2026, 10, 25, 23, 59, 59, 0, time.Local)
	if got, want := FormatLogTime(justAfterMidnight, now), "00:00:05"; got != want {
		t.Fatalf("同一天的凌晨仍然算今天：got %q want %q", got, want)
	}
	// 同样这两个时刻，只要"现在"跨到了第二天，凌晨那条就必须带月日。
	nextDay := time.Date(2026, 10, 26, 0, 0, 1, 0, time.Local)
	if got, want := FormatLogTime(now, nextDay), "10/25 23:59:59"; got != want {
		t.Fatalf("跨到第二天之后必须带月日：got %q want %q", got, want)
	}
	prev := time.Date(2026, 10, 24, 23, 59, 59, 0, time.Local)
	if got, want := FormatLogTime(prev, time.Date(2026, 10, 25, 0, 0, 0, 0, time.Local)),
		"10/24 23:59:59"; got != want {
		t.Fatalf("前一秒应当是「今年非今天」档：got %q want %q", got, want)
	}
}

// TestFormatLogTimeYearBoundary 盯跨年：只有"年份不同"才该走到带 yyyy 的那一档。
func TestFormatLogTimeYearBoundary(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)
	prev := time.Date(2025, 12, 31, 23, 59, 59, 0, time.Local)
	if got, want := FormatLogTime(prev, now), "2025/12/31 23:59:59"; got != want {
		t.Fatalf("跨年必须带年份：got %q want %q", got, want)
	}
	// 同年但只差一天：只到月日这一档，不该出现年份（否则每行都长得像隔年日志）
	same := time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)
	if got, want := FormatLogTime(same, now), "00:00:00"; got != want {
		t.Fatalf("同一刻应当是今天档：got %q want %q", got, want)
	}
}

// TestFormatLogTimeTierLengths 用长度把三档钉住。
//
// 这一条防的是"补零没补上"这类看着像小事、实际会让日志列参差不齐的问题：
// 三档的**总长度**是固定的 8 / 14 / 19。
func TestFormatLogTimeTierLengths(t *testing.T) {
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, time.Local)
	cases := []struct {
		t    time.Time
		want int
	}{
		{time.Date(2026, 10, 25, 1, 2, 3, 0, time.Local), len("15:04:05")},
		{time.Date(2026, 10, 9, 1, 2, 3, 0, time.Local), len("01/02 15:04:05")},
		{time.Date(2025, 1, 9, 1, 2, 3, 0, time.Local), len("2006/01/02 15:04:05")},
	}
	for _, c := range cases {
		if got := len(FormatLogTime(c.t, now)); got != c.want {
			t.Fatalf("FormatLogTime(%s) 长度 %d，期望 %d（没补零？）", c.t, got, c.want)
		}
	}
}

// TestLogTimePrefixSeparator 锁死前缀形态：时间戳 + **一个**分隔空格。
//
// 【为什么必须恰好是 1 个】对齐宽度是"当前视图"的属性（见 LogTimePrefix 的注释）：
// 三档时间戳长短不一，后端补空格只是把界面要用的对齐空白固化进日志文本 ——
// 文件里、剪贴板里都会带上它。后端只负责"分开时间与正文"，对齐交给界面按当前
// 行集合算（见 desktop/frontend/src/logfmt.js）。这里若改回补到固定宽度，这个用例会红。
func TestLogTimePrefixSeparator(t *testing.T) {
	now := time.Date(2026, 10, 25, 12, 8, 14, 0, time.Local)
	if got, want := LogTimePrefix(now, now), "12:08:14 "; got != want {
		t.Fatalf("LogTimePrefix = %q，期望 %q", got, want)
	}
	// 三档都只加一个空格：前缀长度 = 时间戳长度 + 1（不随档位补到同一个宽度）。
	older := time.Date(2025, 12, 31, 23, 59, 59, 0, time.Local)
	if got, want := LogTimePrefix(older, now), "2025/12/31 23:59:59 "; got != want {
		t.Fatalf("LogTimePrefix = %q，期望 %q", got, want)
	}
}
