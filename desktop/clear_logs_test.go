//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/murongruolan/picohop/internal/app"
	"github.com/murongruolan/picohop/internal/config"
)

// TestClearLogsClearsPanelButKeepsFile 钉死 ClearLogs 这个接口的两半：
//
//	界面那份（内存环形缓冲）被清空 —— 下一次 GetLogs 必须返回空；
//	data\picohop.log **原封不动** —— 它是出问题后要拿去查的取证材料。
//
// 【为什么要在这里再测一遍】internal/app 里已经测过 App.ClearLogs 的语义；
// 这里测的是**绑定层**：前端拿到的是 API.ClearLogs / API.GetLogs，
// 只要这一层接错（比如误接成删文件、或者清完没让 GetLogs 看到），
// 底层测得再对也没用。
func TestClearLogsClearsPanelButKeepsFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PICOHOP_DATA_DIR", dir)

	inst, err := app.New(config.ConfigPath())
	if err != nil {
		t.Fatalf("创建应用失败：%v", err)
	}
	t.Cleanup(inst.Close)

	api := &API{app: inst}

	// 先制造几行日志（Logf 同时写文件与内存）。
	for _, s := range []string{"第一行", "第二行", "第三行"} {
		inst.Logf("%s", s)
	}
	before := api.GetLogs()
	if len(before) == 0 {
		t.Fatal("前置条件不成立：GetLogs 应当能拿到刚写的日志")
	}

	logPath := filepath.Join(dir, "picohop.log")
	rawBefore, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("读日志文件失败：%v", err)
	}

	if err := api.ClearLogs(); err != nil {
		t.Fatalf("ClearLogs 失败：%v", err)
	}

	if got := api.GetLogs(); len(got) != 0 {
		t.Fatalf("ClearLogs 之后 GetLogs 应当是空的，实际 %d 行：%v", len(got), got)
	}

	rawAfter, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ClearLogs 不该删除日志文件：%v", err)
	}
	if string(rawBefore) != string(rawAfter) {
		t.Fatalf("ClearLogs 不该改动日志文件：改前 %d 字节、改后 %d 字节", len(rawBefore), len(rawAfter))
	}
	if !strings.Contains(string(rawAfter), "第三行") {
		t.Fatal("日志文件里的历史内容丢了")
	}

	// 清空之后还能继续记（否则界面日志就"死"了）。
	inst.Logf("清空之后")
	after := api.GetLogs()
	if len(after) != 1 || !strings.Contains(after[0], "清空之后") {
		t.Fatalf("清空后应当只剩新写的那行，实际：%v", after)
	}
}

// TestClearLogsWithoutAppReturnsErrNoApp 守约定：应用还没就绪时返回 errNoApp
// （与 desktop 里其它接口同一套错误，前端不用为它写特例）。
func TestClearLogsWithoutAppReturnsErrNoApp(t *testing.T) {
	api := &API{}
	if err := api.ClearLogs(); err != errNoApp {
		t.Fatalf("app 为 nil 时应返回 errNoApp，实际 %v", err)
	}
}
