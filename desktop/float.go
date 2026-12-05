package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/murongruolan/picohop/internal/app"
)

const floatReadyTimeout = 12 * time.Second

type floatResult struct {
	value string
	err   error
}

type floatSession struct {
	id, kind, payload string
	started           time.Time
	mu                sync.Mutex
	window            application.Window
	ready, painted    bool
	saving            bool
	closing           atomic.Bool
	timer             *time.Timer
	result            chan floatResult
}

type floatSessions struct {
	mu      sync.Mutex
	current *floatSession
	next    uint64
	closed  bool
	last    floatBounds
}

var floatSizes = map[string][2]int{"node": {1060, 720}}

type floatBounds struct{ x, y, width, height int }

func clampFloatBounds(b, area floatBounds) floatBounds {
	b.width = min(max(560, b.width), area.width)
	b.height = min(max(360, b.height), area.height)
	b.x = max(area.x, min(b.x, area.x+area.width-b.width))
	b.y = max(area.y, min(b.y, area.y+area.height-b.height))
	return b
}

// Take the session lock on the UI thread, never while waiting for that thread.
// Wails also invokes ServiceShutdown there; the opposite order can deadlock
// when shutdown overlaps a window creation, show or close.
func (a *API) withFloat(s *floatSession, fn func()) {
	run := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		fn()
	}
	if a.wapp != nil {
		application.InvokeSync(run)
	} else {
		run()
	}
}

func (a *API) beginFloat(kind, payload string) (*floatSession, error) {
	a.floats.mu.Lock()
	defer a.floats.mu.Unlock()
	if a.floats.closed {
		return nil, fmt.Errorf("应用正在退出")
	}
	if a.floats.current != nil {
		return a.floats.current, fmt.Errorf("已经有一个浮动对话框打开了")
	}
	a.floats.next++
	s := &floatSession{
		id: strconv.FormatUint(a.floats.next, 10), kind: kind, payload: payload,
		started: time.Now(), result: make(chan floatResult, 1),
	}
	a.floats.current = s
	return s, nil
}

func (a *API) findFloat(id string) (*floatSession, error) {
	a.floats.mu.Lock()
	defer a.floats.mu.Unlock()
	s := a.floats.current
	if s == nil || id == "" || s.id != id || s.closing.Load() {
		return nil, fmt.Errorf("编辑窗口会话已结束，请重新打开")
	}
	return s, nil
}

// OpenFloatDialog waits for this window's result, not for a global next window.
func (a *API) OpenFloatDialog(kind, payloadJSON, devOpen string) (string, error) {
	if a.wapp == nil {
		return "", fmt.Errorf("应用尚未就绪")
	}
	size, ok := floatSizes[kind]
	if !ok {
		return "", fmt.Errorf("不支持的浮动对话框类型：%s", kind)
	}
	if payloadJSON == "" {
		payloadJSON = "{}"
	}
	if len(payloadJSON) > 1<<20 || !json.Valid([]byte(payloadJSON)) {
		return "", fmt.Errorf("编辑窗口初始数据无效")
	}
	s, err := a.beginFloat(kind, payloadJSON)
	if err != nil {
		if s != nil {
			a.withFloat(s, func() {
				if s.ready && !s.closing.Load() && s.window != nil {
					s.window.Show()
					s.window.Focus()
				}
			})
		}
		return "", err
	}

	a.withFloat(s, func() {
		if s.closing.Load() {
			return
		}
		b := a.floatGeometry(size[0], size[1])
		win := a.wapp.Window.NewWithOptions(application.WebviewWindowOptions{
			Name: "float-" + kind + "-" + s.id, Title: mainWindowTitle + " · 添加 / 编辑节点",
			Width: b.width, Height: b.height, MinWidth: 560, MinHeight: 360,
			Hidden: true, Frameless: true, InitialPosition: application.WindowXY, X: b.x, Y: b.y,
			BackgroundColour: application.NewRGB(20, 22, 28),
			URL:              floatURL(kind, s.id, devOpen),
			Windows: application.WindowsWindow{
				Theme: a.initialWindowTheme(), DisableFramelessWindowDecorations: false,
			},
		})
		s.window = win
		win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
			if s.closing.Load() {
				return
			}
			e.Cancel()
			go a.cancelFloat(s)
		})
		s.timer = time.AfterFunc(floatReadyTimeout, func() { a.expireFloat(s) })
	})
	r := <-s.result
	return r.value, r.err
}

type FloatContext struct {
	Payload       string                  `json:"payload"`
	Meta          MetaView                `json:"meta"`
	Theme         string                  `json:"theme"`
	FrontDesc     string                  `json:"frontDesc"`
	Nodes         []app.NodeView          `json:"nodes"`
	Subscriptions []app.SubscriptionsView `json:"subscriptions"`
}

// One bootstrap round trip, without stats, logs, testing state or full settings.
func (a *API) GetFloatContext(id string) (FloatContext, error) {
	s, err := a.findFloat(id)
	if err != nil {
		return FloatContext{}, err
	}
	if a.app == nil {
		return FloatContext{}, fmt.Errorf("后端尚未就绪")
	}
	c := FloatContext{
		Payload: s.payload, Meta: a.GetMeta(), Theme: a.app.Settings().Theme,
		FrontDesc: a.app.Front().Describe(), Nodes: a.GetNodes(), Subscriptions: a.GetSubscriptions(),
	}
	if _, err := a.findFloat(id); err != nil {
		return FloatContext{}, err
	}
	return c, nil
}

// Ready is sent after the form's async initialization and Vue DOM update.
func (a *API) ReadyFloatDialog(id string) error {
	s, err := a.findFloat(id)
	if err != nil {
		return err
	}
	a.withFloat(s, func() {
		if s.closing.Load() || s.window == nil {
			err = fmt.Errorf("编辑窗口已关闭")
			return
		}
		if s.ready {
			return
		}
		if a.mainWin != nil {
			child, owner := uintptr(s.window.NativeWindow()), uintptr(a.mainWin.NativeWindow())
			if child != 0 && owner != 0 && !setWindowOwner(child, owner) {
				a.logf("浮动窗口设为附属窗口失败")
			}
		}
		s.ready = true
		if s.timer != nil {
			s.timer.Stop()
		}
		s.window.Show()
		s.window.Focus()
		a.Emit("cp:floatReady", id)
		a.logf("浮动窗口：创建 → 表单就绪并显示 %dms", time.Since(s.started).Milliseconds())
	})
	return err
}

func (a *API) FloatPainted(id string) {
	s, err := a.findFloat(id)
	if err != nil {
		return
	}
	a.withFloat(s, func() {
		if s.ready && !s.painted && !s.closing.Load() {
			s.painted = true
			a.logf("浮动窗口：创建 → 可见帧回调 %dms", time.Since(s.started).Milliseconds())
		}
	})
}

func (a *API) SubmitFloatDialog(id, resultJSON string) error {
	s, err := a.findFloat(id)
	if err != nil {
		return err
	}
	a.completeFloat(s, resultJSON, nil)
	return nil
}

// Native close (including Alt+F4) must not interrupt a multi-step save.
func (a *API) SetFloatSaving(id string, saving bool) error {
	s, err := a.findFloat(id)
	if err != nil {
		return err
	}
	a.withFloat(s, func() {
		if s.closing.Load() || !s.ready {
			err = fmt.Errorf("编辑窗口尚未就绪或已关闭")
			return
		}
		s.saving = saving
	})
	return err
}

func (a *API) cancelFloat(s *floatSession) {
	a.withFloat(s, func() {
		if s.saving || s.closing.Load() {
			return
		}
		if s.ready {
			// Ask the live form, not an asynchronously cached dirty bit. This also
			// covers Alt+F4 immediately after typing. App shutdown bypasses it.
			a.Emit("cp:floatCloseRequested", s.id)
			return
		}
		a.finishFloatLocked(s, "", nil)
	})
}

func (a *API) FailFloatDialog(id string) {
	s, err := a.findFloat(id)
	if err != nil {
		return
	}
	a.withFloat(s, func() {
		if !s.ready {
			a.finishFloatLocked(s, "", fmt.Errorf("编辑窗口初始化失败，请重试"))
		}
	})
}

func (a *API) expireFloat(s *floatSession) {
	a.withFloat(s, func() {
		if !s.ready {
			a.finishFloatLocked(s, "", fmt.Errorf("编辑窗口初始化超时，请重试"))
		}
	})
}

func (a *API) completeFloat(s *floatSession, result string, err error) {
	a.withFloat(s, func() { a.finishFloatLocked(s, result, err) })
}

func (a *API) finishFloatLocked(s *floatSession, result string, err error) {
	if s.closing.Swap(true) {
		return
	}
	if s.timer != nil {
		s.timer.Stop()
	}
	if s.window != nil {
		if s.ready {
			x, y := s.window.Position()
			w, h := s.window.Size()
			if w >= 560 && h >= 360 {
				a.floats.mu.Lock()
				a.floats.last = floatBounds{x, y, w, h}
				a.floats.mu.Unlock()
			}
		}
		// Hide the populated form before releasing its controller, avoiding a
		// blank last frame. Never terminate shared WebView browser processes.
		s.window.Hide()
		s.window.Close()
		s.window = nil
	}
	a.floats.mu.Lock()
	if a.floats.current == s {
		a.floats.current = nil
	}
	a.floats.mu.Unlock()
	s.result <- floatResult{result, err}
}

func (a *API) closeFloatDialogs() {
	a.floats.mu.Lock()
	a.floats.closed = true
	s := a.floats.current
	a.floats.mu.Unlock()
	if s != nil {
		a.completeFloat(s, "", fmt.Errorf("应用正在退出"))
	}
}

func floatURL(kind, id, devOpen string) string {
	q := url.Values{"float": {kind}, "session": {id}}
	if devOpen != "" {
		q.Set("devopen", devOpen)
	}
	return "/?" + q.Encode()
}

// Geometry is session-local UI state; no node data or config writes are involved.
func (a *API) floatGeometry(w, h int) floatBounds {
	x, y := 240, 180
	if a.mainWin != nil {
		mx, my := a.mainWin.Position()
		mw, mh := a.mainWin.Size()
		if mw > 0 && mh > 0 {
			x, y = mx+(mw-w)/2, my+(mh-h)/2
		} else if mx != 0 || my != 0 {
			x, y = mx+80, my+60
		}
	}
	a.floats.mu.Lock()
	b := a.floats.last
	a.floats.mu.Unlock()
	if b.width == 0 {
		b = floatBounds{x, y, w, h}
	}
	if a.wapp == nil {
		return b
	}
	s := a.wapp.Screen.GetPrimary()
	for _, screen := range a.wapp.Screen.GetAll() {
		wa := screen.WorkArea
		cx, cy := b.x+b.width/2, b.y+b.height/2
		if cx >= wa.X && cx < wa.X+wa.Width && cy >= wa.Y && cy < wa.Y+wa.Height {
			s = screen
			break
		}
	}
	if s == nil || s.WorkArea.Width <= 0 || s.WorkArea.Height <= 0 {
		return b
	}
	wa := s.WorkArea
	return clampFloatBounds(b, floatBounds{wa.X, wa.Y, wa.Width, wa.Height})
}

func (a *API) FloatWindowBounds() map[string]int {
	a.floats.mu.Lock()
	s := a.floats.current
	a.floats.mu.Unlock()
	if s == nil {
		return map[string]int{}
	}
	bounds := map[string]int{}
	a.withFloat(s, func() {
		if s.window != nil {
			x, y := s.window.Position()
			w, h := s.window.Size()
			bounds = map[string]int{"x": x, "y": y, "width": w, "height": h}
		}
	})
	return bounds
}

func (a *API) MainWindowBounds() map[string]int {
	if a.mainWin == nil {
		return map[string]int{}
	}
	x, y := a.mainWin.Position()
	w, h := a.mainWin.Size()
	return map[string]int{"x": x, "y": y, "width": w, "height": h}
}

func (a *API) MoveFloatWindow(x, y int) bool {
	a.floats.mu.Lock()
	s := a.floats.current
	a.floats.mu.Unlock()
	if s == nil {
		return false
	}
	moved := false
	a.withFloat(s, func() {
		if s.window != nil {
			s.window.SetPosition(x, y)
			moved = true
		}
	})
	return moved
}
