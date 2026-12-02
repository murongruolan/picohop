package app

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/murongruolan/picohop/internal/config"
	"github.com/murongruolan/picohop/internal/subscribe"
)

type subscriptionFetchSource struct {
	url, ua            string
	viaProxy, disabled bool
}

func subscriptionSource(s config.Subscription, fallback string) subscriptionFetchSource {
	return subscriptionFetchSource{strings.TrimSpace(s.URL), s.EffectiveUA(fallback), s.ViaProxy, s.Disabled}
}

func (a *App) beginSubscriptionRefresh(id string) (config.Subscription, uint64, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	i := a.subIndexLocked(id)
	if i < 0 {
		return config.Subscription{}, 0, errors.New("订阅不存在")
	}
	sub := a.cfg.Subscriptions[i]
	if strings.TrimSpace(sub.URL) == "" {
		return config.Subscription{}, 0, errors.New("这条订阅没有链接")
	}
	// Freeze the effective UA for both the request and its commit check.
	sub.UserAgent = sub.EffectiveUA(a.cfg.Settings.SubscriptionUserAgent)
	a.refreshSeq++
	if a.refreshRequests == nil {
		a.refreshRequests = make(map[string]uint64)
	}
	a.refreshRequests[id] = a.refreshSeq
	return sub, a.refreshSeq, nil
}

func (a *App) commitSubscriptionRefresh(ctx context.Context, sub config.Subscription, seq uint64, resp *subscribe.Response, nodes []config.Node, sk subscribe.Sketch, fetchErr error) (MergeStats, error) {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := ctx.Err(); err != nil {
		if a.refreshRequests[sub.ID] == seq {
			delete(a.refreshRequests, sub.ID)
		}
		return MergeStats{}, err
	}
	i := a.subIndexLocked(sub.ID)
	if i < 0 || a.refreshRequests[sub.ID] != seq || subscriptionSource(a.cfg.Subscriptions[i], a.cfg.Settings.SubscriptionUserAgent) != subscriptionSource(sub, "") {
		return MergeStats{}, errors.New("订阅已删除、来源已变化或已有更新请求，本次过期刷新未应用")
	}
	delete(a.refreshRequests, sub.ID)
	next := *a.cfg
	next.Nodes = slices.Clone(a.cfg.Nodes)
	next.Subscriptions = slices.Clone(a.cfg.Subscriptions)
	if fetchErr != nil {
		next.Subscriptions[i].LastError = fetchErr.Error()
		if err := a.commitConfigLocked(&next); err != nil {
			return MergeStats{}, err
		}
		return MergeStats{}, fetchErr
	}
	var ids []string
	for _, n := range next.Nodes {
		if n.SubID == sub.ID {
			ids = append(ids, n.ID)
		}
	}
	if _, err := a.nodeIndexesLocked(ids); err != nil {
		return MergeStats{}, err
	}
	stats := mergeSubNodes(&next, sub.ID, nodes)
	applyResponseMeta(&next.Subscriptions[i], resp, sk, stats)
	return stats, a.commitConfigLocked(&next)
}

func (a *App) deleteSubscription(id string, alsoNodes bool) (string, nodeDeletion, error) {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	i := a.subIndexLocked(id)
	if i < 0 {
		return "", nodeDeletion{}, errors.New("订阅不存在")
	}
	name := a.cfg.Subscriptions[i].Name
	next := *a.cfg
	next.Nodes = slices.Clone(a.cfg.Nodes)
	next.Subscriptions = slices.Delete(slices.Clone(a.cfg.Subscriptions), i, i+1)
	var ids, affected []string
	for _, n := range a.cfg.Nodes {
		if n.SubID == id && alsoNodes {
			ids = append(ids, n.ID)
		}
		if n.SubID == id || n.Group == id {
			affected = append(affected, n.ID)
		}
	}
	if _, err := a.nodeIndexesLocked(affected); err != nil {
		return "", nodeDeletion{}, err
	}
	result, err := a.stageNodeDeletionLocked(&next, ids)
	if err != nil {
		return "", nodeDeletion{}, err
	}
	for k := range next.Nodes {
		n := &next.Nodes[k]
		if n.SubID == id {
			n.SubID, n.SubMissing, n.SubOrder, n.NameFromSub = "", false, 0, ""
		}
		// Independent manual clones survive subscription deletion, but the group does not.
		if n.Group == id {
			n.Group = ""
		}
	}
	if err := a.commitConfigLocked(&next); err != nil {
		return "", nodeDeletion{}, err
	}
	delete(a.refreshRequests, id)
	a.forgetDeletedNodesLocked(result)
	return name, result, nil
}

func (a *App) clearMissingNodes(id string) (nodeDeletion, error) {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	var ids []string
	for _, n := range a.cfg.Nodes {
		if n.SubID == id && n.SubMissing {
			ids = append(ids, n.ID)
		}
	}
	if len(ids) == 0 {
		return nodeDeletion{}, nil
	}
	next := *a.cfg
	next.Subscriptions = slices.Clone(a.cfg.Subscriptions)
	result, err := a.stageNodeDeletionLocked(&next, ids)
	if err != nil {
		return nodeDeletion{}, err
	}
	if i := a.subIndexLocked(id); i >= 0 {
		next.Subscriptions[i].Missing = 0
	}
	if err := a.commitConfigLocked(&next); err != nil {
		return nodeDeletion{}, err
	}
	a.forgetDeletedNodesLocked(result)
	return result, nil
}
