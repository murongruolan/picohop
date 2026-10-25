package config

import (
	"crypto/rand"
	"time"
)

// randRead 抽取出来是为了让 NewID 保持无依赖、好测试。
func randRead(p []byte) (int, error) { return rand.Read(p) }

func nowNano() int64 { return time.Now().UnixNano() }

func nowTime() time.Time { return time.Now() }

// LogTimeLayout* 是"日志行首时间前缀"的三档格式（补零、`/` 分隔、24 小时制）。
//
// 三档而不是一个固定格式：日志是**按时间滚动看**的，最近几小时的行写成
// "12:08:14"最省地方，而昨天的行只给时刻就完全看不出是哪天。
const (
	LogTimeLayoutToday    = "15:04:05"
	LogTimeLayoutThisYear = "01/02 15:04:05"
	LogTimeLayoutOlder    = "2006/01/02 15:04:05"
)

// FormatLogTime 把 t 格式化成日志行首的时间前缀，**按"离现在多远"分三档**：
//
//	t 与 now 同一天            → HH:MM:SS           （今天，最常见的行）
//	t 与 now 同年、但不是同一天 → mm/dd HH:MM:SS
//	t 与 now 不同年            → yyyy/mm/dd HH:MM:SS
//
// 【为什么 now 要当参数】想要"今天"这个判断，函数里就必须知道"现在"。
// 把它做成参数而不是在函数里取 time.Now()：唯一目的就是让三档边界
// （今天 / 今年非今天 / 跨年）能在测试里被钉死 —— 否则只能靠"半夜跑测试"
// 去碰运气。生产调用方传 nowTime()（见 app.Logf）。
//
// 【为什么用本地时区】用户看的是自己墙上的钟。用 UTC 的话，东八区的人在
// 早上 8 点之前看到的全是"昨天"的时间，日期档还会莫名其妙往前跳一天。
// time.Time 自带的日期分解（Year/Month/Day）本来就按 t 自己的 Location 走，
// 所以这里什么时区都不用显式指定 —— 传进来的时间是什么区，就按什么区显示。
func FormatLogTime(t, now time.Time) string {
	y1, m1, d1 := t.Date()
	y2, m2, d2 := now.Date()
	switch {
	// 注意：date 里这三个值都是时区相关的，必须用 Date() 而不是 UTC() 之后再取，
	// 否则"今天"的判据会变成 UTC 的今天（东八区深夜那几小时会集体错档）。
	case y1 == y2 && m1 == m2 && d1 == d2:
		return t.Format(LogTimeLayoutToday)
	case y1 == y2:
		return t.Format(LogTimeLayoutThisYear)
	default:
		return t.Format(LogTimeLayoutOlder)
	}
}

// logTimeFieldWidth 时间戳字段的固定宽度 = 最长那档（yyyy/mm/dd HH:MM:SS，19 字符）。
const logTimeFieldWidth = len("2006/01/02 15:04:05")

// logTimePadding 用来把短时间戳补到固定宽度的空格（够长即可，切片取用）。
const logTimePadding = "                   "

// LogTimePrefix 是日志行首的完整前缀（时间戳补齐到固定宽度 + 一个分隔空格）。
//
// 【为什么要这一层】调用方只需要 "前缀 + 正文" 拼在一起，不该各自决定
// "时间与正文之间隔几个空格"—— 多一处拼接就多一处不一致。
func LogTimePrefix(t, now time.Time) string {
	// 时间戳后面固定留 4 个空格（使用者要求把原来 12 个收窄到三分之一：看着太浪费）。
	//
	// 【代价要知道】原来是"补齐到 19 字符的固定字段"，所以三档格式（8 / 14 / 19）
	// 的正文起始列都一样；改成固定 4 个空格后，今天的行正文从第 12 列开始、
	// 更早的行会更靠右（14 / 19 + 4）。日常看的都是今天的行，所以按最常见的这一档对齐：
	// 前端日志行的悬挂缩进取 12ch（见 styles.css），换行续行才对得上。
	return FormatLogTime(t, now) + "    "
}
