package proxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

func yamabikoPath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	for _, path := range []string{filepath.Join(filepath.Dir(exe), "yamabiko.exe"), `F:\yamabiko\yamabiko-312.25-windows-amd64\yamabiko.exe`} {
		if fi, err := os.Stat(path); err == nil && fi.Mode().IsRegular() {
			return path, nil
		}
	}
	path, err := exec.LookPath("yamabiko.exe")
	if err != nil {
		return "", errors.New("未找到 yamabiko.exe，请放在 PicoHop 同目录或加入 PATH")
	}
	return filepath.Abs(path)
}

func yamabikoConfig(n config.Node, port int) (string, error) {
	if err := n.ValidateTsubasa(); err != nil {
		return "", err
	}
	if port < 1 || port > 65535 {
		return "", errors.New("本地代理端口无效")
	}
	// Only validated values, never a display name or a raw subscription URI.
	text := fmt.Sprintf("mode = \"proxy\"\nsocks-listen = \"127.0.0.1:%d\"\nexits = [%q]\npassword = %q\n", port, "main="+n.Address(), n.Password)
	if n.TsubasaIP != "" {
		// Links may carry a subnet; 312.25 validates a host even in proxy mode.
		p, _ := netip.ParsePrefix(n.TsubasaIP)
		if p == p.Masked() && p.Bits() <= 30 {
			p = netip.PrefixFrom(p.Addr().Next().Next(), p.Bits())
		}
		text += fmt.Sprintf("tun-addr = %q\n", p.String())
	}
	return text + fmt.Sprintf("[obfs]\nenabled = true\nprefix = %q\n[route]\ndomestic = \"none\"\n", n.TsubasaPrefix()), nil
}

type tsubasaUpstream struct {
	node config.Node
	mu   sync.Mutex
	run  *yamabikoRun
}

type yamabikoRun struct {
	cmd        *exec.Cmd
	done       chan struct{}
	addr       string
	cleanupErr error
}

func (u *tsubasaUpstream) Describe() string  { return u.node.Describe() }
func (u *tsubasaUpstream) SupportsUDP() bool { return false }
func (u *tsubasaUpstream) DialTimeout() time.Duration {
	return time.Duration(u.node.Timeout()) * time.Millisecond
}
func (u *tsubasaUpstream) DialUDP(context.Context, Front) (UDPChannel, error) {
	return nil, ErrUDPUnsupported
}

func (u *tsubasaUpstream) Start(ctx context.Context, _ Front) error {
	path, err := yamabikoPath()
	if err != nil {
		return err
	}
	return u.start(ctx, exec.Command(path, "-config", "yamabiko-proxy.toml"))
}

func (u *tsubasaUpstream) start(ctx context.Context, cmd *exec.Cmd) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.run != nil {
		return errors.New("yamabiko 已启动")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(config.DataDir(), "yamabiko-")
	if err != nil {
		return err
	}
	started := false
	defer func() {
		if !started {
			os.RemoveAll(dir)
		}
	}()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	text, err := yamabikoConfig(u.node, port)
	if err != nil {
		return err
	}
	const name = "yamabiko-proxy.toml"
	file := filepath.Join(dir, name)
	if err = os.WriteFile(file, []byte(text), 0600); err != nil {
		return err
	}
	cmd.Dir = dir
	ln.Close()
	release, err := startYamabiko(cmd)
	if err != nil {
		return fmt.Errorf("启动 yamabiko: %w", err)
	}
	started = true
	r := &yamabikoRun{cmd: cmd, done: make(chan struct{}), addr: ln.Addr().String()}
	go func() {
		_ = cmd.Wait()
		release()
		r.cleanupErr = os.RemoveAll(dir)
		close(r.done)
	}()
	// The caller cancels the startup context immediately after Start returns.
	ctx, cancel := context.WithTimeout(ctx, u.DialTimeout())
	defer cancel()
	tick := time.NewTicker(60 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return errors.Join(fmt.Errorf("yamabiko 未就绪: %w", ctx.Err()), r.stop())
		case <-r.done:
			return errors.Join(errors.New("yamabiko 启动时退出，请检查版本与配置"), r.cleanupErr)
		case <-tick.C:
			if socksReady(ctx, r.addr) && ctx.Err() == nil {
				_ = os.Remove(file)
				u.run = r
				return nil
			}
		}
	}
}

func socksReady(ctx context.Context, addr string) bool {
	d := net.Dialer{Timeout: 150 * time.Millisecond}
	c, err := d.DialContext(ctx, "tcp4", addr)
	if err != nil {
		return false
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(250 * time.Millisecond))
	if _, err = c.Write([]byte{5, 1, 0}); err != nil {
		return false
	}
	var reply [2]byte
	_, err = io.ReadFull(c, reply[:])
	return err == nil && reply == [2]byte{5, 0}
}

func (r *yamabikoRun) stop() error {
	err := r.cmd.Process.Kill()
	if err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	<-r.done
	return r.cleanupErr
}

func (u *tsubasaUpstream) Stop() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.run == nil {
		return nil
	}
	err := u.run.stop()
	u.run = nil
	return err
}

func (u *tsubasaUpstream) Dial(ctx context.Context, _ Front, target string) (net.Conn, error) {
	u.mu.Lock()
	r := u.run
	u.mu.Unlock()
	if r == nil {
		return nil, errors.New("yamabiko 未启动")
	}
	select {
	case <-r.done:
		return nil, errors.New("yamabiko 已退出")
	default:
	}
	// Bound the SOCKS handshake as well as the local TCP connection.
	host, port, err := SplitHostPort(target, 443)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, u.DialTimeout())
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", r.addr)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	err = socks5Connect(conn, "", "", host, port)
	if !stop() {
		err = ctx.Err()
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}
