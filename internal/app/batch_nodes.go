package app

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/murongruolan/picohop/internal/config"
)

type BatchNodeEditView struct {
	Fields          []BatchNodeField `json:"fields"`
	HasSubscription bool             `json:"hasSubscription"`
	Running         bool             `json:"running"`
}

type batchSelection struct {
	nodes   []config.Node
	indexes []int
}

func (a *App) batchSelectionLocked(ids []string) (batchSelection, error) {
	byID, err := a.nodeIndexesLocked(ids)
	if err != nil {
		return batchSelection{}, err
	}
	var selected batchSelection
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		i := byID[id]
		if i < 0 || id == "" {
			return batchSelection{}, fmt.Errorf("所选节点已不存在，请刷新后重新选择")
		}
		if !seen[id] {
			selected.indexes = append(selected.indexes, i)
			selected.nodes = append(selected.nodes, a.cfg.Nodes[i])
			seen[id] = true
		}
	}
	if len(selected.nodes) < 2 {
		return batchSelection{}, fmt.Errorf("请至少选择两个节点")
	}
	return selected, nil
}

type batchAvailableField struct {
	batchFieldSpec
	options []BatchNodeOption
}

func sameBatchValue(left, right any) bool {
	if values, ok := left.([]string); ok {
		return slices.Equal(values, right.([]string))
	}
	return left == right
}

func commonBatchPolicy(spec batchFieldSpec, nodes []config.Node) (batchPolicy, bool) {
	first := spec.policy(nodes[0])
	if first.meaning == "" {
		return batchPolicy{}, false
	}
	for _, n := range nodes[1:] {
		other := spec.policy(n)
		if other.meaning != first.meaning || !slices.Equal(other.options, first.options) {
			return batchPolicy{}, false
		}
	}
	return first, true
}

func (a *App) batchFieldsLocked(nodes []config.Node, view *BatchNodeEditView, includeFront bool) []batchAvailableField {
	var allowed []batchAvailableField
	for _, n := range nodes {
		view.HasSubscription = view.HasSubscription || n.SubID != ""
		view.Running = view.Running || a.nodeRunningLocked(n.ID)
	}
	for _, group := range batchFieldGroups {
		if group.managed && view.HasSubscription {
			continue
		}
		for _, spec := range group.specs {
			policy, ok := commonBatchPolicy(spec, nodes)
			if !ok {
				continue
			}
			if spec.field.Key == "front" {
				if !includeFront {
					continue
				}
				policy.options = a.batchFrontChoicesLocked(nodes)
				if len(policy.options) == 0 {
					continue
				}
			}
			spec.field.Section = group.label
			allowed = append(allowed, batchAvailableField{spec, policy.options})
		}
	}
	return allowed
}

func batchNeedsUDP(n config.Node) bool {
	switch n.Protocol {
	case config.ProtocolHysteria2, config.ProtocolWireGuard, config.ProtocolShadowsocks:
		return true
	case config.ProtocolVLESS:
		return batchTransport(n) == "xhttp" && batchXHTTPVersion(n) == "h3"
	}
	return false
}

func (a *App) batchFrontChoicesLocked(nodes []config.Node) []BatchNodeOption {
	protocol := nodes[0].Protocol
	udp := batchNeedsUDP(nodes[0])
	if protocol == config.ProtocolTsubasa || !config.IsSupportedProtocol(protocol) {
		return nil
	}
	selected := make(map[string]bool, len(nodes))
	var hasRunning, hasStopped bool
	for _, n := range nodes {
		// Mixed protocols can have different front choices or UDP requirements.
		if n.Protocol != protocol || batchNeedsUDP(n) != udp {
			return nil
		}
		if a.nodeRunningLocked(n.ID) {
			hasRunning = true
		} else {
			hasStopped = true
		}
		selected[n.ID] = true
	}

	front := a.cfg.Front
	// A loopback global front must not point back into this app's listeners.
	frontLoopsBack := config.IsLoopbackListenHost(front.Host) &&
		(front.Port == a.cfg.Settings.GlobalNodePort || front.Port == a.cfg.Settings.RulePort ||
			slices.ContainsFunc(a.cfg.Nodes, func(n config.Node) bool { return n.ListenPort == front.Port }))
	globalAllowed := func(udp bool) bool {
		return front.Type == config.FrontTypeDirect ||
			(front.Type == config.FrontTypeSocks5 || !udp && front.Type == config.FrontTypeHTTP) &&
				!frontLoopsBack && strings.TrimSpace(front.Host) != "" && front.Port >= 1 && front.Port <= 65535
	}
	options := []BatchNodeOption{{config.FrontDirect, "直连（不使用前置）"}}
	if globalAllowed(udp) {
		options = append(options, BatchNodeOption{config.FrontGlobal, "全局前置代理"})
	}
	byID := make(map[string]config.Node, len(a.cfg.Nodes))
	counts := make(map[string]int, len(a.cfg.Nodes))
	for _, n := range a.cfg.Nodes {
		byID[n.ID] = n
		counts[n.ID]++
	}
	protocols := make(map[string]config.ProtocolInfo)
	for _, p := range config.Protocols() {
		protocols[p.Value] = p
	}

	type route struct {
		id      string
		udp     bool
		running bool
	}
	safe := make(map[route]bool)
	var usable func(string, bool, bool) bool
	usable = func(id string, udp, running bool) bool {
		key := route{id, udp, running}
		if result, visited := safe[key]; visited {
			return result
		}
		// An in-progress visit is not safe: it can be reached by a back-edge.
		safe[key] = false
		n, ok := byID[id]
		p := protocols[n.Protocol]
		if !ok || counts[id] != 1 || selected[id] || n.ListenPort < 1 || n.ListenPort > 65535 || p.Value == "" ||
			udp && !p.SupportsUDP ||
			running && !a.nodeRunningLocked(id) {
			return false
		}
		if host := a.cfg.ListenHostEffective(n); host != "127.0.0.1" && host != "0.0.0.0" && host != "localhost" {
			return false // resolveFrontLocked always dials 127.0.0.1.
		}
		switch n.FrontKind() {
		case config.FrontDirect:
			safe[key] = true
		case config.FrontGlobal:
			safe[key] = globalAllowed(udp || batchNeedsUDP(n))
		default:
			safe[key] = usable(n.FrontNodeID(), udp || batchNeedsUDP(n), running)
		}
		return safe[key]
	}
	for _, n := range a.cfg.Nodes {
		usableNow := usable(n.ID, udp, hasRunning)
		if hasRunning && hasStopped && usableNow != usable(n.ID, udp, false) {
			return nil // The full lists differ, even though they have a non-empty intersection.
		}
		if usableNow {
			options = append(options, BatchNodeOption{n.ID, fmt.Sprintf("节点「%s」 · 127.0.0.1:%d", n.Name, n.ListenPort)})
		}
	}
	return options
}

// GetBatchNodeEdit describes the safe intersection without sending full nodes to the dialog.
func (a *App) GetBatchNodeEdit(ids []string) (BatchNodeEditView, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	selected, err := a.batchSelectionLocked(ids)
	if err != nil {
		return BatchNodeEditView{}, err
	}
	view := BatchNodeEditView{Fields: []BatchNodeField{}}
	for _, item := range a.batchFieldsLocked(selected.nodes, &view, true) {
		field := item.field
		field.Options = slices.Clone(item.options)
		value := item.value(selected.nodes[0])
		for _, n := range selected.nodes[1:] {
			if !sameBatchValue(value, item.value(n)) {
				field.Mixed = true
				break
			}
		}
		if !field.Mixed {
			if values, ok := value.([]string); ok {
				value = slices.Clone(values)
			}
			field.Value = value
		}
		view.Fields = append(view.Fields, field)
	}
	return view, nil
}

// UpdateNodesBatch accepts only checked keys, never client-side Node snapshots.
func (a *App) UpdateNodesBatch(ids []string, changes map[string]json.RawMessage) (int, error) {
	result, err := a.saveBatchNodes(ids, changes)
	if err != nil || result.updated == 0 {
		return result.updated, err
	}
	a.Logf("已批量更新 %d 个节点", result.updated)
	a.emit(EventNodes, "")

	if failed := a.restartRunningNodes(result.restart); len(failed) > 0 {
		a.Notify("error", "已保存，但部分节点重启失败", strings.Join(failed, "\n"))
	}
	if result.networkChanged {
		a.syncGlobalNodePort()
		a.syncRulesPort()
	}
	return result.updated, nil
}

type batchSaveResult struct {
	updated        int
	restart        []string
	networkChanged bool
}

func (a *App) saveBatchNodes(ids []string, changes map[string]json.RawMessage) (batchSaveResult, error) {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()

	var result batchSaveResult
	selected, err := a.batchSelectionLocked(ids)
	if err != nil || len(changes) == 0 {
		return result, err
	}
	_, checkedFront := changes["front"]
	var view BatchNodeEditView
	checked := make([]batchAvailableField, 0, len(changes))
	for _, field := range a.batchFieldsLocked(selected.nodes, &view, checkedFront) {
		if _, ok := changes[field.field.Key]; ok {
			checked = append(checked, field)
		}
	}
	if len(checked) != len(changes) {
		return result, fmt.Errorf("所选节点不再支持某个字段，请重新打开批量编辑后重试")
	}

	next := *a.cfg
	next.Nodes = slices.Clone(a.cfg.Nodes)
	edited := make([]config.Node, len(selected.nodes))
	for i, old := range selected.nodes {
		n := old
		if n.WireGuard != nil {
			copy := *n.WireGuard
			n.WireGuard = &copy
		}
		var modified, connection bool
		for _, field := range checked {
			if err := field.write(&n, changes[field.field.Key]); err != nil {
				return batchSaveResult{}, fmt.Errorf("%s：%w", field.field.Label, err)
			}
			value := field.value(n)
			if field.field.Kind == "select" && !batchHasOption(field.options, value) {
				return batchSaveResult{}, fmt.Errorf("%s：该选项不适用于所有节点", field.field.Label)
			}
			if !sameBatchValue(value, field.value(old)) {
				modified = true
				connection = connection || field.field.Key != "remark"
			}
		}
		edited[i] = n
		if modified {
			next.Nodes[selected.indexes[i]] = n
			result.updated++
		}
		if connection {
			result.networkChanged = true
			if a.nodeRunningLocked(n.ID) {
				result.restart = append(result.restart, n.ID)
			}
		}
	}
	for _, field := range checked {
		if field.field.Key == "front" {
			if !batchHasOption(a.batchFrontChoicesLocked(edited), field.value(edited[0])) {
				return batchSaveResult{}, fmt.Errorf("%s：与本次修改后的出口不兼容", field.field.Label)
			}
			continue
		}
		policy, ok := commonBatchPolicy(field.batchFieldSpec, edited)
		if !ok || field.field.Kind == "select" && !batchHasOption(policy.options, field.value(edited[0])) {
			return batchSaveResult{}, fmt.Errorf("%s：与本次修改后的协议配置不兼容", field.field.Label)
		}
		if field.field.Key == "ports" {
			for _, n := range edited {
				if strings.TrimSpace(n.Ports) != "" && config.ValidateHopInterval(n.HopInterval) != nil {
					return batchSaveResult{}, fmt.Errorf("端口跳跃：请先修正节点原有的跳跃间隔")
				}
			}
		}
	}
	if result.updated == 0 {
		return result, nil
	}

	// Publish only after one successful atomic write. No partial updates or
	// runtime restarts on a validation/disk error.
	data, err := next.Encode()
	if err == nil {
		err = config.WriteAtomic(a.cfgPath, data)
	}
	if err != nil {
		return batchSaveResult{}, err
	}
	a.cfg.Nodes = next.Nodes
	return result, nil
}

func batchHasOption(options []BatchNodeOption, value any) bool {
	v, ok := value.(string)
	return ok && slices.ContainsFunc(options, func(option BatchNodeOption) bool { return option.Value == v })
}
