// Command desktop 是 PicoHop 的图形界面入口（Wails v3 + Vue 3）。
//
// 界面层的职责边界很清晰：它只通过 API（见 api.go）与后端交互，
// 不直接碰 proxy / engine / config 这些包 —— 协议知识只存在于后端一处。
//
// # 从 v2 迁到 v3 的要点
//
// v2 是"单窗口 + 声明式"：一个 wails.Run(options.App{...}) 把应用、那唯一一个窗口、
// 事件循环全包在一起，没有创建第二个窗口的 API。v3 改成过程式：
// application.New() → app.Window.NewWithOptions(...) → app.Run()，
// 窗口变成一等对象，要几个开几个 —— 这是"对话框能飘到主窗口之外"的前提。
//
// 另外两处容易踩的差别：
//   - v3 的前端桥是 npm 包 @wailsio/runtime（Call.ByName / Events.On），
//     不再有 v2 那种 window.go.main.API.* 的全局对象。
//   - 构建不需要 wails3 CLI / Taskfile：官方 Windows 任务真正的命令就是一条 go build
//     （带 production 标签），见 scripts/build.ps1。
package main

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"github.com/murongruolan/picohop/internal/config"

	// 注册两种出口实现（proxy 通过注册函数解耦，见各自的 register.go）
	_ "github.com/murongruolan/picohop/internal/engine"
	_ "github.com/murongruolan/picohop/internal/wgproxy"
)

//go:embed all:frontend/dist
var assets embed.FS

// 【图标一律嵌进二进制】托盘是"关窗后仍然活着"的那部分，图标要是去读磁盘文件，
// 改天文件不在就变成空白托盘，很难查。三种底色的托盘图标与窗口图标分别在：
//   tray_icons_windows.go（ICO：Windows 托盘链路认 ICO）
//   tray_icons_other.go  （PNG：macOS 菜单栏 / Linux 指示器）

// 主窗口的名字。托盘菜单与全局快捷键都靠它把窗口找回来。
const mainWindowName = "main"

func main() {
	// 【开发期自测用】-open <对话框名> 让界面启动后直接把某个面板打开。
	//
	// 存在的意义：要检查对话框的排版就得真的打开它，而"模拟鼠标点击"这种
	// 自动化手段会去动用户的鼠标、甚至在焦点丢失时点到别的程序上（实测踩过）。
	// 用这个参数让界面自己打开面板，是纯只读、零副作用的做法。
	//
	// 取值：addnode / edit / settings / import / logs / share / portonly /
	//       contextmenu / notify / columns / enterkey / resize / dialogdrag
	//
	// 【安全】收紧数据目录的权限，必须在 application.New 之前：
	// WebView2 的用户数据目录（data\webview）是在那一步里创建/打开的，
	// 先把 data\ 收紧，它才会继承到"当前用户 + Administrators + SYSTEM"，
	// 而不是继承盘符根目录那条 Authenticated Users（同机任何本地用户可读写）。
	// 失败不阻断启动（数据目录可能落在没有 NTFS ACL 的分区上），但要说清楚。
	// 详见 internal/config/datadir.go 的 EnsureDataDir。
	if err := config.EnsureDataDir(); err != nil {
		fmt.Fprintf(os.Stderr, "警告：数据目录权限没能收紧（%v），其他本地用户可能读到里面的凭据\n", err)
	}

	api := NewAPI(parseBootFlag("open"))
	notif := notifications.New()

	// mainWin 先声明：单实例回调在 application.New 时就注册了，但窗口是后面才建的，
	// 回调里只能引用这个变量（闭包捕获的是变量本身，回调真正触发时它已经被赋值）。
	var mainWin *application.WebviewWindow
	wapp := application.New(application.Options{
		Name:        "PicoHop",
		Description: "链式代理",

		// 单实例：已经有程序在跑时，第二次启动不再开新进程，而是把已有窗口叫到前台。
		//
		// 【为什么必须有】每个节点都占着一个固定的本地端口。用户把窗口收进托盘后又双击
		// 一次图标，若放任开出第二个实例，两边会抢同一批端口 —— 后启动的那个一半节点起不来，
		// 而用户看到的现象是"两个窗口都开着，但有些节点莫名其妙失败"。这里直接唤起旧窗口，
		// 比弹一句"程序已在运行"省事得多。
		SingleInstance: &application.SingleInstanceOptions{
			// 带上可执行文件名：开发版（PicoHopDev.exe）与正式版互不干扰。
			UniqueID: singleInstanceID(),
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				if mainWin == nil {
					return
				}
				// Show 管"收进托盘"，UnMinimise 管"最小化"，Focus 提到前台。
				mainWin.Show()
				mainWin.UnMinimise()
				mainWin.Focus()
				// 只调 Focus，Windows 不保证把它压到其它窗口之上（尤其用户正在别的程序里操作时），
				// 所以短暂顶置一下再取消：一定跳到眼前，又不会一直霸占最上层。
				mainWin.SetAlwaysOnTop(true)
				time.AfterFunc(700*time.Millisecond, func() { mainWin.SetAlwaysOnTop(false) })
			},
		},
		Services: []application.Service{
			// API 走 ServiceStartup/ServiceShutdown 钩子（见 api.go）
			application.NewService(api),
			// 系统通知：后端在"节点掉线""已收进托盘"这类场景下发真正的 Windows 通知
			application.NewService(notif),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Windows: application.WindowsOptions{
			// WebView2 的浏览器配置目录默认落在 %APPDATA%\<程序名>，那是项目目录之外。
			// 本项目的规矩是"一切都在 <仓库根> 内"，所以显式指到数据目录下。
			// 顺带的好处：清数据时删掉 data\ 就够了，不会在用户漫游配置里留残留。
			WebviewUserDataPath: filepath.Join(config.DataDir(), "webview"),
			// Prefer a smaller V8 heap and avoid GPU surface caches for the desktop table.
			AdditionalBrowserArgs: []string{"--js-flags=--optimize-for-size", "--disable-gpu"},

			// 关掉"最后一个窗口关闭就退出"：这是托盘常驻的前提。
			// 真正的退出走托盘菜单的"退出"，或者界面上的退出按钮（api.Quit）。
			DisableQuitOnLastWindowClosed: true,
		},
	})
	api.attach(wapp, notif)

	// 刻意做成中等尺寸：这是个"看一眼、点两下"的工具，
	// 摊满整个屏幕反而难用。信息密度靠列表的列显示来控制。
	mainWin = wapp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             mainWindowName,
		Title:            mainWindowTitle,
		Width:            1180,
		Height:           740,
		MinWidth:         920,
		MinHeight:        580,
		BackgroundColour: application.NewRGB(20, 22, 28),
		URL:              "/",
		Windows: application.WindowsWindow{
			// 标题栏明暗跟着设置的初始值走。运行期再改主题由 api.SetWindowTheme
			// 直接调 Win32 的 DwmSetWindowAttribute 处理（v3 没有运行期 setter）。
			Theme: api.initialWindowTheme(),
			// 保留系统自带的窗口阴影与圆角。
			// 不要透明/亚克力：会让 Element Plus 的暗色主题发灰、文字发虚。
			DisableFramelessWindowDecorations: false,
		},
		// Linux 的窗口图标只能这样给（v3 只在 LinuxWindow 上有 Icon 字段）。
		// Windows 的窗口/任务栏图标来自 exe 的 RT_GROUP_ICON 资源（desktop\rsrc_windows_amd64.syso，
		// 见 tray_icons_windows.go 的说明）；macOS 的标题栏不放图标，Dock 用 .app 里的 icons.icns。
		Linux: application.LinuxWindow{Icon: windowIcon},
	})
	api.setMainWindow(mainWin)

	// Release startup allocations once, then only after sustained backgrounding.
	// Do not trim the working set: the forwarding code must remain resident.
	var pending atomic.Bool
	reclaim := func(_ *application.WindowEvent) {
		if pending.CompareAndSwap(false, true) {
			time.AfterFunc(5*time.Second, func() {
				defer pending.Store(false)
				if mainWin.IsMinimised() || !mainWin.IsVisible() {
					debug.FreeOSMemory()
				}
			})
		}
	}
	mainWin.OnWindowEvent(events.Common.WindowHide, reclaim)
	mainWin.OnWindowEvent(events.Common.WindowMinimise, reclaim)
	time.AfterFunc(8*time.Second, debug.FreeOSMemory)

	// 点右上角的 × 不退出，而是收进托盘 —— 代理是要常驻的，
	// 手一抖关掉窗口导致代理断掉、还找不到程序去哪儿了，是最糟的体验。
	mainWin.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		e.Cancel()
		api.minimiseToTray()
	})

	setupTray(wapp, api)
	setupGlobalShortcuts(api)

	if err := wapp.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "启动失败: %v\n", err)
		os.Exit(1)
	}
}

// setupTray 建立托盘图标与菜单。
//
// 菜单里的"激活/停止"是直接调 API 的（托盘回调在主线程，API 自己带锁），
// 这样不依赖界面是否打开。
func setupTray(wapp *application.App, api *API) {
	tray := wapp.SystemTray.New()
	// 句柄登记到 API：全局代理模式开/关时要换图标（映射见 tray_state.go）。
	// 此刻后端还没起来、读不到设置，所以先按"普通"画；启动收尾会 refreshTrayMode 纠正。
	api.setTray(tray, trayModeNormal)
	tray.SetTooltip("PicoHop")

	menu := application.NewMenu()
	menu.Add("显示主窗口").OnClick(func(*application.Context) {
		api.ShowWindow()
	})
	menu.AddSeparator()
	menu.Add("激活全部节点").OnClick(func(*application.Context) {
		if err := api.ActivateAll(); err != nil {
			api.Errorf("激活失败：%v", err)
		}
	})
	menu.Add("停止全部节点").OnClick(func(*application.Context) {
		if err := api.DeactivateAll(); err != nil {
			api.Errorf("停止失败：%v", err)
		}
	})
	menu.AddSeparator()
	// 「全局代理模式」：勾选态 = 系统代理是否已指向全局节点。
	// 后端早就具备这个能力（含先备份、退出还原、启动自愈），此前只有自测入口能触发。
	api.setupProxyMenuItem(menu)
	menu.Add("复制本地代理地址").OnClick(func(*application.Context) {
		api.CopyFirstLocalAddress()
	})
	menu.AddSeparator()
	menu.Add("退出 PicoHop").OnClick(func(*application.Context) {
		api.Quit()
	})
	tray.SetMenu(menu)

	// 左键单击托盘 = 显示窗口（Windows 上最常见的预期）
	tray.OnClick(func() { api.ShowWindow() })
	tray.Run()
	// Run 返回即表示托盘已经建起来（失败会在这里之前就 panic/报错）。
	// 记下来是为了能在日志里核实 —— GUI 版没有控制台，不记就等于查不到。
	api.trayReady = true
	// 图标字节数由 setTray 记在 API 上（托盘图标会随全局代理模式切换，见 tray_state.go）。
}

// setupGlobalShortcuts 首次按配置注册全局快捷键。
//
// 组合键本身是**可配置的**（设置 → 快捷键），这里只负责在启动时应用一次；
// 之后用户改绑定走 SaveSettings → API.ApplyShortcuts。
//
// 注册失败（被别的程序占用是最常见的）只记日志 + 提示一次，不打断启动 ——
// 快捷键是锦上添花，不该让主功能起不来。
func setupGlobalShortcuts(api *API) {
	list := api.ApplyShortcuts()
	for _, st := range list {
		if st.Accel == "" {
			continue
		}
		if st.OK {
			api.shortcutOK = append(api.shortcutOK, fmt.Sprintf("%s（%s）", st.Accel, st.Label))
			continue
		}
		api.shortcutFail = append(api.shortcutFail,
			fmt.Sprintf("注册全局快捷键 %s（%s）失败：%s", st.Accel, st.Label, st.Message))
	}
}

// parseBootFlag 读取 "-name value" 或 "-name=value" 形式的启动参数。
func parseBootFlag(name string) string {
	args := os.Args[1:]
	short := "-" + name
	long := "--" + name
	for i, a := range args {
		if a == short || a == long {
			if i+1 < len(args) {
				return args[i+1]
			}
			return ""
		}
		if v, ok := strings.CutPrefix(a, short+"="); ok {
			return v
		}
		if v, ok := strings.CutPrefix(a, long+"="); ok {
			return v
		}
	}
	return ""
}
