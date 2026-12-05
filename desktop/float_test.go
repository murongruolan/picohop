//go:build windows

package main

import (
	"bytes"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/murongruolan/picohop/internal/app"
	"github.com/murongruolan/picohop/internal/config"
)

type testFloatWindow struct {
	application.Window
	calls []string
}

func (w *testFloatWindow) Show() application.Window { w.calls = append(w.calls, "show"); return w }
func (w *testFloatWindow) Focus()                   { w.calls = append(w.calls, "focus") }
func (w *testFloatWindow) Hide() application.Window { w.calls = append(w.calls, "hide"); return w }
func (w *testFloatWindow) Close()                   { w.calls = append(w.calls, "close") }
func (w *testFloatWindow) Position() (int, int)     { return 40, 60 }
func (w *testFloatWindow) Size() (int, int)         { return 960, 720 }

func newTestFloat(t *testing.T, a *API) (*floatSession, *testFloatWindow) {
	t.Helper()
	s, err := a.beginFloat("node", `{"mode":"add"}`)
	if err != nil {
		t.Fatal(err)
	}
	w := &testFloatWindow{}
	s.window = w
	t.Cleanup(func() { a.completeFloat(s, "", nil) })
	return s, w
}

func floatResultForTest(t *testing.T, s *floatSession) floatResult {
	t.Helper()
	select {
	case r := <-s.result:
		return r
	case <-time.After(time.Second):
		t.Fatal("window result not delivered")
		return floatResult{}
	}
}

func TestFloatReadyCloseAndStaleCallbacks(t *testing.T) {
	a := &API{}
	s, w := newTestFloat(t, a)
	if current, err := a.beginFloat("node", "{}"); err == nil || current != s {
		t.Fatal("duplicate session accepted")
	}
	if err := a.ReadyFloatDialog(s.id); err != nil {
		t.Fatal(err)
	}
	if err := a.ReadyFloatDialog(s.id); err != nil {
		t.Fatal(err)
	}
	a.expireFloat(s)
	if s.closing.Load() {
		t.Fatal("ready session timed out")
	}
	if err := a.SubmitFloatDialog(s.id, `{"submitted":true}`); err != nil {
		t.Fatal(err)
	}
	if r := floatResultForTest(t, s); r.err != nil || r.value != `{"submitted":true}` {
		t.Fatalf("result: %+v", r)
	}
	if got := w.calls; len(got) != 4 || got[0] != "show" || got[1] != "focus" || got[2] != "hide" || got[3] != "close" {
		t.Fatalf("calls: %v", got)
	}
	if s.window != nil {
		t.Fatal("closed window retained")
	}
	next, nw := newTestFloat(t, a)
	a.completeFloat(s, "late", nil)
	a.FailFloatDialog(s.id)
	a.FloatPainted(s.id)
	if err := a.ReadyFloatDialog(s.id); err == nil {
		t.Fatal("stale ready accepted")
	}
	if err := a.SubmitFloatDialog(s.id, "late"); err == nil {
		t.Fatal("stale submit accepted")
	}
	if next.id == s.id || next.closing.Load() || len(nw.calls) != 0 {
		t.Fatal("late callback affected new session")
	}
	if len(w.calls) != 4 || len(s.result) != 0 {
		t.Fatal("closed twice")
	}
}

func TestFloatFailureTimeoutAndShutdown(t *testing.T) {
	for _, reason := range []string{"timeout", "failure", "shutdown", "native"} {
		t.Run(reason, func(t *testing.T) {
			a := &API{}
			s, w := newTestFloat(t, a)
			switch reason {
			case "timeout":
				a.expireFloat(s)
			case "failure":
				a.FailFloatDialog(s.id)
			case "shutdown":
				a.closeFloatDialogs()
			case "native":
				a.cancelFloat(s)
			}
			r := floatResultForTest(t, s)
			if (r.err != nil) != (reason != "native") {
				t.Fatalf("result: %+v", r)
			}
			if len(w.calls) != 2 || w.calls[0] != "hide" || w.calls[1] != "close" {
				t.Fatalf("calls: %v", w.calls)
			}
			if _, err := a.beginFloat("node", "{}"); (err != nil) != (reason == "shutdown") {
				t.Fatalf("reopen: %v", err)
			}
		})
	}
}

func TestFloatNativeCloseDoesNotInterruptSave(t *testing.T) {
	a := &API{}
	s, _ := newTestFloat(t, a)
	if err := a.SetFloatSaving(s.id, true); err == nil {
		t.Fatal("save before ready accepted")
	}
	if err := a.ReadyFloatDialog(s.id); err != nil {
		t.Fatal(err)
	}
	if err := a.SetFloatSaving(s.id, true); err != nil {
		t.Fatal(err)
	}
	a.cancelFloat(s)
	if s.closing.Load() {
		t.Fatal("native close interrupted save")
	}
	if err := a.SetFloatSaving(s.id, false); err != nil {
		t.Fatal(err)
	}
	a.cancelFloat(s)
	if s.closing.Load() {
		t.Fatal("ready native close bypassed the live form's discard guard")
	}
	if err := a.SubmitFloatDialog(s.id, ""); err != nil {
		t.Fatal(err)
	}
	floatResultForTest(t, s)
}

func TestFloatGeometryRemembersOnlyUIAndClampsToWorkArea(t *testing.T) {
	a := &API{}
	s, _ := newTestFloat(t, a)
	if err := a.ReadyFloatDialog(s.id); err != nil {
		t.Fatal(err)
	}
	a.completeFloat(s, "", nil)
	if got := a.floatGeometry(1060, 720); got != (floatBounds{40, 60, 960, 720}) {
		t.Fatalf("not remembered: %+v", got)
	}
	for _, area := range []floatBounds{{0, 0, 1920, 1040}, {-1920, -300, 1920, 1080}, {0, 0, 800, 600}} {
		got := clampFloatBounds(floatBounds{99999, -99999, 3000, 2000}, area)
		if got.x < area.x || got.y < area.y || got.x+got.width > area.x+area.width || got.y+got.height > area.y+area.height {
			t.Fatalf("offscreen: %+v in %+v", got, area)
		}
	}
}

func TestFloatConcurrentReadyTimeoutSubmit(t *testing.T) {
	for i := 0; i < 100; i++ {
		a := &API{}
		s, w := newTestFloat(t, a)
		var wg sync.WaitGroup
		for _, fn := range []func(){func() { _ = a.ReadyFloatDialog(s.id) }, func() { a.expireFloat(s) }, func() { _ = a.SubmitFloatDialog(s.id, "done") }, func() { a.closeFloatDialogs() }} {
			wg.Add(1)
			go func(fn func()) { defer wg.Done(); fn() }(fn)
		}
		wg.Wait()
		floatResultForTest(t, s)
		closed := false
		for _, call := range w.calls {
			if closed {
				t.Fatalf("operation after close: %v", w.calls)
			}
			closed = call == "close"
		}
		if !closed || s.window != nil || len(s.result) != 0 {
			t.Fatal("window not released exactly once")
		}
	}
}

func TestFloatContextIsReadOnlyAndSessionScoped(t *testing.T) {
	t.Setenv("PICOHOP_DATA_DIR", t.TempDir())
	cfg := config.Default()
	cfg.Settings.AutoActivateOnLaunch = false
	if err := cfg.Save(config.ConfigPath()); err != nil {
		t.Fatal(err)
	}
	inst, err := app.New(config.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(inst.Close)
	a := &API{app: inst}
	s, _ := newTestFloat(t, a)
	before, err := os.ReadFile(config.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	c, err := a.GetFloatContext(s.id)
	if err != nil || len(c.Meta.Protocols) == 0 || c.Payload != s.payload {
		t.Fatalf("context: %v", err)
	}
	a.completeFloat(s, "", nil)
	if _, err := a.GetFloatContext(s.id); err == nil {
		t.Fatal("stale context accepted")
	}
	after, err := os.ReadFile(config.ConfigPath())
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("context changed config")
	}
}

func TestFloatURL(t *testing.T) {
	u, err := url.Parse(floatURL("node", "42", "a&b=c"))
	if err != nil {
		t.Fatal(err)
	}
	if q := u.Query(); q.Get("session") != "42" || q.Get("float") != "node" || q.Get("devopen") != "a&b=c" {
		t.Fatalf("bad URL: %s", u)
	}
}
