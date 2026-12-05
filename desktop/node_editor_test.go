//go:build windows

package main

import (
	"testing"

	"github.com/murongruolan/picohop/internal/app"
	"github.com/murongruolan/picohop/internal/config"
)

func TestEditorApplyReturnsCommittedVersion(t *testing.T) {
	t.Setenv("PICOHOP_DATA_DIR", t.TempDir())
	cfg := config.Default()
	cfg.Settings.AutoActivateOnLaunch = false
	cfg.Nodes = []config.Node{{ID: "editor", Name: "before", Protocol: "socks5", Server: "127.0.0.1", Port: 1080}}
	if err := cfg.Save(config.ConfigPath()); err != nil {
		t.Fatal(err)
	}
	inst, err := app.New(config.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(inst.Close)
	a := &API{app: inst}
	first, err := inst.GetNodeForEdit("editor")
	if err != nil {
		t.Fatal(err)
	}
	first.Name = "apply"
	saved, err := a.UpdateNode(first)
	if err != nil {
		t.Fatal(err)
	}
	if saved.EditToken == "" || saved.EditToken == first.EditToken {
		t.Fatal("apply did not return the committed edit version")
	}
	saved.Name = "apply again"
	next, err := a.UpdateNode(saved)
	if err != nil || next.Name != "apply again" {
		t.Fatalf("second apply: %+v %v", next, err)
	}
	if _, err := a.UpdateNode(saved); err == nil {
		t.Fatal("stale apply accepted")
	}
	concurrent, err := inst.GetNodeForEdit("editor")
	if err != nil {
		t.Fatal(err)
	}
	concurrent.Remark = "external edit"
	if _, err := inst.UpdateNodeForEdit(concurrent); err != nil {
		t.Fatal(err)
	}
	if _, err := a.UpdateNode(next); err == nil {
		t.Fatal("apply overwrote a later concurrent edit")
	}
}
