package app

import (
	"fmt"
	"slices"

	"github.com/murongruolan/picohop/internal/config"
)

func ambiguousNodeID() error {
	return fmt.Errorf("节点内部 ID 重复，无法安全操作；请先备份并修复重复 ID")
}

// Missing IDs remain idempotent for delete/stop; an ambiguous ID never does.
// The caller holds mu. Only the addressed IDs are checked, not unrelated data.
func (a *App) nodeIndexesLocked(ids []string) (map[string]int, error) {
	indexes := make(map[string]int, len(ids))
	for _, id := range ids {
		indexes[id] = -1
	}
	for i, n := range a.cfg.Nodes {
		if index, wanted := indexes[n.ID]; wanted {
			if index >= 0 {
				return nil, ambiguousNodeID()
			}
			indexes[n.ID] = i
		}
	}
	return indexes, nil
}

func (a *App) uniqueNodeIndexLocked(id string) (int, error) {
	indexes, err := a.nodeIndexesLocked([]string{id})
	if err != nil {
		return -1, err
	}
	return indexes[id], nil
}

func copyNode(n config.Node) config.Node {
	n.TLS.ALPN = slices.Clone(n.TLS.ALPN)
	if n.WireGuard != nil {
		wg := *n.WireGuard
		wg.DNSServers = slices.Clone(wg.DNSServers)
		n.WireGuard = &wg
	}
	return n
}
