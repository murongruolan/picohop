package app

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

// TestLogfPutsLocalTimePrefixOnSameString 钉死"时间前缀加在 App.Logf 这一层"。
//
// 三条断言对应这一层必须同时满足的三件事（任何一条漏了都会让使用者看到两样的日志）：
//  1. 广播给界面的那个字符串（EventLog）带前缀；
//  2. Logs()（界面打开日志面板时拉的那份）带前缀，且与事件里逐字节相同；
//  3. 落盘到 data\picohop.log 的那一行也带**同一个**前缀 —— 用户对着界面上某一行
//     去文件里搜，必须搜得到。
func TestLogfPutsLocalTimePrefixOnSameString(t *testing.T) {
	a := newTestApp(t, nil, config.Front{})

	// 把"现在"固定住：三档格式的结论就与真实时钟无关了。
	fixed := time.Date(2026, 10, 25, 12, 8, 14, 0, time.Local)
	oldTimeNow := timeNow
	timeNow = func() time.Time { return fixed }
	t.Cleanup(func() { timeNow = oldTimeNow })

	var events []string
	unsub := a.Subscribe(func(e Event) {
		if e.Kind == EventLog {
			events = append(events, e.Text)
		}
	})
	defer unsub()

	a.Logf("「测试节点」已启动")

	wantLine := "12:08:14 「测试节点」已启动"
	if len(events) != 1 || events[0] != wantLine {
		t.Fatalf("事件里的日志行 = %q，期望 %q", events, wantLine)
	}

	snap := a.Logs()
	if len(snap) == 0 || snap[len(snap)-1] != wantLine {
		t.Fatalf("Logs() 最后一行 = %q，期望 %q", snap, wantLine)
	}

	// 落盘：日志文件是 O_APPEND 打开的，读完要能同时看见这一行，
	// 并且行首**只有**我们这一个时间戳（不能再叠一个 log 包自带的日期）。
	raw, err := os.ReadFile(config.LogPath())
	if err != nil {
		t.Fatalf("读日志文件失败：%v", err)
	}
	text := string(raw)
	if !strings.Contains(text, wantLine) {
		t.Fatalf("日志文件里没有 %q，实际内容：\n%s", wantLine, text)
	}
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		if !strings.HasPrefix(line, "12:08:14 ") {
			t.Fatalf("日志文件里这一行没有以时间戳开头（可能叠了第二个时间戳）：%q", line)
		}
	}
}

// TestLogfTimestampIsComputedWhenTheLineIsWritten 锁死"行首时间戳是**写这一行的
// 那一刻**算出来的"，而不是"启动时算一次、之后复用"。
//
// 【怎么证】不用去拨真实时钟：把本包的 timeNow 换成一个可控读数，三段日志分别
// 在三个**互不相干**的时刻写下（当天 12:00:00 → 第二天 09:30:00 → 隔年 03:04:05）。
// 三行的前缀各不相同，就说明每一行的前缀都是"写它的那一刻"现算的；
// 若实现改成"启动时算一次、之后一直复用"，后两行就会跟第一行完全一样。
// （"某一行的档位看的是写它那一刻"这一条由 internal/config 的
//
//	FormatLogTime 三档用例覆盖，那里能让日志时刻与参照时刻指向不同的一天。）
func TestLogfTimestampIsComputedWhenTheLineIsWritten(t *testing.T) {
	a := newTestApp(t, nil, config.Front{})

	oldTimeNow := timeNow
	var writtenAt = time.Date(2026, 10, 25, 12, 0, 0, 0, time.Local)
	timeNow = func() time.Time { return writtenAt }
	t.Cleanup(func() { timeNow = oldTimeNow })

	a.Logf("第一段")
	writtenAt = time.Date(2026, 10, 26, 9, 30, 0, 0, time.Local)
	a.Logf("第二段")
	writtenAt = time.Date(2027, 1, 2, 3, 4, 5, 0, time.Local)
	a.Logf("第三段")

	snap := a.Logs()
	want := []string{
		// 每一行的档位都是"写它的那一刻"定的：三段各自都是当时的"今天"。
		// 前缀形态是"时间戳 + 1 个空格"（对齐宽度由界面按当前行集合算，见
		// internal/config 的 LogTimePrefix 注释）。
		"12:00:00" + " " + "第一段",
		"09:30:00 第二段",
		"03:04:05 第三段",
	}
	if len(snap) != len(want) {
		t.Fatalf("应当有 %d 行日志，实际 %d 行：%q", len(want), len(snap), snap)
	}
	for i := range want {
		if snap[i] != want[i] {
			t.Fatalf("第 %d 行 = %q，期望 %q", i+1, snap[i], want[i])
		}
	}
}
