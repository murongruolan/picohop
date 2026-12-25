package proxy

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

func testTsubasa() config.Node {
	return config.Node{Protocol: config.ProtocolTsubasa, Server: "127.0.0.1", Port: 15300, Password: `test"pass\word`, TsubasaIP: "10.9.0.0/24"}
}

func TestTsubasaConfig(t *testing.T) {
	n := testTsubasa()
	n.Name = "bad\nmode = adapter"
	text, err := yamabikoConfig(n, 23456)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{`mode = "proxy"`, `exits = ["main=127.0.0.1:15300"]`, `password = "test\"pass\\word"`, `socks-listen = "127.0.0.1:23456"`, `prefix = "tls"`} {
		if !strings.Contains(text, line+"\n") {
			t.Error(line)
		}
	}
	if strings.Contains(text, "nodes") || strings.Contains(text, "adapter") {
		t.Fatal(text)
	}
	if _, err := yamabikoConfig(n, 0); err == nil {
		t.Error("invalid port")
	}
	for _, bad := range []string{"", "\nmode = adapter"} {
		n.Password = bad
		if _, err := yamabikoConfig(n, 23456); err == nil {
			t.Error("invalid password")
		}
	}
	if _, err := NewUpstream(testTsubasa(), config.Front{Type: config.FrontTypeHTTP}, nil); err == nil {
		t.Fatal("front ignored")
	}
}

func TestTsubasaOfflineHelper(t *testing.T) {
	if os.Getenv("PICOHOP_TEST_YAMABIKO") != "1" || os.Getenv("PICOHOP_DATA_DIR") == "" {
		t.Skip("requires isolated data and installed yamabiko")
	}
	dir, err := os.MkdirTemp(config.DataDir(), "helper-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Setenv("PICOHOP_DATA_DIR", dir)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	u := &tsubasaUpstream{node: testTsubasa()}
	if err := u.Start(ctx, nil); !errors.Is(err, context.DeadlineExceeded) {
		_ = u.Stop()
		t.Fatalf("expected unreachable UDP exit, got %v", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func TestTsubasaStub(t *testing.T) {
	if os.Getenv("PICOHOP_STUB") != "1" {
		return
	}
	b, err := os.ReadFile("yamabiko-proxy.toml")
	if err != nil {
		t.Fatal(err)
	}
	_, tail, _ := strings.Cut(string(b), `socks-listen = "`)
	addr, _, _ := strings.Cut(tail, `"`)
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			var greeting [3]byte
			if _, err := io.ReadFull(c, greeting[:]); err != nil {
				return
			}
			c.Write([]byte{5, 0})
			var req [10]byte
			if _, err := io.ReadFull(c, req[:]); err != nil {
				return
			}
			if req[1] != 1 || req[3] != 1 {
				return
			}
			c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
			io.Copy(c, c)
		}()
	}
}

func TestTsubasaLocalHelper(t *testing.T) {
	dir, err := os.MkdirTemp(os.Getenv("PICOHOP_DATA_DIR"), "stub-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Setenv("PICOHOP_DATA_DIR", dir)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var last string
	for range 2 {
		u := &tsubasaUpstream{node: testTsubasa()}
		ctx, cancel := context.WithCancel(context.Background())
		cmd := exec.Command(exe, "-test.run=^TestTsubasaStub$")
		cmd.Env = append(os.Environ(), "PICOHOP_STUB=1")
		err = u.start(ctx, cmd)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		defer u.Stop()
		r := u.run
		if r.addr == last || !socksReady(context.Background(), r.addr) {
			t.Fatal("not isolated or not ready")
		}
		last = r.addr
		c, err := u.Dial(context.Background(), nil, "127.0.0.1:12345")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(time.Second))
		c.Write([]byte("hello"))
		var reply [5]byte
		if _, err = io.ReadFull(c, reply[:]); err != nil || string(reply[:]) != "hello" {
			t.Fatal(err, reply)
		}
		defer func() {
			if err := u.Stop(); err != nil {
				t.Error(err)
			}
			if _, err := os.Stat(r.cmd.Dir); !os.IsNotExist(err) {
				t.Error("residual directory")
			}
		}()
	}
}
