package app

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/murongruolan/picohop/internal/config"
	"github.com/murongruolan/picohop/internal/netutil"
)

// LanEndpoint 是「局域网怎么连」表里的一行：一个**当前可用**的本地监听口。
//
// 【为什么三类口共用一套结构】用户不关心"这是节点端口还是分流端口"，
// 他关心的是"填哪个端口、从哪儿出去、要不要账密、现在通不通"。
// 三类口在界面上必须长得一样、字段一样，否则每类都要单独记一遍文案。
type LanEndpoint struct {
	// Kind: node / global / rules
	Kind string `json:"kind"`
	// ID 只有 node 有（全局/分流是虚拟口）。
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
	Port int    `json:"port"`
	// ListenHost 是它实际会绑的地址（用来判断"仅本机"还是"对局域网开放"）。
	ListenHost string `json:"listenHost"`
	Running    bool   `json:"running"`
	// RouteDesc 用一句人话说明"从这个口出去的流量走谁"。
	RouteDesc string `json:"routeDesc"`
	// HasAuth 表示该口要求账密；Username 只在有账密时给出（**不返回密码**）。
	HasAuth  bool   `json:"hasAuth"`
	Username string `json:"username,omitempty"`
	// LocalOnly 只对分流端口有意义（它有自己的"仅本机监听"开关）。
	LocalOnly bool `json:"localOnly,omitempty"`
	// Error 是"这个口没在跑"的原因（正常为空）。
	Error string `json:"error,omitempty"`
}

// LanInfo 是「局域网连接指南」的一次性快照。
//
// 【为什么不让前端自己拼】"哪个端口现在真的在监听、它绑的是 0.0.0.0 还是回环、
// 要不要账密、出口是谁"这四件事分别散在 servers / globalPort / rulesPort /
// settings 四处，前端逐个查会有时序缝（查完 A、B 已经变了）。这里一次取齐。
//
// 【安全约定】不返回任何明文密码：前端要么拼不带凭据的连接串，要么走
// CopySensitiveText 那套敏感复制（密码不进 DOM）。
type LanInfo struct {
	AllowLan              bool                 `json:"allowLan"`
	AllowLanAnonymous     bool                 `json:"allowLanAnonymous"`
	LanAuthExemptLoopback bool                 `json:"lanAuthExemptLoopback"`
	Addresses             []netutil.LanAddress `json:"addresses"`
	Endpoints             []LanEndpoint        `json:"endpoints"`
}

// GetLanInfo 汇总"本机/局域网该连哪个端口、走谁"的全部信息。
func (a *App) GetLanInfo() LanInfo {
	s := a.Settings()

	// 节点账密只取用户名（密码不出 app）。
	usernames := map[string]string{}
	a.mu.RLock()
	for _, n := range a.cfg.Nodes {
		usernames[n.ID] = n.ListenUsername
	}
	a.mu.RUnlock()

	views := a.Nodes()
	endpoints := make([]LanEndpoint, 0, len(views)+2)
	for _, v := range views {
		// 未激活的节点没有监听口，不该出现在"怎么连"表里
		// （它连端口都可能是"未分配"，写上只会误导）。
		if !v.Active {
			continue
		}
		host := "127.0.0.1"
		if s.AllowLan {
			host = "0.0.0.0"
		}
		route := v.FrontLabel
		if strings.TrimSpace(route) == "" {
			route = "直连"
		}
		endpoints = append(endpoints, LanEndpoint{
			Kind:       "node",
			ID:         v.ID,
			Name:       v.Name,
			Port:       v.ListenPort,
			ListenHost: host,
			Running:    v.State == StateRunning,
			RouteDesc:  route,
			HasAuth:    v.ListenAuth,
			Username:   usernames[v.ID],
			Error:      endpointError(v.State, v.Detail),
		})
	}

	if st := a.GlobalNodePortStatus(); st.Enabled {
		host := "127.0.0.1"
		if s.AllowLan {
			host = "0.0.0.0"
		}
		route := "未选定全局节点"
		user := ""
		if st.NodeName != "" {
			route = fmt.Sprintf("当前指向节点「%s」", st.NodeName)
			user = usernames[st.NodeID]
		}
		endpoints = append(endpoints, LanEndpoint{
			Kind:       "global",
			Name:       "全局节点端口",
			Port:       st.Port,
			ListenHost: host,
			Running:    st.Running,
			RouteDesc:  route,
			HasAuth:    st.NodeID != "" && user != "",
			Username:   user,
			Error:      st.Error,
		})
	}

	if st := a.GetRulesPortStatus(); st.Enabled {
		route := fmt.Sprintf("%d 条分流规则，默认：%s", st.RuleCount, ruleDefaultActionLabel(s))
		endpoints = append(endpoints, LanEndpoint{
			Kind:       "rules",
			Name:       "域名分流端口",
			Port:       st.Port,
			ListenHost: s.RulePortHost(),
			Running:    st.Running,
			RouteDesc:  route,
			HasAuth:    s.RulePortHasAuth(),
			Username:   s.RuleListenUsername,
			LocalOnly:  s.RulePortLocalOnly,
			Error:      st.Error,
		})
	}

	return LanInfo{
		AllowLan:              s.AllowLan,
		AllowLanAnonymous:     s.AllowLanAnonymous,
		LanAuthExemptLoopback: s.LanAuthExemptLoopback,
		Addresses:             netutil.LanIPv4s(),
		Endpoints:             endpoints,
	}
}

// endpointError 把节点状态折成一句"为什么没在跑"。
//
// running 时为空；stopped（激活了但还没起来/刚停）给一句中性说明；
// error 时用后端已经算好的 detail（它才是可行动的那句）。
func endpointError(state, detail string) string {
	switch state {
	case StateError:
		if strings.TrimSpace(detail) != "" {
			return detail
		}
		return "启动失败（原因见日志）"
	case StateRunning:
		return ""
	default:
		return "尚未启动"
	}
}

// LanEndpointURL 拼一条可以直接粘进客户端的连接串（T2.3 的一键复制）。
//
// 【为什么由后端拼，而不是前端用 GetLanInfo 里的用户名自己拼】密码**不在**
// LanInfo 里（那是刻意的：它会被整份 JSON 送到 WebView 并可能进 DevTools 面板）。
// 需要带凭据的串时，前端调这个方法拿到字符串后立刻交给 CopySensitiveText
// 写进剪贴板并设 TTL 自动清理 —— 密码不落到 DOM，也不留在界面状态里。
//
// scheme 只接受 socks5 / http（这个口本来就是 mixed 协议，两种都通）。
func (a *App) LanEndpointURL(kind, id, host, scheme string) (string, error) {
	scheme = strings.ToLower(strings.TrimSpace(scheme))
	if scheme != "socks5" && scheme != "http" {
		return "", fmt.Errorf("不支持的协议 %q（只支持 socks5 / http）", scheme)
	}
	host = strings.TrimSpace(host)
	if host == "" {
		host = "127.0.0.1"
	}

	var (
		port     int
		username string
		password string
	)
	s := a.Settings()

	switch kind {
	case "node":
		a.mu.RLock()
		idx := a.cfg.Index(id)
		var n config.Node
		if idx >= 0 {
			n = a.cfg.Nodes[idx]
		}
		a.mu.RUnlock()
		if idx < 0 {
			return "", fmt.Errorf("节点不存在")
		}
		port, username, password = n.ListenPort, n.ListenUsername, n.ListenPassword
		if port == 0 {
			return "", fmt.Errorf("该节点还没有分配本地端口")
		}
	case "global":
		st := a.GlobalNodePortStatus()
		if !st.Enabled || st.Port == 0 {
			return "", fmt.Errorf("全局节点端口未启用")
		}
		port = st.Port
		a.mu.RLock()
		if idx := a.cfg.Index(st.NodeID); idx >= 0 {
			n := a.cfg.Nodes[idx]
			username, password = n.ListenUsername, n.ListenPassword
		}
		a.mu.RUnlock()
	case "rules":
		st := a.GetRulesPortStatus()
		if !st.Enabled || st.Port == 0 {
			return "", fmt.Errorf("分流端口未启用")
		}
		port, username, password = st.Port, s.RuleListenUsername, s.RuleListenPassword
	default:
		return "", fmt.Errorf("未知端点类型 %q", kind)
	}

	hostPort := net.JoinHostPort(host, strconv.Itoa(port))
	if username == "" || password == "" {
		return scheme + "://" + hostPort, nil
	}
	return scheme + "://" + url.UserPassword(username, password).String() + "@" + hostPort, nil
}
