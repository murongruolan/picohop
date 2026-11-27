package main

import (
	"fmt"

	"github.com/murongruolan/picohop/internal/app"
	"github.com/murongruolan/picohop/internal/netutil"
)

// GetLanInfo 返回「局域网怎么连」所需的全部信息（T2.3）。
//
// 【为什么单独开一个接口，而不是让前端拼】本机地址、哪些口在监听、绑的是
// 0.0.0.0 还是回环、要不要账密、出口是谁 —— 这四件事分别散在 settings /
// servers / globalPort / rulesPort 里，前端逐个查会有时序缝（查完 A、B 已变）。
//
// 【安全】不返回明文密码：复制带凭据的连接串走 CopySensitiveText 那套敏感路径。
func (a *API) GetLanInfo() app.LanInfo {
	if a.app == nil {
		// 应用尚未就绪时也要给出结构完整的空快照（前端不必到处判 nil）。
		return app.LanInfo{
			Addresses: []netutil.LanAddress{},
			Endpoints: []app.LanEndpoint{},
		}
	}
	return a.app.GetLanInfo()
}

// LanEndpointURL 返回一条带凭据的连接串（供「一键复制」直接交给敏感复制）。
//
// 【为什么不在前端拼】密码不在 GetLanInfo 的返回里（避免整份 JSON 进 DevTools）；
// 需要带账密的串时由后端拼好，前端立刻写剪贴板（CopySensitiveText 会设 TTL 清理）。
func (a *API) LanEndpointURL(kind, id, host, scheme string) (string, error) {
	if a.app == nil {
		return "", fmt.Errorf("应用尚未就绪")
	}
	return a.app.LanEndpointURL(kind, id, host, scheme)
}
