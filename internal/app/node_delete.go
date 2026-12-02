package app

import (
	"fmt"
	"slices"
	"strings"

	"github.com/murongruolan/picohop/internal/config"
	"github.com/murongruolan/picohop/internal/proxy"
)

type nodeDeletion struct {
	nodes   []config.Node
	servers []*proxy.Server
	orphans []string
}

// Caller holds saveMu then mu. Disk failure must not publish config or stop a listener.
func (a *App) commitConfigLocked(next *config.Config) error {
	data, err := next.Encode()
	if err == nil {
		err = config.WriteAtomic(a.cfgPath, data)
	}
	if err == nil {
		*a.cfg = *next
	}
	return err
}

func (a *App) stageNodeDeletionLocked(next *config.Config, ids []string) (nodeDeletion, error) {
	var result nodeDeletion
	if _, err := a.nodeIndexesLocked(ids); err != nil {
		return result, err
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	next.Nodes = make([]config.Node, 0, len(a.cfg.Nodes))
	for _, n := range a.cfg.Nodes {
		if want[n.ID] {
			result.nodes = append(result.nodes, n)
			if s := a.servers[n.ID]; s != nil {
				result.servers = append(result.servers, s)
			}
			continue
		}
		if fid := n.FrontNodeID(); fid != "" && want[fid] {
			if _, err := a.uniqueNodeIndexLocked(n.ID); err != nil {
				return nodeDeletion{}, err
			}
			n.Front = config.FrontDirect
			result.orphans = append(result.orphans, n.Name)
		}
		next.Nodes = append(next.Nodes, n)
	}
	return result, nil
}

func (a *App) forgetDeletedNodesLocked(result nodeDeletion) {
	for _, n := range result.nodes {
		delete(a.servers, n.ID)
		delete(a.errs, n.ID)
		delete(a.baseUp, n.ID)
		delete(a.baseDown, n.ID)
		delete(a.trafficByNode, n.ID)
		delete(a.exitIPs, n.ID)
		delete(a.latencyErrs, n.ID)
		delete(a.speedErrs, n.ID)
	}
}

func (a *App) finishNodeDeletion(result nodeDeletion) {
	for _, s := range result.servers {
		_ = s.Stop()
	}
	if len(result.nodes) == 0 {
		return
	}
	names := make([]string, len(result.nodes))
	for i, n := range result.nodes {
		names[i] = n.Name
	}
	a.Logf("已删除 %d 个节点：%s", len(names), strings.Join(names, "、"))
	if len(result.orphans) > 0 {
		a.Notify("warning", "前置已被删除", fmt.Sprintf("这些节点的前置已改回「直连」：%s", strings.Join(result.orphans, "、")))
	}
	a.emit(EventNodes, "")
	a.syncGlobalNodePort()
	a.syncRulesPort()
}

func (a *App) deleteNodes(ids []string) (nodeDeletion, error) {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	next := *a.cfg
	next.Nodes = slices.Clone(a.cfg.Nodes)
	result, err := a.stageNodeDeletionLocked(&next, ids)
	if err != nil || len(result.nodes) == 0 {
		return result, err
	}
	if err := a.commitConfigLocked(&next); err != nil {
		return nodeDeletion{}, err
	}
	a.forgetDeletedNodesLocked(result)
	return result, nil
}
