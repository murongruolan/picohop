package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

// Editor metadata is transported separately and never written into config.Node.
type NodeEdit struct {
	config.Node
	EditToken       string  `json:"editToken"`
	TargetGroup     *string `json:"targetGroup,omitempty"`
	ConfirmUnassign bool    `json:"confirmUnassign,omitempty"`
}

func clearNodeMeasurements(n *config.Node) {
	n.Active = false
	n.CreatedAt, n.LastUsed = time.Time{}, time.Time{}
	n.StatsDay, n.UpBytes, n.DownBytes = "", 0, 0
	n.LatencyKind, n.LatencyMs, n.RealMs, n.SpeedMBps = "", 0, 0, 0
	n.LatencyAt, n.SpeedAt, n.TestedAt = time.Time{}, time.Time{}, time.Time{}
	n.LatencyFailed, n.SpeedFailed, n.TestFailed, n.TestedAddr = false, false, false, ""
}

// Traffic, activation and test results may change while the form is open.
// User/provider configuration and ownership must not be silently overwritten.
func nodeEditToken(n config.Node) string {
	clearNodeMeasurements(&n)
	data, _ := json.Marshal(n)
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

// NodeEditSnapshot versions the committed value, not a possibly newer second read.
func NodeEditSnapshot(n config.Node) NodeEdit {
	n = copyNode(n)
	return NodeEdit{Node: n, EditToken: nodeEditToken(n)}
}

func (a *App) GetNodeForEdit(id string) (NodeEdit, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	idx, err := a.uniqueNodeIndexLocked(id)
	if err != nil {
		return NodeEdit{}, err
	}
	if idx < 0 {
		return NodeEdit{}, fmt.Errorf("未找到该节点")
	}
	return NodeEditSnapshot(a.cfg.Nodes[idx]), nil
}

func (a *App) UpdateNodeForEdit(edit NodeEdit) (config.Node, error) {
	if edit.EditToken == "" {
		return config.Node{}, fmt.Errorf("缺少编辑版本，请重新打开编辑窗口")
	}
	return a.updateNode(edit.Node, &edit)
}

type nodeListenerSpec struct {
	exit, auth [32]byte
	host       string
	port       int
}

func (a *App) nodeListenerSpecLocked(n config.Node) nodeListenerSpec {
	front, err := a.resolveFrontLocked(n)
	return nodeListenerSpec{
		exit: outboundFingerprint(n, front, err), auth: listenerAuthFingerprint(n.ListenUsername, n.ListenPassword),
		host: a.cfg.ListenHostEffective(n), port: n.ListenPort,
	}
}

// The same closure is used for an editor's confirmed unassign and Deactivate.
func (a *App) deactivationIDsLocked(ids []string) ([]string, error) {
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	for changed := true; changed; {
		changed = false
		for _, n := range a.cfg.Nodes {
			if fid := n.FrontNodeID(); !want[n.ID] && fid != "" && want[fid] && (n.Active || a.nodeRunningLocked(n.ID)) {
				want[n.ID], changed = true, true
			}
		}
	}
	result := make([]string, 0, len(want))
	for id := range want {
		result = append(result, id)
	}
	_, err := a.nodeIndexesLocked(result)
	return result, err
}
