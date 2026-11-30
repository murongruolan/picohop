package app

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"time"
)

const (
	exitLocationConcurrency = 4
	exitLocationTTL         = 30 * time.Minute
	exitLocationRetry       = 30 * time.Second
)

// ExitLocation is supplemental information for an already detected exit IP.
type ExitLocation struct {
	Pending bool   `json:"pending,omitempty"`
	Country string `json:"country,omitempty"`
	City    string `json:"city,omitempty"`
	Error   string `json:"error,omitempty"`
}

type exitLocationEntry struct {
	value   ExitLocation
	retryAt time.Time
}

type exitLocationState struct {
	ctx      context.Context
	cancel   context.CancelFunc
	template string
	byIP     map[string]exitLocationEntry
	queue    []string
	workers  int
}

// EnableExitLocationLookup opts the GUI in; CLI probes still only fetch the IP.
func (a *App) EnableExitLocationLookup() {
	a.enableExitLocationLookup(defaultIPInfoDetailURL)
}

func (a *App) enableExitLocationLookup(template string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	select {
	case <-a.closing:
		return
	default:
	}
	if a.exitLocation == nil {
		ctx, cancel := context.WithCancel(context.Background())
		a.exitLocation = &exitLocationState{
			ctx: ctx, cancel: cancel, template: template, byIP: make(map[string]exitLocationEntry),
		}
	}
}

// Called under mu so the IP and its details come from the same snapshot.
func (a *App) exitLocationForIPLocked(ip string) *ExitLocation {
	if a.exitLocation == nil {
		return nil
	}
	if entry, ok := a.exitLocation.byIP[ip]; ok {
		return &entry.value
	}
	// The initial IP event can reach the GUI before the lookup is enqueued.
	return &ExitLocation{Pending: true}
}

func (a *App) queueExitLocation(nodeID, ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.exitLocation
	if s == nil || s.ctx.Err() != nil || a.exitIPs[nodeID] != ip || a.indexOfLocked(nodeID) < 0 {
		return
	}
	if entry := s.byIP[ip]; entry.value.Pending || time.Now().Before(entry.retryAt) {
		return
	}
	// Keep the cache IP-keyed so a late result cannot follow a node to a new IP.
	s.byIP[ip] = exitLocationEntry{value: ExitLocation{Pending: true}}
	s.queue = append(s.queue, ip)
	if s.workers < exitLocationConcurrency {
		s.workers++
		go a.runExitLocationWorker(s)
	}
}

func (a *App) runExitLocationWorker(s *exitLocationState) {
	for {
		a.mu.Lock()
		if len(s.queue) == 0 || s.ctx.Err() != nil {
			s.workers--
			a.mu.Unlock()
			return
		}
		ip := s.queue[0]
		s.queue[0] = ""
		s.queue = s.queue[1:]
		a.mu.Unlock()

		value := a.fetchExitLocation(s.ctx, s.template, ip)
		ttl := exitLocationTTL
		if value.Error != "" || value.Country == "" || value.City == "" {
			ttl = exitLocationRetry
		}
		a.mu.Lock()
		if s.ctx.Err() != nil {
			s.workers--
			a.mu.Unlock()
			return
		}
		s.byIP[ip] = exitLocationEntry{value: value, retryAt: time.Now().Add(ttl)}
		a.mu.Unlock()
		a.emit(EventNodes, "")
	}
}

func (a *App) fetchExitLocation(ctx context.Context, template, ip string) ExitLocation {
	addr, err := netip.ParseAddr(ip)
	if err != nil || addr.Zone() != "" {
		return ExitLocation{Error: "地区查询失败：无效的出口 IP"}
	}
	info, err := a.queryIPDetail(ctx, template, addr.Unmap().String())
	if errors.Is(err, context.DeadlineExceeded) {
		return ExitLocation{Error: "地区查询超时"}
	}
	if err != nil {
		return ExitLocation{Error: "地区查询失败：" + shortenNetErr(err)}
	}
	if reply := strings.TrimSpace(info.IP); reply != "" {
		returned, err := netip.ParseAddr(reply)
		if err != nil || returned.Unmap() != addr.Unmap() {
			return ExitLocation{Error: "地区查询失败：返回的 IP 与出口 IP 不一致"}
		}
	}
	return ExitLocation{Country: strings.TrimSpace(info.Country), City: strings.TrimSpace(info.City)}
}

// Drop unused cache and queued work once an exit test batch has finished.
func (a *App) pruneExitLocations() {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.exitLocation
	if s == nil || len(s.byIP) == 0 {
		return
	}
	used := make(map[string]bool, len(a.exitIPs))
	for _, n := range a.cfg.Nodes {
		if ip := a.exitIPs[n.ID]; ip != "" {
			used[ip] = true
		}
	}
	for ip, entry := range s.byIP {
		if !used[ip] && !entry.value.Pending {
			delete(s.byIP, ip)
		}
	}
	kept := s.queue[:0]
	for _, ip := range s.queue {
		if used[ip] {
			kept = append(kept, ip)
		} else {
			delete(s.byIP, ip)
		}
	}
	clear(s.queue[len(kept):])
	s.queue = kept
}
