// Package config 定义 PicoHop 的配置模型、默认值、持久化与校验。
//
// 配置是纯 JSON，存放在 <dataDir>/config.json，方便手工查看与备份。
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// CurrentVersion 是当前配置结构的版本号。
//
//	v1：只有 front + upstreams（socks5 / http / wireguard 三种住宅上游）
//	v2：front + settings + nodes（8 种协议，每节点独立本地端口与前置选择）
//	v3：在 v2 之上**只新增**字段 —— 顶层 subscriptions，
//	    以及 Node 的订阅归属（subId / subOrder / subMissing / nameFromSub）。
//
// 【v3 为什么没有单独的迁移代码】纯新增字段，JSON 反序列化时缺字段就是零值，语义正好。
// 真正要小心的不是"怎么搬数据"，而是**别把 v2 配置当 v1 去迁移** ——
// 见 Load 里版本门槛那段注释（那是个会丢光所有节点的坑）。
const CurrentVersion = 3

// DefaultIdleTimeoutSec 是链路空闲断开的默认秒数（Settings.IdleTimeoutSec 为 0 或负数时用它）。
//
// 【为什么要有这个常量】这个默认值以前只写在 Default() 里，而 internal/proxy
// 又自己写死了一个 300 —— 两处一旦分叉，"用户看到的默认值"和"真正生效的值"
// 就会不一致。默认值只在这里定义一次，Default() / normalize() / Settings.IdleTimeout() 共用。
const DefaultIdleTimeoutSec = 300

// DefaultRealTestURL 是「真连接延迟」的默认测试地址。
//
// 【为什么是它】这是最通行的「真连接测试地址」，主流客户端一般也用它。
// 地址不同，量出来的延迟就不是一个口径：204 空响应
// 既不带响应体、也不额外跳转，最接近"一次纯粹的网络往返"。
//
// 【为什么只在这里定义一次】以前 Default() 里写了一个地址、internal/app 的兜底
// 又写死另一个，于是"设置里显示的默认值"和"空值时真正用的地址"不是同一个东西。
// 【为什么用明文 HTTP 而不是 HTTPS】延迟要量的是"一次纯粹的网络往返"。HTTPS 会把
// TLS 握手（跨境通常是 1~2 个额外往返、上百毫秒）算进每一份样本，于是数字整体偏高、
// 节点之间的差异也被压平 —— 实测同一个节点能差出 190ms，看不出谁快谁慢。
// 顺带把默认地址从 google 那条换掉：它常年不可达，测出来全是失败。
const DefaultRealTestURL = "http://cp.cloudflare.com/generate_204"

// DefaultRealTestAttempts 是「真连接延迟」的默认取样次数（结果取最小值）。
//
// 【为什么默认 2 次而不是 1 次】为了与主流客户端同口径 —— 它也是循环两次、取成功值
// 里的最小者。而"最小值"明显更小的真正原因是：第 2 次取样**复用了第 1 次已经建好的
// 连接**，量到的是"隧道建立之后一次 HTTP 往返"；第 1 次含建链、协议握手、TLS，
// 是冷连接。只测 1 次的话，同一个节点会比主流客户端高出几倍，用户会以为是我们慢。
const DefaultRealTestAttempts = 2

// MaxRealTestAttempts 是取样次数上限。再多只是拖长测试时间，最小值也不会更小。
const MaxRealTestAttempts = 5

// DefaultSpeedTestURL 是「速度」测试的默认下载地址。
//
// 【为什么换掉原来那条】原先默认的是 speed.cloudflare.com/__down?bytes=…，
// 它在**本机直连**时就返回 403（size_download=1），节点侧同样 403 —— 也就是
// "服务器收到了请求但拒绝服务"，与节点好坏毫无关系。可用户看到的是"速度：失败"，
// 而同一节点的真连接延迟明明是通的 —— 于是"链路很好"被读成"节点坏了"。
//
// 【本机直连实测（2026-10，直连、不经任何代理）】
//
//	curl -sS -D - -o NUL --max-time 4 https://cachefly.cachefly.net/100mb.test
//	HTTP/1.1 200 OK
//	content-type: application/octet-stream
//	content-length: 104857600
//	accept-ranges: bytes
//
// 选它的理由（按重要性排）：
//  1. **不带任何查询参数**。带参数的端点（Cloudflare 那条要 bytes=）只要参数
//     或路径规则一变就是 4xx，而 4xx 又极易被误读成"节点不通"；无参数就没有
//     这个余地 —— 缺陷的根因正是这种"参数化端点"，不该换个参数再赌一次。
//  2. 固定 100 MiB 大文件 + accept-ranges: bytes：任何采样窗口都读得满，不会
//     出现"文件太小、几秒就读完、速度被文件大小而不是链路限制"。
//  3. 是 CDN 端点而不是某一台源站：全球都有就近节点，跨境节点量到的是链路速度，
//     而不是"某个远端机房的上传带宽"。
//  4. HTTPS：测速数字不该被中间的透明缓存/劫持改写（明文 HTTP 在部分网络里会被
//     缓存甚至改写，量出来的是缓存而不是链路）。
//
// 【直连能通 ≠ 走节点一定通】出口所在国家/机房仍可能被该 CDN 拒绝（403/451）、
// 或者该 CDN 在那边根本没有节点。所以这只是一个**默认值**，不是保证：
// internal/app 里另有"配置的地址被 4xx 拒绝时改用这个默认地址再试一次"的兜底，
// 而失败本身**不会**把节点判成无效（见 internal/app/test.go 的测速分支）。
const DefaultSpeedTestURL = "https://cachefly.cachefly.net/100mb.test"

// SpeedTestFallbackURLs 是「速度」测试在**默认地址也不可用**时依次改用的地址。
//
// 【为什么必须是一个列表，而不是再换一条默认地址】实测（2026-10，对真实订阅里
// kc 分组的 4 个香港节点，同一时刻、同一客户端）：
//
//	cachefly.cachefly.net（上一版的默认）—— 1 个节点 200 + **25 字节**的错误页
//	                                            （算出 0.02 MB/s 的假数字），
//	                                            另 3 个节点直接 EOF；
//	speed.cloudflare.com/__down?bytes=…（更早的默认）—— 4 个节点**全部** 403，
//	                                            而这条在**本机直连**时同样 403；
//	proof.ovh.net/files/100Mb.dat —— 4 个节点**全部**成功，5.3–7.4 MB/s。
//
// 结论不是"再挑一条更好的地址"（那只是把赌注换到另一条线上，下一次它变了一样
// 会误判成"节点坏了"），而是"**单点依赖**本身就是这个缺陷的根因"。所以默认值
// 之外留一条短的备用链：默认那条拿不到测速数据时，自动换下一条再试一次。
//
// 【顺序与代价】每多试一条就多花一个采样窗口与几十 MiB 流量，所以列表刻意很短，
// 而且只在"地址的问题"上才会走到（判据见 tester.IsEndpointProblem：4xx、
// 极小响应、TLS 握手失败、域名解析失败、超时）。节点根本不通时一条都不会多试。
//
// 【为什么第一条是 OVH】上表那次实测里唯一在 4 个节点上全部拿到完整 20 MiB 的
// 地址。它单个主机、不带查询参数、支持 Range（206），这三点正是我们要的。
// 后面两条按"能拿到数据"的实测顺序排（第二条在 1 个节点上能给 25 字节错误页，
// 第三条在部分区域可用）。
var SpeedTestFallbackURLs = []string{
	"https://proof.ovh.net/files/100Mb.dat",
	"https://cachefly.cachefly.net/100mb.test",
	"https://speed.cloudflare.com/__down?bytes=104857600",
}

// DefaultSpeedTestSeconds 是单节点测速的默认采样时长（秒）。
//
// 【为什么从 8 抬到 10】这是照着主流客户端的默认值定的，为的是**两边输入同一批
// 节点时数字可比**：它的单次测速超时默认就是 10 秒（设置界面里可选的档位从 10
// 起，读取配置时小于 10 的一律抬到 10），我们原来那个 8 秒会让同一节点系统性
// 偏低约 20%，用户一对比就是"我们慢"。
//
// 【抬到 10 不会多花流量】真正的流量闸门是 DefaultSpeedTestMaxMiB：快链路在到
// 达那个字节上限时就停了，窗口还有几秒根本不走。窗口只决定"慢链路最多等多久"，
// 对它们来说 8 秒还是 10 秒都是一次连接的成本，而不是每秒乘以带宽的成本。
//
// 它与设置界面里显示的那个默认值是同一个数，改这里就够。
const DefaultSpeedTestSeconds = 10

// DefaultSpeedTestMaxMiB 是单节点测速的**字节上限**默认值（MiB）。
//
// 【为什么必须有这道闸门】只有"时间窗口"一道闸门时，每个节点实际下载多少完全
// 由带宽决定：窗口 10 秒、链路 30 MB/s，一个节点就是 300 MB。按流量计费的机场
// 订阅上，测 68 个节点等于白跑好几 GB —— 这是使用者实报的问题。
//
// 【为什么是 20】它要在两个方向上都说得过去：
//
//	省流量：比"窗口内能拉多少拉多少"少得多。参考实现的默认测速地址是一份
//	50 MB 的固定文件、没有字节上限（快链路就是把整份下完），我们 20 MiB
//	就是它的四成；而带宽越高省得越多（20 MiB 是硬上限）。
//	测得准：采样窗口里要有足够多的数据，第一块的突发与 TCP 慢启动才不会主导
//	读数。20 MiB 在 10 秒窗口内意味着"能测到 2 MB/s 以上"，而它只对应
//	2–5 秒的传输，既有几秒的稳态，也远大于内核缓冲那几十 KiB。
//
// 【20 MiB 的代价要说清楚】比它更快的链路会在到达上限时提前停，读数因此是
// 一个**下限**（"至少这么快"）。这是省流量换来的取舍，用户可以在设置里调大
// （甚至调到上限之外的大值）；默认值选保守的那一边，是因为"自己的流量账单"
// 用户看得见，而"速度数字偏低 10%"他看不见。
const DefaultSpeedTestMaxMiB = 20

// MaxSpeedTestMiB 是字节上限的允许上限（MiB）。
//
// 它只是防呆：这个值写错一个数量级（例如 2000000）就等于把"省流量"这件事
// 彻底关掉，而界面上看不出异常。1 GiB 已经远大于任何一次测速需要的样本量。
const MaxSpeedTestMiB = 1024

// DefaultLogMaxMiB 是日志文件总占用上限的默认值（MiB），0 表示不清理。
//
// 【为什么是 20】它与 internal/app 的单文件上限 4 MiB 是配套的：
// 20 MiB / 4 MiB = 5，正好是"1 个当前文件 + 4 个轮转文件"，见那里的注释。
// 界面设置里的数字就是它的倍数关系，两处要一起改。
const DefaultLogMaxMiB = 20

// Settings 是全局设置。
//
// 刻意保持精简：只保留主流客户端里我们**切实会用到**的项，
// 不照搬它们臃肿的设置面板。
type Settings struct {
	// DefaultListenHost 是新增节点时默认填写的本地监听地址。
	DefaultListenHost string `json:"defaultListenHost"`
	// AllowLan 为真时监听 0.0.0.0（供局域网其它设备使用）。
	// 默认 false：只监听回环，既安全，又不会每次启动都弹 Windows 防火墙提示。
	AllowLan bool `json:"allowLan"`

	// AllowLanAnonymous 为真时，允许「允许局域网」下的节点**不配鉴权**也能启动。
	//
	// 【为什么默认 false】审查 #22 的结论是"宁可不启动，也不在局域网上开匿名代理"。
	// 打开局域网 = 0.0.0.0 = 同网段任何人都能借这台机器出去，流量与额度全算用户的。
	// 所以默认保持 fail-closed；这一位是用户**显式点开**之后才生效的例外。
	//
	// 【它只放开"拦截"，不改变"鉴权"】已配齐账密的节点仍然照旧校验；
	// 没配的节点变成免密。两者可以共存 —— 这正是"可选是否设账密"的落点。
	//
	// omitempty：为假时不写进 config.json，老配置与他人机器上都不会多出这个键。
	AllowLanAnonymous bool `json:"allowLanAnonymous,omitempty"`

	// LanAuthExemptLoopback 为真时，来自 127.0.0.1/::1 的连接**跳过**账号密码校验。
	//
	// 【为什么需要它】Windows 的"系统代理"存在注册表里，格式只有 host:port，
	// **没有地方填账号密码**。节点一旦配了本地端口鉴权，本机系统代理就直接不可用：
	// 它不是"用户忘了填"，而是根本没法填。结果就是"开了局域网鉴权，本机反而断流"。
	//
	// 【默认 false 的理由】既有语义是"配了账密就一律要认证"，改成默认免密会让
	// 所有老配置的安全预期悄悄变化（本机上的其它用户/恶意程序也能直接借用）。
	// 所以做成显式开关，由用户在界面里自己点。
	//
	// 非回环来源（真正的局域网设备）**永远**照旧校验，这一位不影响它们。
	LanAuthExemptLoopback bool `json:"lanAuthExemptLoopback,omitempty"`

	// PortStart 是新增节点时的本地端口起始值。
	PortStart int `json:"portStart"`

	// IdleTimeoutSec 是链路空闲多久后自动断开，0 表示用默认值
	// （DefaultIdleTimeoutSec）。取用时请走 Settings.IdleTimeout()，
	// 别自己乘 time.Second —— 那样会把 0 当成"永不超时"。
	IdleTimeoutSec int `json:"idleTimeoutSec"`

	// AutoActivateOnLaunch 为真时，程序启动后自动激活上次处于激活状态的节点。
	//
	// 注意：这与"注册开机自启动"完全无关 —— 本程序任何情况下都不注册自启动。
	AutoActivateOnLaunch bool `json:"autoActivateOnLaunch"`

	// ---- 测试 ----
	// TCPTestTimeoutMs 是 TCP 延迟测试的超时。
	TCPTestTimeoutMs int `json:"tcpTestTimeoutMs"`
	// TestConcurrency 是批量测试时的并发数。
	TestConcurrency int `json:"testConcurrency"`
	// RealTestURL 是"真连接延迟"要请求的地址，应返回 204/200 且极小的响应体。
	RealTestURL string `json:"realTestUrl"`
	// RealTestAttempts 是"真连接延迟"的取样次数，结果取这些样本里的最小值。
	// 0 表示用默认值（DefaultRealTestAttempts）—— 见该常量的注释：第 2 次起会
	// 复用连接，所以"最小值"对应的是隧道建立之后的往返，与主流客户端同口径。
	RealTestAttempts int `json:"realTestAttempts"`
	// SpeedTestURL 是测速用的下载地址。
	SpeedTestURL string `json:"speedTestUrl"`
	// SpeedTestSeconds 是单节点测速的采样时长（秒）。
	SpeedTestSeconds int `json:"speedTestSeconds"`
	// SpeedTestMaxMiB 是单节点测速的字节上限（MiB）：下载到这么多就提前停。
	//
	// 【为什么时间与大小两道闸门都要留着】它们管的是两件不同的事：
	// 时间闸门兜住"慢链路"（连得通但拉不动，不能无限等），大小闸门兜住
	// "快链路"（几秒就是几百 MB，不能不设上限）。少了任一道，另一类节点
	// 就会把流量或时间吃光 —— 详见 tester.Speed 的注释。
	//
	// 0 或负数 = 没设过，由 normalize() 填 DefaultSpeedTestMaxMiB（与
	// SpeedTestSeconds 同一套"0 = 用默认值"的约定，取用时不必再判）。
	SpeedTestMaxMiB int `json:"speedTestMaxMiB"`

	// ---- 界面 ----
	// Theme: system / light / dark
	Theme string `json:"theme"`
	// NotificationDurationMs 是通知的停留时长，0 表示不自动关闭。
	NotificationDurationMs int `json:"notificationDurationMs"`
	// LogLines 是界面日志面板保留的最大行数。
	LogLines int `json:"logLines"`

	// LogMaxMiB 是 data\ 下日志文件的**总占用上限**（MiB），0 = 不清理。
	//
	// 【为什么是"大小"而不是"按天"】日志量的驱动因素是连接条数，不是时间：
	// 一天可能只写几十行，也可能因为某个程序疯狂重连写满几百 MB。按天分文件
	// 只解决"单个文件别太大"，挡不住总量；只有大小上限才能兜住磁盘占用。
	//
	// 【为什么 0 表示不清理】与项目里其它"0 = 用默认值"的字段不同，这里 0 是一个
	// 有意义的选择（用户想留全量日志去排查）。默认值由 Default() / normalize() 填
	// DefaultLogMaxMiB，所以"没设过"不会落进这个分支。
	//
	// 取用时请走 internal/app 的日志轮转逻辑（它按这个值算保留几个轮转文件），
	// 负数一律当 0 处理。
	LogMaxMiB int `json:"logMaxMiB"`

	// IPInfoURL 是"我的 IP 信息"里**详情/地区**查询用的接口地址；
	// 空表示用内置默认值（https://ipinfo.io/{ip}/json —— 实测直连可用且字段齐全）。
	//
	// 【注意语义】它**只管详情**：IP 本身由三个取证源并行定出来（见 internal/app/ipinfo.go
	// 的 defaultIPSources），改这个地址不会改变 IP 的取值规则。
	// 之所以是"按 IP 查"的接口：取证定出 IP 后带着它去查地区，
	// 这样详情不受本机那层代理影响（查的是给定 IP，不是"调用方自己"）。
	// {ip} 占位符会被替换成定出来的 IP；填成不带占位符的地址也能用
	// （那就退化成"查调用方自己的 IP"，解析完全一样）。
	//
	// 做成可配置是因为这类免费接口随时可能限流或失效，换一个不该要改代码。
	IPInfoURL string `json:"ipInfoUrl"`

	// ---- 全局节点 / 系统代理 ----
	//
	// 与主流客户端一样的两种用法：
	//   分端口模式：每个节点各开一个本地端口，自己把程序指到某个端口；
	//   全局代理模式：把 Windows 系统代理指到**全局节点**的端口，全机走它。
	//
	// GlobalNodeID 只能有一个（空 = 未设置）。
	// SystemProxy 为真时表示"全局代理模式开着" —— 注意它**不**在启动时自动恢复：
	// 上次退出时若指向的端口已经没人监听，自动恢复等于把浏览器指向死端口。
	// 启动时先还原系统代理、把这个开关置回 false，由用户点一下再开（见 docs）。
	GlobalNodeID string `json:"globalNodeId"`
	SystemProxy  bool   `json:"systemProxy"`

	// GlobalNodePort 是「全局节点端口」：给全局节点**单独**开一个固定的本地
	// mixed 端口（SOCKS5 + HTTP），只要程序在跑、全局节点还在，它就一直在监听。
	//
	// 【为什么要有它，而不是复用节点自己的监听口】节点端口（Node.ListenPort）的
	// 生命周期与"这个节点有没有被激活"绑在一起：没激活就没有监听，
	// 于是"全局代理模式"必须先把全局节点激活才能开（见 desktop 的
	// SetSystemProxyMode 会拒绝未运行的全局节点）。而使用者的诉求正好相反：
	// **不管全局节点是否激活**，只要把程序/浏览器指到这个固定端口，
	// 就应该从全局节点出去。所以它是一个**独立**的监听器：自己建一条到全局节点的
	// 链路（见 internal/app/globalport.go），既不需要该节点 Active，
	// 也不占用、不依赖该节点自己的 ListenPort。
	//
	// 0 = 关闭（默认 0）。负数按 0 处理（不监听），由 Validate 报给用户看。
	// 与其他本地监听口的冲突（任何节点的 listenPort、前置代理端口）由 Validate
	// 拦下 —— 那种冲突一定会导致"有一个监听起不来"，属于配置错误。
	//
	// 【为什么没有 omitempty】这个键**在不在**就是"用户有没有显式设过它"的判据
	// （见下一个字段）。省掉一个 0 会让"用户显式关掉"在重启后退化回"从没设过"，
	// 那个被他关掉的端口会在下次设置全局节点时自己长回来。
	GlobalNodePort int `json:"globalNodePort"`

	// GlobalNodePortExplicit 记录用户**有没有显式设过**这个端口。
	//
	// 【为什么非要单独记一个布尔，不能拿"端口 == 0"当判据】
	// 需求要求区分两种 0：
	//   从未设置过 —— 首次把某个节点设为全局节点时，自动分配一个空闲端口；
	//   用户显式设成 0（= 关闭）—— 尊重他，**不要**再自动分配。
	// 反序列化后两者都是 0，分辨不出来，必须有额外信息。这里沿用
	// logMaxMiBKeyPresent 那套"看 JSON 里有没有这个键"的思路 ——
	// 但**不能照抄**：那一位是 int（能用 omitempty 表示"没这个键"），
	// 而 bool 没有"缺省"这一说，永远会被写出来。所以做法是：
	// 把探测到的结论**落成这个字段**，让它自己当权威（Load 里那段只兜
	// "老配置被手工写过 globalNodePort 键"这一种历史情形，且要求值非 0）。
	//
	// 【omitempty 是为了"没设过"时不污染配置文件】为假时不写，文件里就干净；
	// 为真（含用户显式设成 0）时一定写出来，重启之后这份记忆还在。
	GlobalNodePortExplicit bool `json:"globalNodePortSet,omitempty"`

	// 【已删除】EngineMode（json engineMode）曾经用来在 sing-box 与 mihomo 之间切内核。
	// sing-box 摘除后只剩 mihomo 一个内核，没有可切的东西 —— 设置里那个开关也随之删除。
	// 老配置里残留的 engineMode 字段会被 JSON 反序列化**忽略**（不需要迁移代码），
	// 这与它历史上"空串 = sing-box"的默认值无关了。理由见 docs/MIHOMO_MIGRATION.md。

	// ---- 域名分流（第一期） ----
	//
	// 【它是什么】一个**独立的规则入口端口**：从 RulePort 进来的连接，按
	// Rules 这张表决定直连还是走某个节点。**每节点端口与「全局节点端口」
	// 一个字都不改** —— 它们仍然是"连哪个口就走哪个节点"，规则只在分流端口
	// 上生效（优先级：显式端口 > 规则）。这条边界在界面上也要写清楚。
	//
	// 【为什么必须是一个新端口，而不是给节点端口加规则】节点端口上"走哪个
	// 节点"是用户点端口时就已经决定的事（他指到 10810 就是要那个节点）。
	// 让规则去改写它会得到一个没有正确答案的冲突：同一个端口既是显式出口
	// 又是规则入口。分开之后，两边的语义各自保持单义。
	//
	// RulePort 是分流端口号，**0 = 关闭**（默认 0）。
	//
	// 【0 = 关闭是显式语义，不需要额外记"设过没有"】与 GlobalNodePort 不同：
	// 那个端口有"首次设置全局节点时自动分配"的行为，所以必须区分"从没设过"
	// 与"用户显式设成 0"（见 GlobalNodePortExplicit）。分流端口没有任何自动
	// 分配 —— 一定得用户自己填 —— 于是两种情况的**行为完全相同**（都=关闭），
	// 再存一位只是多一处会漂移的状态。老配置里没有这个键，反序列化后就是 0，
	// 也就自然是"关闭、行为与改动前一致"。
	//
	// 【为什么没有 omitempty】0 时的含义就是"关闭"，写出来让用户一眼看到
	// 这里还有个分流端口；省掉它反而会让手工编辑配置的人不知道有这个东西。
	RulePort int `json:"rulePort"`

	// Rules 是域名分流规则表，**顺序敏感**（自上而下、首个命中）。
	//
	// 空 = 没有规则，此时分流端口上的所有连接都走 RuleDefaultActionRaw。
	Rules []Rule `json:"rules"`

	// RuleDefaultActionRaw 是"所有规则都没命中"时的动作：空 = 直连。
	//
	// 【为什么字段名带 Raw、取值走 RuleDefaultAction()】"空 = 直连"这条约定
	// 必须只有一份实现（那里的注释解释了为什么默认直连），调用方不该各自
	// 再去判一遍空串。字段名带 Raw 是为了不与那个方法重名。
	RuleDefaultActionRaw string `json:"ruleDefaultAction"`

	// RuleListenUsername / RuleListenPassword 是分流端口的**可选**本地端口鉴权。
	//
	// 【为什么必须有】分流端口以前是"虚拟节点、没有鉴权字段"：打开「允许局域网」
	// 之后它就既无凭据、又被强制绑 0.0.0.0，于是被审查 #22 直接拦下 ——
	// 用户只是想共享一个节点，本机原本好好的分流端口却跟着挂掉。
	// 补上这两个字段之后，它才和节点端口一样能"要么配账密、要么显式匿名"。
	//
	// 判据与节点完全同款：**用户名与密码都非空才算配齐**（见 RulePortHasAuth）。
	// omitempty：没配时不写进 config.json。
	RuleListenUsername string `json:"ruleListenUsername,omitempty"`
	RuleListenPassword string `json:"ruleListenPassword,omitempty"`

	// RulePortLocalOnly 为真时，分流端口**永远只监听 127.0.0.1**，
	// 与全局的「允许局域网」无关。
	//
	// 【为什么需要这一档】"我只想给局域网共享某个节点，但分流端口只想本机用"
	// 是一个非常自然的需求。没有这一位时，用户只能在"开局域网 → 分流口被拦"
	// 与"开局域网免密 → 分流口整段匿名"之间二选一。默认 false 保持旧配置语义。
	RulePortLocalOnly bool `json:"rulePortLocalOnly,omitempty"`

	// ---- 底部栏目 ----
	//
	// 这三项是界面的布局偏好，跟着配置一起走：
	//
	//	BottomPanelView  当前视图：traffic / network / logs / sites / connections
	//	BottomPanelHeight 展开时身体的高度（像素）
	//	BottomPanelOpen  是否展开
	//
	// 空/0 由界面侧补默认值（logs / 200 / false），不在这里塞默认值 ——
	// 免得"用户真的把高度调到 0"和"没设过"混在一起。
	BottomPanelView   string `json:"bottomPanelView"`
	BottomPanelHeight int    `json:"bottomPanelHeight"`
	BottomPanelOpen   bool   `json:"bottomPanelOpen"`

	// ---- 全局快捷键 ----
	//
	// 空字符串表示"用默认值"；要**关掉**某一条请显式写 "none"。
	// （不用空字符串表示关闭，是因为"空"在迁移与老配置里天然等同于"没设过"。）
	//
	// ShortcutToggleWindow 显示/隐藏主窗口。
	ShortcutToggleWindow string `json:"shortcutToggleWindow"`
	// ShortcutToggleAll 激活全部节点；若已有节点在跑则全部停止。
	//
	// 默认**不用** Ctrl+Alt+A —— 那个组合被微信/QQ 的截图占用了（用户实测冲突）。
	ShortcutToggleAll string `json:"shortcutToggleAll"`

	// ---- 机场订阅 ----
	//
	// SubscriptionUserAgent 是下载订阅时用的 UA；空 = 内置默认值
	// （config.DefaultSubscriptionUA）。
	//
	// 【为什么必须能改】机场普遍按 UA 决定给你什么格式、甚至给你哪些节点：实测同一家
	// 机场，clash 系 UA 拿到的是含 hysteria2 的超集，v2ray 系 UA 只给一个子集。
	// 各家机场认的字符串五花八门，用户遇到"导入只有几个节点/报错"时最有效的动作
	// 就是换个 UA，所以它必须是设置项而不是写死的常量。
	SubscriptionUserAgent string `json:"subscriptionUserAgent"`
}

// IdleTimeout 返回链路空闲多久自动断开（对应界面「网络设置 → 空闲自动断开」）。
//
// 【为什么必须走这个方法，而不是直接用 IdleTimeoutSec】
// 存储形式是"秒 + 0 表示没设过"，而下游中继（internal/proxy.Relay）里
// idle <= 0 的含义是**不设空闲超时**（连接永远不断）。直接透传 0 就把
// "没设过"变成了"永不超时" —— 从"15 秒就断"翻到另一个极端：死连接再也不回收。
// 所以 0 和负数一律按默认值处理（fail-closed），调用方不要再自己去乘 time.Second。
func (s Settings) IdleTimeout() time.Duration {
	sec := s.IdleTimeoutSec
	if sec <= 0 {
		sec = DefaultIdleTimeoutSec
	}
	return time.Duration(sec) * time.Second
}

// GlobalNodePortEnabled 说明「全局节点端口」是不是开着的。
//
// 【判据只有端口号，不看有没有设全局节点】"端口开着但全局节点被删了"是一个
// 真实存在、且必须能表达出来的中间态（见 internal/app/globalport.go 的
// reconcileGlobalNodePort）：那时监听器不该起、日志里要说明原因。
// 把"有没有节点"并进这个判据，调用方就分不清"用户关了"和"用户开着但节点没了"，
// 于是要么少记一条日志、要么把两种状态混成一个。
//
// 0 与负数一律当"关闭"（负数多半是手工把配置文件改坏了，Validate 会报出来）。
func (s Settings) GlobalNodePortEnabled() bool { return s.GlobalNodePort > 0 }

// GlobalNodePortHost 返回「全局节点端口」实际监听的地址。
//
// 【为什么与节点端口用同一套规则】这个端口就是"节点的 mixed 口换个固定号"，
// 两者对局域网的暴露程度应当一致：打开「允许局域网」时一起对局域网开放，
// 关着时一起只监听回环。规则只能有一份，否则就会出现"节点拉回了回环、
// 这个口却还开在 0.0.0.0 上"的缝。
//
// 注意监听地址非回环时，proxy.NewServer 会要求配齐本地端口鉴权否则拒绝启动
// （审查 #22）——这条对全局节点端口同样生效：宁可这个口起不来并在日志里说明，
// 也不能在局域网上开一个匿名代理。
func (s Settings) GlobalNodePortHost() string {
	if s.AllowLan {
		return "0.0.0.0"
	}
	return "127.0.0.1"
}

// LocalListenPorts 返回本项目**所有会去 bind 的本地端口** -> 占用它的东西。
//
// 全局节点端口与分流端口都必须与它们全部错开（Validate 会拦住冲突）。这里是
// "本项目自己已经占了哪些口"的唯一一份清单：节点端口、全局前置代理端口、
// 全局节点端口、分流端口。谁将来再多一个本地监听口，都应该加进这张表 ——
// 端口冲突只有一个判据，散成几处各判一次，就一定会漏。
func (c *Config) LocalListenPorts() map[int]string {
	byKey := c.localListenPorts()
	out := make(map[int]string, len(byKey)+2)
	for p, who := range byKey {
		out[p] = listenOwnerLabel(who)
	}
	// 这两个口自己也算一个（界面展示"这个口归谁"时用得着）。校验那边要的是
	// **除自己以外**的占用者，见 localListenPorts 的注释。
	if c.Settings.GlobalNodePortEnabled() {
		out[c.Settings.GlobalNodePort] = "全局节点端口"
	}
	if c.Settings.RulePortEnabled() {
		out[c.Settings.RulePort] = "分流端口"
	}
	return out
}

// 本项目的本地监听口在占用表里的键。用常量而不是字面量：Validate 要按这些键
// 把"是不是我自己占的"排除掉（见 validListenOwner），写错一个字就会让
// "自己和自己冲突"永远报不出来。
const (
	portOwnerGlobalNode = "globalNodePort"
	portOwnerRulePort   = "rulePort"
	nodePortOwnerPrefix = "node:"
)

// listenOwnerLabel 把占用表的键翻成人能读的一行（界面展示用）。
func listenOwnerLabel(key string) string {
	switch {
	case key == portOwnerGlobalNode:
		return "全局节点端口"
	case key == portOwnerRulePort:
		return "分流端口"
	case strings.HasPrefix(key, nodePortOwnerPrefix):
		return "节点「" + strings.TrimPrefix(key, nodePortOwnerPrefix) + "」"
	default:
		return key
	}
}

// localListenPorts 返回一张 port -> 占用者键 的表。
//
// 【键为什么是"机器可读的键"而不是显示名】校验要回答两个**不同**的问题：
//   - "全局节点端口撞上别人了吗" → 撞上任何别人都是错误；
//   - "分流端口撞上别人了吗"     → 同上，但**得排除它自己**，否则查到的
//     永远是它自己，一条冲突都报不出来。
//
// 后者必须能判断"这个占用者是不是我要校验的那个口自己"，所以每个口先有一个
// 稳定的键，显示名由 listenOwnerLabel 现翻。以前这里存的是显示名，靠字符串
// 比较来排除自己 —— 那种写法一改文案就静默失效（比如"节点「X」"里多一个空格）。
func (c *Config) localListenPorts() map[int]string {
	out := map[int]string{}
	for _, n := range c.Nodes {
		if n.ListenPort <= 0 {
			continue // 未分配端口（订阅节点）不会 bind，不算占用
		}
		name := strings.TrimSpace(n.Name)
		if name == "" {
			name = "未命名节点"
		}
		out[n.ListenPort] = nodePortOwnerPrefix + name
	}
	// 前置代理也是本机的一个端口：撞上它就是"自己拨自己"的环路
	// （与 internal/app/ports.go 的 allocatorLocked 同一个理由）。
	if c.Front.Type == FrontTypeSocks5 || c.Front.Type == FrontTypeHTTP {
		if c.Front.Port > 0 {
			out[c.Front.Port] = "全局前置代理"
		}
	}
	return out
}

// validListenOwner 报告 port 被本项目的**哪一个**本地监听口占着（不含 who 自己）。
//
// who 取 portOwnerGlobalNode / portOwnerRulePort（校验那两个口时用），
// 或空串（"追查任何占用者"的场合）。
//
// 返回的第二个值表示"确实被占了"。[为什么用 bool 而不是比较文案]
// 调用方要判的是"撞没撞上"，不是"撞上的是哪一句文案"，见 localListenPorts 的注释。
func (c *Config) validListenOwner(port int, who string) (string, bool) {
	if port <= 0 {
		return "", false
	}
	if owner, ok := c.localListenPorts()[port]; ok && owner != who {
		return listenOwnerLabel(owner), true
	}
	if who != portOwnerGlobalNode && c.Settings.GlobalNodePortEnabled() && c.Settings.GlobalNodePort == port {
		return "全局节点端口", true
	}
	if who != portOwnerRulePort && c.Settings.RulePortEnabled() && c.Settings.RulePort == port {
		return "分流端口", true
	}
	return "", false
}

// Config 是完整的应用配置。
type Config struct {
	Version  int      `json:"version"`
	Front    Front    `json:"front"`
	Settings Settings `json:"settings"`
	Nodes    []Node   `json:"nodes"`

	// Subscriptions 是机场订阅。节点用 Node.SubID 归属到这里的某一条（软关联，
	// 和"手动添加的节点 SubID 为空"一起表达两种来源）。
	Subscriptions []Subscription `json:"subscriptions,omitempty"`

	// Path 记录配置文件自身路径（不参与序列化）。
	Path string `json:"-"`
}

// Default 返回内置默认配置。
func Default() *Config {
	return &Config{
		Version: CurrentVersion,
		Front: Front{
			Type:      FrontTypeSocks5,
			Host:      "127.0.0.1",
			Port:      10808,
			TimeoutMs: 10000,
		},
		Settings: Settings{
			DefaultListenHost:      "127.0.0.1",
			AllowLan:               false,
			PortStart:              10810,
			IdleTimeoutSec:         DefaultIdleTimeoutSec,
			AutoActivateOnLaunch:   true,
			TCPTestTimeoutMs:       5000,
			TestConcurrency:        8,
			RealTestURL:            DefaultRealTestURL,
			RealTestAttempts:       DefaultRealTestAttempts,
			SpeedTestURL:           DefaultSpeedTestURL,
			SpeedTestSeconds:       DefaultSpeedTestSeconds,
			SpeedTestMaxMiB:        DefaultSpeedTestMaxMiB,
			Theme:                  "system",
			NotificationDurationMs: 4000,
			LogLines:               500,
			LogMaxMiB:              DefaultLogMaxMiB,

			ShortcutToggleWindow: "Ctrl+Alt+C",
			// 不用 Ctrl+Alt+A：微信/QQ 的截图占着它
			ShortcutToggleAll: "Ctrl+Alt+Shift+A",
		},
		Nodes: []Node{},
	}
}

// ------------------------------------------------------------------
// 校验
// ------------------------------------------------------------------

// Issue 是一条配置问题。
type Issue struct {
	Scope   string `json:"scope"` // 节点 ID 或 "前置代理"/"设置"
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (i Issue) Error() string { return i.Scope + ": " + i.Message }

// Validate 做完整的配置校验：类型、端口范围、端口重复、必填字段、
// 前置引用是否存在、前置链是否成环。
//
// 返回全部问题而不是遇到第一个就返回，便于界面一次性展示。
func (c *Config) Validate() []Issue {
	var issues []Issue
	add := func(scope, field, format string, args ...any) {
		issues = append(issues, Issue{Scope: scope, Field: field, Message: fmt.Sprintf(format, args...)})
	}

	// ---- 全局前置代理 ----
	switch c.Front.Type {
	case FrontTypeSocks5, FrontTypeHTTP:
		if strings.TrimSpace(c.Front.Host) == "" {
			add("前置代理", "host", "地址不能为空")
		}
		if err := validPort(c.Front.Port); err != nil {
			add("前置代理", "port", "%v", err)
		}
	case FrontTypeDirect:
		// 直连模式下无需任何字段
	default:
		add("前置代理", "type", "不支持的前置类型 %q（可选 socks5 / http / direct）", c.Front.Type)
	}

	// ---- 节点列表 ----
	seenPort := map[int]string{}
	seenName := map[string]bool{}
	seenID := map[string]bool{}

	for i := range c.Nodes {
		// 【这里是读路径，一行都不许写配置】
		// 所以取**值拷贝**而不是 &c.Nodes[i]：即使后人误加了一句回写，
		// 也伤不到共享的那份配置（写回只改到这个局部副本，不会静默生效）。
		//
		// 为什么较真：App.Validate 持的是 RLock，而 RLock 允许**多个读者同时进入**。
		// 本函数历史上会就地补 ID、补协议、补监听地址 —— 于是"点一下校验"和并发的
		// 读者（节点列表、每秒统计、Save 时的序列化）会对同一片内存一读一写，
		// 是实实在在的 data race。补默认值是**改配置**，只能由显式写入路径做：
		// 载入走 normalize()，新增/更新节点走 App.AddNode / App.UpdateNode
		// （两者都调 Config.NormalizeNode）。别再把这些补丁挪回来。
		n := c.Nodes[i]
		scope := n.Name
		if strings.TrimSpace(scope) == "" {
			scope = fmt.Sprintf("节点 #%d", i+1)
		}

		// 缺 ID 不再偷偷补（那就是写配置），直接报出来。
		// 正常路径下不可能为空：Load -> normalize()、AddNode / UpdateNode -> NormalizeNode
		// 都会补 ID；能走到这里说明配置被手工改坏了，值得让用户看见。
		if strings.TrimSpace(n.ID) == "" {
			add(scope, "id", "内部 ID 缺失（配置可能被手工改过）；重新载入配置会自动补齐")
		} else if seenID[n.ID] {
			add(scope, "id", "内部 ID 重复：%s", n.ID)
		}
		seenID[n.ID] = true

		if strings.TrimSpace(n.Name) == "" {
			add(scope, "name", "别名不能为空")
		} else if seenName[n.Name] {
			add(scope, "name", "别名重复：%s", n.Name)
		}
		seenName[n.Name] = true

		// 空协议按 socks5 处理（与 NormalizeNode / normalize() 同一规则），
		// 但只在**局部变量**上取默认值，不回写 n.Protocol。
		proto := ProtocolOrDefault(n.Protocol)
		if !IsSupportedProtocol(proto) {
			add(scope, "protocol", "不支持的协议 %q", n.Protocol)
		}

		// 本地监听端口
		//
		// 【"未分配"对任何节点都是正常状态】订阅导入的节点默认不占端口；手动节点也可以
		// 通过右键菜单「端口置于未分配」回到这个状态。所以这里一律放行，不占 seenPort。
		// 但"未分配却又处于激活"是明确错误，必须报出来：它一定起不来（startNode 会拒绝），
		// 让用户带着错误配置去点启动只会更迷惑。
		if n.PortPending() && !n.Active {
			// 跳过端口校验，也不占 seenPort
		} else if err := validPort(n.ListenPort); err != nil {
			add(scope, "listenPort", "%v", err)
		} else {
			if prev, dup := seenPort[n.ListenPort]; dup {
				add(scope, "listenPort", "本地端口 %d 已被「%s」占用，不能重复", n.ListenPort, prev)
			}
			seenPort[n.ListenPort] = scope
		}
		// 监听地址：这里以前会把空值补成 Settings.DefaultListenHost —— 那也是写配置，
		// 已挪到写入路径的 NormalizeNode。校验本身不需要它：
		// 下游真正决定监听地址的是 ListenHostEffective，它对空值有 fail-closed 兜底。

		// 分组归属
		//
		// 只查"用户显式设过的那个分组还在不在"：空了会让人以为节点丢了。
		// 判据用 Node.HasGroup —— 订阅节点上的 Group 是脏数据（它的归属由 SubID
		// 推导），在这里报出来只会是噪音。
		if n.HasGroup() && c.FindSubscription(n.Group) == nil {
			add(scope, "group", "所属分组已不存在（可能这条订阅已被删除）")
		}

		// 前置引用
		kind := n.FrontKind()
		if kind != FrontDirect && kind != FrontGlobal {
			if !seenExists(c.Nodes, kind) {
				// 引用了一个还不存在的节点：可能是"后添加的节点还没保存"，
				// 也可能是被前置的节点已被删除。两种都提示，让用户自己决定。
				add(scope, "front", "前置节点不存在（%s），请重新选择", kind)
			}
			if kind == n.ID {
				add(scope, "front", "不能把自己当作前置节点")
			}
		}

		// 远端服务器
		if proto == ProtocolWireGuard {
			w := n.WireGuard
			if w == nil {
				add(scope, "wireguard", "缺少 WireGuard 配置")
			} else {
				if strings.TrimSpace(w.PrivateKey) == "" {
					add(scope, "privateKey", "私钥不能为空")
				}
				if strings.TrimSpace(w.PeerPublicKey) == "" {
					add(scope, "peerPublicKey", "对端公钥不能为空")
				}
				if strings.TrimSpace(w.Address) == "" {
					add(scope, "address", "隧道地址不能为空，例如 10.7.0.2/32")
				} else if strings.Count(w.Address, "/") != 1 {
					add(scope, "address", "隧道地址格式应为 CIDR，例如 10.7.0.2/32")
				}
			}
			if strings.TrimSpace(n.Server) == "" {
				add(scope, "server", "服务端地址不能为空")
			}
			if err := validPort(n.Port); err != nil {
				add(scope, "port", "%v", err)
			}
			continue
		}

		if strings.TrimSpace(n.Server) == "" {
			add(scope, "server", "服务器地址不能为空")
		}
		if err := validPort(n.Port); err != nil {
			add(scope, "port", "%v", err)
		}

		switch proto {
		case ProtocolVMess:
			if strings.TrimSpace(n.UUID) == "" {
				add(scope, "uuid", "VMess 必须填写 UUID")
			}
		case ProtocolVLESS:
			if strings.TrimSpace(n.UUID) == "" {
				add(scope, "uuid", "VLESS 必须填写 UUID")
			}
		case ProtocolShadowsocks:
			if strings.TrimSpace(n.Method) == "" {
				add(scope, "method", "Shadowsocks 必须选择加密方法")
			}
			if n.Password == "" {
				add(scope, "password", "Shadowsocks 必须填写密码")
			}
		case ProtocolTrojan:
			if n.Password == "" {
				add(scope, "password", "Trojan 必须填写密码")
			}
			if !n.TLS.Enabled {
				add(scope, "tls", "Trojan 必须启用 TLS")
			}
		case ProtocolTsubasa:
			if err := n.ValidateTsubasa(); err != nil {
				add(scope, "tsubasa", err.Error())
			}
		case ProtocolHysteria2:
			if n.Password == "" {
				add(scope, "password", "Hysteria2 必须填写密码")
			}
			if !n.TLS.Enabled {
				add(scope, "tls", "Hysteria2 必须启用 TLS")
			}
			if strings.TrimSpace(n.Obfs) != "" && n.ObfsPassword == "" {
				add(scope, "obfsPassword", "启用了混淆就必须填写混淆密码")
			}
			if err := ValidatePortRanges(n.Ports); err != nil {
				add(scope, "ports", "端口跳跃写法有误：%v", err)
			}
			if err := ValidateHopInterval(n.HopInterval); err != nil {
				add(scope, "hopInterval", "跳跃间隔写法有误：%v", err)
			}
		}
	}

	// ---- 前置链成环 ----
	issues = append(issues, c.validateCycles()...)

	// ---- 设置 ----
	if c.Settings.PortStart < 1 || c.Settings.PortStart > 65535 {
		add("设置", "portStart", "端口起始值 %d 非法（应在 1-65535 之间）", c.Settings.PortStart)
	}
	// 全局节点端口：0 = 关闭；负数与超过 65535 都是配置错误（那里注释说了为什么
	// 负数不能只要"运行期按 0 处理"就完事）。
	if p := c.Settings.GlobalNodePort; p != 0 {
		if p < 0 || p > 65535 {
			add("设置", "globalNodePort", "全局节点端口 %d 非法：应为 1-65535，或填 0 关闭", p)
		} else {
			// 【为什么这里必须报错，而不是"记一条日志、让其中一个起不来"】
			// 撞上本项目自己的监听口时，两个监听器**注定有一个起不来**，
			// 而起不来的是哪一个取决于启动顺序 —— 用户看到的是"有时能用、
			// 重启一下又不行了"。这种冲突没有正确的运行时处置方式，只能在配置层
			// 拒绝。反过来，"端口被**本机别的程序**占着"不是配置冲突（我们的配置
			// 自己没毛病），那种情况由运行期处理：记一条含端口与原因的日志、
			// 把这个口标为不可用，下次条件变化时再试（见 internal/app/globalport.go）。
			if owner, dup := c.validListenOwner(p, portOwnerGlobalNode); dup {
				add("设置", "globalNodePort", "全局节点端口 %d 已被「%s」占用，请换一个端口或把那个端口改掉", p, owner)
			}
		}
	}
	// 分流端口：与全局节点端口同一套规则 —— 0 = 关闭；负数与超过 65535 是配置
	// 错误；撞上本项目别的监听口必须在配置层拒绝（两个监听器注定有一个起不来，
	// 而起不来的哪一个取决于启动顺序，用户看到的是"有时能用、重启一下又不行"）。
	if p := c.Settings.RulePort; p != 0 {
		if p < 0 || p > 65535 {
			add("设置", "rulePort", "分流端口 %d 非法：应为 1-65535，或填 0 关闭", p)
		} else if owner, dup := c.validListenOwner(p, portOwnerRulePort); dup {
			add("设置", "rulePort", "分流端口 %d 已被「%s」占用，请换一个端口或把那个端口改掉", p, owner)
		}
		// 分流端口的账密：**要么都填、要么都不填**。半套凭据在运行期等于"没配齐"，
		// 会被当成无鉴权 —— 用户以为配了密码，实际局域网里猜到用户名就能用。
		// 与其在运行期静默降级，不如在配置校验里直接报出来。
		userOnly := strings.TrimSpace(c.Settings.RuleListenUsername) != ""
		passOnly := strings.TrimSpace(c.Settings.RuleListenPassword) != ""
		if userOnly != passOnly {
			add("设置", "ruleListenPassword", "分流端口的本地端口鉴权只填了一边：用户名与密码必须同时填写，或都不填（= 无鉴权）")
		}
	}
	// 域名分流规则表：类型、取值、动作三样都要能指出**是第几条**
	// （用户看到"第 3 条规则"才知道该去改哪一行）。
	for i, r := range c.Settings.Rules {
		scope := fmt.Sprintf("分流规则 #%d", i+1)
		if !IsSupportedRuleType(r.Type) {
			add(scope, "type", "不支持的规则类型 %q（可选 %s / %s / %s）",
				r.Type, RuleTypeDomain, RuleTypeDomainSuffix, RuleTypeDomainKeyword)
		}
		if strings.TrimSpace(r.Value) == "" {
			add(scope, "value", "规则取值不能为空")
		}
		// 【停用的规则不查动作】启停只是"参不参与匹配"，而动作是"打开时才需要"的：
		// 用户常常先加一行、过一会儿再选出口，此时报"请选择走哪儿"属于噪音。
		// 类型与取值照查 —— 那两样不会因为启用而变（见上面两条）。
		if !r.Enabled {
			continue
		}
		switch {
		case strings.TrimSpace(r.Action) == "":
			add(scope, "action", "请选择这条规则走哪儿（直连，或某个节点）")
		case NormalizeRuleAction(r.Action) == ActionDirect:
			// 直连是合法动作，不需要再查节点
		default:
			// 【为什么用当前配置里的节点 ID 现查】与前置引用同款：引用了一个
			// 还不存在的节点，多半是那个节点已被删除。报出来而不是留到运行期
			// 悄悄直连 —— 规则里配了节点却从本机 IP 出去，正是本项目最不能
			// 接受的失败方式（见 internal/proxy/upstream.go 的说明）。
			if !seenExists(c.Nodes, NormalizeRuleAction(r.Action)) {
				add(scope, "action", "动作引用的节点不存在（%s），请重新选择", r.Action)
			}
		}
	}
	// 默认动作同款：空 = 直连（合法）；填了别的就必须是一个存在的节点。
	if a := c.Settings.RuleDefaultAction(); a != "" && a != ActionDirect {
		if !seenExists(c.Nodes, a) {
			add("设置", "ruleDefaultAction", "默认动作引用的节点不存在（%s），请重新选择", c.Settings.RuleDefaultActionRaw)
		}
	}
	// 0 是"用默认值"（见 mergeWithDefaults），不算错；上限之外才是配置错误。
	if c.Settings.RealTestAttempts < 0 || c.Settings.RealTestAttempts > MaxRealTestAttempts {
		add("设置", "realTestAttempts", "真连接延迟的取样次数应在 1-%d 之间", MaxRealTestAttempts)
	}
	if c.Settings.TestConcurrency < 1 {
		add("设置", "testConcurrency", "测试并发数必须大于 0")
	}
	// 0 是"用默认值"（见 normalize），不算错；负数与超过防呆上限才是配置错误。
	// 校验的是**读路径**，所以这里只报错、不改正 —— 与 realTestAttempts 同一写法。
	if c.Settings.SpeedTestMaxMiB < 0 || c.Settings.SpeedTestMaxMiB > MaxSpeedTestMiB {
		add("设置", "speedTestMaxMiB", "测速字节上限应在 1-%d MiB 之间（0 表示用默认值 %d）",
			MaxSpeedTestMiB, DefaultSpeedTestMaxMiB)
	}

	return issues
}

// validateCycles 检查"节点 A 以前置 B、B 又以前置 A"这类环路。
//
// 环路的后果是激活时无限递归，必须在配置层就拦下来。
func (c *Config) validateCycles() []Issue {
	var issues []Issue
	byID := map[string]Node{}
	for _, n := range c.Nodes {
		byID[n.ID] = n
	}
	for _, start := range c.Nodes {
		seen := map[string]bool{start.ID: true}
		cur := start
		for {
			next := cur.FrontNodeID()
			if next == "" {
				break
			}
			if seen[next] {
				issues = append(issues, Issue{
					Scope:   start.Name,
					Field:   "front",
					Message: "前置链形成了环路，请重新选择前置节点",
				})
				break
			}
			seen[next] = true
			n, ok := byID[next]
			if !ok {
				break
			}
			cur = n
		}
	}
	return issues
}

func seenExists(list []Node, id string) bool {
	for _, n := range list {
		if n.ID == id {
			return true
		}
	}
	return false
}

func validPort(p int) error {
	if p < 1 || p > 65535 {
		return fmt.Errorf("端口 %d 非法（应在 1-65535 之间）", p)
	}
	return nil
}

// ------------------------------------------------------------------
// 查询辅助
// ------------------------------------------------------------------

// Index 返回指定 ID 的节点下标，找不到返回 -1。
func (c *Config) Index(id string) int {
	for i := range c.Nodes {
		if c.Nodes[i].ID == id {
			return i
		}
	}
	return -1
}

// Find 按 ID 取出节点副本。
func (c *Config) Find(id string) (Node, bool) {
	if i := c.Index(id); i >= 0 {
		return c.Nodes[i], true
	}
	return Node{}, false
}

// ListenHostEffective 返回节点实际应该监听的地址。
//
// AllowLan 打开时统一监听 0.0.0.0；否则强制回环 —— 即使某个节点被手工
// 写成了别的地址，也拉回 127.0.0.1，避免不小心把代理暴露到局域网。
func (c *Config) ListenHostEffective(n Node) string {
	host := strings.TrimSpace(n.ListenHost)
	if c.Settings.AllowLan {
		if host == "" || host == "127.0.0.1" || host == "localhost" {
			return "0.0.0.0"
		}
		return host
	}
	// 【为什么这里必须"只认回环"，而不是"只拦通配地址"】
	// 这段判断曾经是白名单式的：只把 ""/0.0.0.0/:: 拉回回环，任何
	// 具体地址都原样返回。于是配置里写着 192.168.1.10、10.0.0.5、
	// 或某个解析到局域网 IP 的主机名时，即使 AllowLan 是关的，
	// 监听套接字也会**真的 bind 到那块网卡上** —— 用户以为"只允许本机"
	// （界面上的默认值、以及本函数的注释都是这么写的），实际却给整条
	// 局域网开了一个不需要认证的开放代理。而 listenHost 是能被
	// data/config.json 手工编辑 / 被旧配置残留带进来的，不能假定它干净。
	//
	// 所以判定反过来：只有确认是回环地址才放行，其余（空值、通配地址、
	// 具体 IP、无法解析的主机名）一律拉回 127.0.0.1 —— 即 fail-closed。
	// 别再改回"白名单拉回"的写法。
	if IsLoopbackListenHost(host) {
		return host
	}
	return "127.0.0.1"
}

// IsLoopbackListenHost 判断监听地址是否只对本机可见。
//
// "只对本机可见"的合法形式：127.0.0.0/8 里的任意地址、IPv6 的 ::1，
// 以及名字 localhost。用 net.ParseIP 判定而不是字符串比较，是为了让
// 127.0.0.2 这类同样纯回环的地址不被误伤；空串、0.0.0.0、::、具体
// 网卡地址、普通主机名（无法证明是回环）都返回 false，交由调用方
// 按"非回环"处理。
//
// 【为什么导出】internal/proxy 也要用它：监听地址非回环 + 没有本地端口鉴权
// = 局域网匿名代理（审查 #22），那里必须拒绝启动。这条"什么算回环"的规则
// 只能有一份，否则两边判据漂移就会出现"config 认为安全、proxy 认为危险"
// （或反过来）的缝。别再拷一份过去。
func IsLoopbackListenHost(host string) bool {
	h := strings.TrimSpace(host)
	if h == "" {
		return false
	}
	if strings.EqualFold(h, "localhost") {
		return true
	}
	// net.JoinHostPort 会给 IPv6 字面量加方括号，这里容忍手工写成的 [::1]。
	if len(h) > 1 && strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// ------------------------------------------------------------------
// 载入 / 保存 / 迁移
// ------------------------------------------------------------------

// Load 从 path 读取配置；文件不存在时返回默认配置。
func Load(path string) (*Config, error) {
	cfg := Default()
	cfg.Path = path

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return nil, fmt.Errorf("读取配置失败: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return cfg, nil
	}

	// 先探测版本：v1 的字段名与 v2 完全不同，必须先迁移再反序列化。
	var probe struct {
		Version int `json:"version"`
	}
	_ = json.Unmarshal(data, &probe)
	// 【这里的门槛只能写 2，不能写 CurrentVersion】migrate() 只认 v1 的外形（configV1）：
	// 一旦门槛写成 CurrentVersion，v2 配置就会被当成 v1 去解析 —— 字段全对不上，
	// 结果是"升级程序之后所有节点凭空消失"。v2 → v3 是纯新增字段（见 CurrentVersion
	// 的注释），直接反序列化即可，版本号由 normalize() 抬到最新。
	if probe.Version < 2 {
		migrated, err := migrate(data, probe.Version)
		if err != nil {
			return nil, fmt.Errorf("迁移旧配置失败 (%s): %w", path, err)
		}
		data = migrated
	}

	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("配置文件格式错误 (%s): %w", path, err)
	}
	cfg.Path = path
	// 探测 logMaxMiB 这个键在不在（不解析进 cfg，只是问一句"有没有"）。
	// 【为什么非探测不可】0 对这个字段是**合法取值**（= 不清理日志），
	// 而"老配置里根本没写过这个键"反序列化后同样是 0。不区分的话，
	// 用户显式设的 0 会在下次启动时被默认值 20 覆盖掉，那个开关就永远关不掉。
	cfg.normalize(logMaxMiBKeyPresent(data))
	// 【同一个理由的第二个字段】「全局节点端口」也要区分"从没设过"与"显式设成 0"
	// （见 Settings.GlobalNodePortExplicit）：JSON 里没有这个键 = 从没设过，
	// 那样首次设置全局节点时可以自动给它分配一个端口；有键（哪怕是 0）
	// = 用户表达过意愿，一切以他的值为准。走的是上面同一套"按键在不在区分"。
	//
	// 【这里只能置真、绝不能置假 —— 而且还要带上"端口非 0"这个条件】
	// 本字段落盘（见下一个字段），所以正常情况下它自己就是权威；
	// 这个探测只兜一种历史情形：老配置被人手工写过 "globalNodePort": 0、
	// 而 globalNodePortSet 还不存在（本功能刚上线时的文件）。那种文件里
	// 键在、值却是 0，必须按"用户显式关掉"理解。
	//
	// 【为什么必须带上端口非 0】去掉 omitempty 之后，任何一次保存都会写下
	// "globalNodePort": 0（哪怕用户从没碰过这个字段）。只看"键在不在"就会把
	// **所有人**都判成"显式设置过"，自动分配再也发生不了 —— 这条判据就废了。
	if p, ok := globalNodePortKeyPresent(data); ok && p != 0 {
		cfg.Settings.GlobalNodePortExplicit = true
	}
	return cfg, nil
}

// logMaxMiBKeyPresent 判断原始 JSON 里有没有 settings.logMaxMiB 这个键。
//
// 用一个 *int 反序列化：键存在（哪怕是 0）指针就非 nil，不存在就是 nil。
//
// 【为什么要把 settings 那一层也带上】这个字段在 settings 对象**里面**，
// 只探顶层是永远探不到的（顶层压根没有 logMaxMiB 这个键）—— 那样所有配置
// 都会被判成"没有这个键"，用户显式设的 0 每次启动都会被默认值 20 覆盖，
// 开关等于关不掉。settings 本身缺失时这个指针为 nil，同样算"没有"。
//
// 解析失败一律当成"键存在"（保守：宁可不动用户的值，也不悄悄改成默认值）。
func logMaxMiBKeyPresent(data []byte) bool {
	var probe struct {
		Settings *struct {
			LogMaxMiB *int `json:"logMaxMiB"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return true
	}
	return probe.Settings != nil && probe.Settings.LogMaxMiB != nil
}

// globalNodePortKeyPresent 判断原始 JSON 里有没有 settings.globalNodePort 这个键。
//
// 与 logMaxMiBKeyPresent 完全同一套写法（连"解析失败一律当键存在"这条保守规则
// 也一样），因为要回答的是同一个问题：用户到底表过态没有。
//
// 【为什么这次探的是 settings 里面那一层】globalNodePort 在 settings 对象**里**，
// 只探顶层永远探不到 —— 那样所有配置都会被判成"没有这个键"，
// 于是"用户显式设成 0"每次启动都退化回"从没设过"，下一次设置全局节点时
// 那个被他关掉的端口会自己长回来。
//
// 返回的第二个值表示"键存不存在"，第一个值才是里面的数 —— 调用方要按
// "键在 **且** 值非 0"判断，理由见 Load 里那段注释。
func globalNodePortKeyPresent(data []byte) (int, bool) {
	var probe struct {
		Settings *struct {
			GlobalNodePort *int `json:"globalNodePort"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return 0, true // 解析失败一律当键存在（保守）
	}
	if probe.Settings == nil || probe.Settings.GlobalNodePort == nil {
		return 0, false
	}
	return *probe.Settings.GlobalNodePort, true
}

// Save 把配置原子写入 path（先写临时文件再改名，避免半截文件）。
func (c *Config) Save(path string) error {
	data, err := c.Encode()
	if err != nil {
		return err
	}
	if err := WriteAtomic(path, data); err != nil {
		return err
	}
	c.Path = path
	return nil
}

// Encode 只做序列化，不碰磁盘。
//
// 【为什么要把它单独拆出来】调用方（App.Save）必须在**持锁**的情况下序列化：
// 配置对象会被每秒的统计协程持续改写（UpBytes/DownBytes 等），
// 只复制一个 *Config 指针、然后跑到锁外去 json.Marshal，等于没保护 ——
// 会与统计协程并发读写同一份数据（data race，甚至序列化出撕裂的内容）。
// 拆开之后：**锁内只做 cpu 序列化**（便宜），**锁外做磁盘 I/O**（慢，不该持锁）。
func (c *Config) Encode() ([]byte, error) {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("序列化配置失败: %w", err)
	}
	return append(data, '\n'), nil
}

// atomicSeq 给临时文件名提供**进程内唯一**的序号。
// 【为什么不用时间戳】Windows 的墙钟精度很粗，同一瞬间多个 goroutine 会拿到相同的
// UnixNano，临时名照样撞车（实测：并发保存仍会把文件写坏）。
var atomicSeq atomic.Uint64

// WriteAtomic 把 data 原子地写到 path：先写**唯一名字**的临时文件，再 rename。
//
// 【为什么临时名必须唯一】原先固定用 path+".tmp"：两个并发保存
// （例如 GUI 与 CLI 同时跑、或两个 goroutine）会写同一个临时文件、
// 互相截断，随后 rename 把**损坏的 JSON** 发布成正式配置 —— 最坏情况是节点全丢。
// rename 在同一卷上是原子的，所以只要各自写自己的临时文件，最终文件就一定是
// "某一次完整写入"的内容。
func WriteAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("创建数据目录失败: %w", err)
	}
	tmp := fmt.Sprintf("%s.tmp.%d.%d", path, os.Getpid(), atomicSeq.Add(1))
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("写入配置失败: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("保存配置失败: %w", err)
	}
	return nil
}

// configV1 是旧版（v1）配置的外形，只用于迁移。
type configV1 struct {
	Version           int          `json:"version"`
	Front             Front        `json:"front"`
	Upstreams         []upstreamV1 `json:"upstreams"`
	DefaultListenHost string       `json:"defaultListenHost"`
	IdleTimeoutSec    int          `json:"idleTimeoutSec"`
	StartOnLaunch     bool         `json:"startOnLaunch"`
	AutoAllocatePort  bool         `json:"autoAllocatePort"`
	TestURL           string       `json:"testUrl"`
}

type upstreamV1 struct {
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	Type           string       `json:"type"`
	Enabled        bool         `json:"enabled"`
	ListenHost     string       `json:"listenHost"`
	ListenPort     int          `json:"listenPort"`
	ListenUsername string       `json:"listenUsername"`
	ListenPassword string       `json:"listenPassword"`
	FrontOverride  *Front       `json:"frontOverride,omitempty"`
	ServerHost     string       `json:"serverHost"`
	ServerPort     int          `json:"serverPort"`
	Username       string       `json:"username"`
	Password       string       `json:"password"`
	TimeoutMs      int          `json:"timeoutMs"`
	WireGuard      *wireGuardV1 `json:"wireguard,omitempty"`
}

type wireGuardV1 struct {
	PrivateKey          string   `json:"privateKey"`
	Address             string   `json:"address"`
	PeerPublicKey       string   `json:"peerPublicKey"`
	PresharedKey        string   `json:"presharedKey"`
	EndpointHost        string   `json:"endpointHost"`
	EndpointPort        int      `json:"endpointPort"`
	AllowedIPs          string   `json:"allowedIPs"`
	PersistentKeepalive int      `json:"persistentKeepalive"`
	MTU                 int      `json:"mtu"`
	DNSServers          []string `json:"dnsServers"`
}

// migrate 把 v1 配置转成 v2。
//
// 迁移原则：**尽量保持原有行为不变**。
//
//	v1 里"没有 frontOverride"意味着"走全局前置"，所以迁移后要显式写成
//	Front=global，否则用户的住宅代理会突然变成直连。
//	v1 里"frontOverride 是 direct"才迁移成直连。
func migrate(data []byte, version int) ([]byte, error) {
	var old configV1
	if err := json.Unmarshal(data, &old); err != nil {
		return nil, err
	}
	out := Default()
	out.Front = old.Front
	if out.Front.Type == "" {
		out.Front.Type = FrontTypeSocks5
	}
	if out.Front.TimeoutMs == 0 {
		out.Front.TimeoutMs = 10000
	}
	if old.DefaultListenHost != "" {
		out.Settings.DefaultListenHost = old.DefaultListenHost
	}
	if old.IdleTimeoutSec > 0 {
		out.Settings.IdleTimeoutSec = old.IdleTimeoutSec
	}
	out.Settings.AutoActivateOnLaunch = old.StartOnLaunch
	if old.TestURL != "" {
		out.Settings.RealTestURL = old.TestURL
	}

	for i, u := range old.Upstreams {
		n := Node{
			ID:             u.ID,
			Name:           u.Name,
			Protocol:       ProtocolOrDefault(u.Type),
			ListenHost:     u.ListenHost,
			ListenPort:     u.ListenPort,
			ListenUsername: u.ListenUsername,
			ListenPassword: u.ListenPassword,
			Server:         u.ServerHost,
			Port:           u.ServerPort,
			Username:       u.Username,
			Password:       u.Password,
			Active:         u.Enabled,
		}
		if n.ID == "" {
			n.ID = NewID()
		}
		if n.Name == "" {
			n.Name = fmt.Sprintf("节点%d", i+1)
		}

		// 前置：保留 v1 的语义
		switch {
		case u.FrontOverride == nil:
			n.Front = FrontGlobal
		case u.FrontOverride.Type == FrontTypeDirect:
			n.Front = FrontDirect
		default:
			// v1 允许为单条链路指定一个"临时 socks5/http 前置"。
			// v2 的前置只能指向"本项目内的节点"，无法表达任意临时地址，
			// 因此退回全局前置（语义最接近），并在备注里说明。
			n.Front = FrontGlobal
			n.Remark = strings.TrimSpace(n.Remark + " 原链路专属前置 " + u.FrontOverride.Describe() + "，已回退为全局前置")
		}

		if u.WireGuard != nil {
			n.Protocol = ProtocolWireGuard
			n.Server = u.WireGuard.EndpointHost
			n.Port = u.WireGuard.EndpointPort
			n.WireGuard = &WireGuardConfig{
				PrivateKey:          u.WireGuard.PrivateKey,
				Address:             u.WireGuard.Address,
				PeerPublicKey:       u.WireGuard.PeerPublicKey,
				PresharedKey:        u.WireGuard.PresharedKey,
				AllowedIPs:          u.WireGuard.AllowedIPs,
				PersistentKeepalive: u.WireGuard.PersistentKeepalive,
				MTU:                 u.WireGuard.MTU,
				DNSServers:          u.WireGuard.DNSServers,
			}
		}
		out.Nodes = append(out.Nodes, n)
	}

	out.Version = CurrentVersion
	return json.MarshalIndent(out, "", "  ")
}

// NormalizeNode 给单个节点补上缺失的默认值：协议、监听地址、内部 ID。
//
// 【为什么必须是一个"显式"的步骤，而不是塞回 Validate】
// 校验（Validate）是**读路径**：App.Validate 持 RLock 调它，而 RLock 下可以有
// 多个读者并发，任何回写都是 data race（详见 Validate 开头的注释）。
// 所以补默认值只能由**写入路径**显式调用：
//
//	载入配置   config.Load -> normalize() -> NormalizeNode
//	新增节点   App.AddNode
//	更新节点   App.UpdateNode
//
// 写成独立方法而不是在 Validate 里顺手补，是为了让"谁在改配置"一眼可见 ——
// 见到这个函数就说明是写操作。加/改默认值规则时请改这里，两处写入路径自动跟上。
func (c *Config) NormalizeNode(n *Node) {
	if n == nil {
		return
	}
	n.Protocol = ProtocolOrDefault(n.Protocol)
	if n.ListenHost == "" {
		n.ListenHost = c.Settings.DefaultListenHost
	}
	if n.ID == "" {
		n.ID = NewID()
	}
}

// normalize 填补缺失字段，避免旧配置文件导致空值。
//
// 【logMaxMiBPresent 这个可选参数为什么存在】LogMaxMiB 的 0 是**有含义**的
// （不清理日志），所以"0"与"老配置里没有这个键"必须区分开：前者要原样保留，
// 后者要填默认值。JSON 反序列化后两者都是 0，分辨不出来，只能由解析方（Load）
// 先探测键在不在，再把结论传进来。不传（例如测试里直接构造 Config）按"键存在"
// 处理 —— 程序里显式赋值的一方本来就该为自己的值负责。
func (c *Config) normalize(logMaxMiBPresent ...bool) {
	// 【必须在 d := Default() 之前取值】Default() 会给 LogMaxMiB 填上默认值 20，
	// 而我们下面正是要判断"用户写的是不是 0"。先取一份原始值，后面的判断才看的是
	// **用户写进来的那个数**，而不是默认值。
	logMaxMiB := c.Settings.LogMaxMiB
	// 有没有 logMaxMiB 这个键：默认按"有"处理，调用方传了以调用方为准。
	logMaxMiBSet := true
	if len(logMaxMiBPresent) > 0 {
		logMaxMiBSet = logMaxMiBPresent[0]
	}
	d := Default()
	if c.Front.Type == "" {
		c.Front.Type = d.Front.Type
	}
	if c.Front.Host == "" && c.Front.Type != FrontTypeDirect {
		c.Front.Host = d.Front.Host
	}
	if c.Front.Port == 0 {
		c.Front.Port = d.Front.Port
	}
	if c.Front.TimeoutMs == 0 {
		c.Front.TimeoutMs = d.Front.TimeoutMs
	}

	s := &c.Settings
	// 版本号一律抬到最新：v2 → v3 是纯新增字段（见 CurrentVersion 的注释），
	// "读进来 + 抬版本号"就是完整的迁移，下一次保存自然写成新版本。
	if c.Version < CurrentVersion {
		c.Version = CurrentVersion
	}
	// 订阅 UA 留空时填上内置默认值：设置界面要显示"现在实际用的是哪个"，
	// 空字符串会让用户以为没设置过。
	if s.SubscriptionUserAgent == "" {
		s.SubscriptionUserAgent = DefaultSubscriptionUA
	}
	if s.DefaultListenHost == "" {
		s.DefaultListenHost = d.Settings.DefaultListenHost
	}
	if s.PortStart == 0 {
		s.PortStart = d.Settings.PortStart
	}
	// 0（没设过）与负数（非法值）都拉回默认值：负数如果原样留着，
	// 下游 Relay 会把它当成"不设空闲超时"，等于永远不断开。
	if s.IdleTimeoutSec <= 0 {
		s.IdleTimeoutSec = DefaultIdleTimeoutSec
	}
	if s.TCPTestTimeoutMs == 0 {
		s.TCPTestTimeoutMs = d.Settings.TCPTestTimeoutMs
	}
	if s.TestConcurrency == 0 {
		s.TestConcurrency = d.Settings.TestConcurrency
	}
	if s.RealTestURL == "" {
		s.RealTestURL = d.Settings.RealTestURL
	}
	if s.RealTestAttempts <= 0 {
		s.RealTestAttempts = d.Settings.RealTestAttempts
	}
	if s.SpeedTestURL == "" {
		s.SpeedTestURL = d.Settings.SpeedTestURL
	}
	// 0（没设过）与负数（非法值）都拉回默认值：负数原样传下去，下游
	// tester.Speed 会把它当成"没设过"再补默认值，看着一样，但界面设置里
	// 会显示一个负数秒数，用户无从判断到底生效的是几秒。
	if s.SpeedTestSeconds <= 0 {
		s.SpeedTestSeconds = d.Settings.SpeedTestSeconds
	}
	// 字节上限同样是"0（没设过）与负数（非法值）都拉回默认值"，理由与上面
	// 那条一模一样：负数原样传下去，下游要额外判一次，而界面会显示负数 MiB。
	// 这里**不**把 0 当成"不限量" —— 那会让"没设过"的老配置在一夜之间从
	// 省流量变成不限量，正好反了。想放宽就填一个更大的正数。
	if s.SpeedTestMaxMiB <= 0 {
		s.SpeedTestMaxMiB = d.Settings.SpeedTestMaxMiB
	}
	if s.Theme == "" {
		s.Theme = d.Settings.Theme
	}
	if s.LogLines == 0 {
		s.LogLines = d.Settings.LogLines
	}
	// 日志总占用上限：负数（非法值）当 0 处理，也就是"不清理" —— 负数如果原样
	// 留着，下游算"保留几个轮转文件"时会算出负数，变成每写一行就轮转一次、
	// 还什么都删不掉。0 本身是一个**有意义的用户选择**（留全量日志），所以不能
	// 无条件把 0 当成"没设过"，只有配置文件里**压根没有这个键**时才填默认值 ——
	// 是不是缺这个键由调用方探测后经 logMaxMiBPresent 传进来（见 Load）。
	if logMaxMiB < 0 {
		s.LogMaxMiB = 0
	} else if logMaxMiB > 0 {
		s.LogMaxMiB = logMaxMiB // 原样保留用户设的值（d := Default() 已经改过一次 s）
	} else if !logMaxMiBSet {
		s.LogMaxMiB = d.Settings.LogMaxMiB
	} else {
		s.LogMaxMiB = 0 // 用户显式写的 0：不清理
	}
	// 快捷键：空 = 用默认值；显式写 "none" = 不注册这一条
	// （不拿空字符串表示"关闭"，否则老配置与"没设过"就没法区分了）
	if s.ShortcutToggleWindow == "" {
		s.ShortcutToggleWindow = d.Settings.ShortcutToggleWindow
	}
	if s.ShortcutToggleAll == "" {
		s.ShortcutToggleAll = d.Settings.ShortcutToggleAll
	}
	// 域名分流：归一化规则表（去空白 + 域名转小写 + 动作大小写归一）。
	//
	// 【为什么 0 与"老配置里没有 rulePort 这个键"不必区分】见 Settings.RulePort
	// 的注释：分流端口没有自动分配，两种情况的行为都是"关闭"，所以这里只需要
	// 把负数按"关闭"处理（与 LogMaxMiB 的负数同款：坏值不能把启动路径拖崩），
	// 不引入第二处"键在不在"的探测。
	if s.RulePort < 0 {
		s.RulePort = 0
	}
	// nil 与 [] 对使用者是同一件事，但序列化出来一个是 null、一个是 []；
	// 统一成 []，界面拿到的永远是一个能直接 v-for 的数组。
	s.Rules = NormalizeRules(s.Rules)
	s.RuleDefaultActionRaw = NormalizeRuleAction(s.RuleDefaultActionRaw)

	if c.Nodes == nil {
		c.Nodes = []Node{}
	}
	for i := range c.Nodes {
		n := &c.Nodes[i]
		// 协议 / 监听地址 / ID 三项走 NormalizeNode —— 与 App 的新增、更新路径
		// 共用同一份规则，避免"载入时补一套、校验时又补另一套"再次分叉。
		c.NormalizeNode(n)
		if n.Name == "" {
			n.Name = fmt.Sprintf("节点%d", i+1)
		}
		if n.Transport.Network == "" {
			n.Transport.Network = "tcp"
		}
		if n.Protocol == ProtocolVMess && n.Security == "" {
			n.Security = "auto"
		}
		if n.Protocol == ProtocolWireGuard && n.WireGuard != nil {
			if n.WireGuard.AllowedIPs == "" {
				n.WireGuard.AllowedIPs = "0.0.0.0/0, ::/0"
			}
			if n.WireGuard.PersistentKeepalive == 0 {
				n.WireGuard.PersistentKeepalive = 25
			}
			if n.WireGuard.MTU == 0 {
				n.WireGuard.MTU = 1420
			}
		}
		if n.CreatedAt.IsZero() {
			n.CreatedAt = nowTime()
		}
		if n.StatsDay == "" {
			n.StatsDay = Today()
		}
	}
}

// ------------------------------------------------------------------
// 路径
// ------------------------------------------------------------------

// DataDir 返回配置与日志的存放目录。
//
// 解析顺序（每一步都刻意留了，因为运行方式实在太多）：
//
//  1. 环境变量 PICOHOP_DATA_DIR
//  2. 从可执行文件所在目录**向上找 go.mod**，找到就用 <仓库根>/data
//     —— 这一条同时覆盖了两种情况：
//     wails dev / wails build 产物在 desktop\build\bin\，
//     go run 产物在 .cache\gobuild\<hash>\ 里（都是仓库内的子目录）
//  3. 第 2 步找不到 go.mod（说明 exe 被拷出去了）→ 用 exe 同级的 data\
//  4. 兜底：当前工作目录下的 data\
//
// 之所以要"向上找 go.mod"而不是简单地看 exe 同级目录：
// `go run ./cmd/picohop validate` 生成的可执行文件位于 Go 构建缓存里，
// 按 exe 同级目录算会得到一个**缓存目录里的 data\**，于是命令行读到的
// 和界面读到的根本不是同一份配置 —— 这个坑实测踩过一次。
//
// 【安全】这个目录里放着全套凭据，权限由 EnsureDataDir 收紧到
// "当前用户 + Administrators + SYSTEM"（见 datadir.go / datadir_windows.go），
// 不要绕过它自己去创建目录。
func DataDir() string {
	if v := strings.TrimSpace(os.Getenv("PICOHOP_DATA_DIR")); v != "" {
		return v
	}
	if exe, err := os.Executable(); err == nil {
		if root := findRepoRoot(filepath.Dir(exe)); root != "" {
			return filepath.Join(root, "data")
		}
		return filepath.Join(filepath.Dir(exe), "data")
	}
	if wd, err := os.Getwd(); err == nil {
		return filepath.Join(wd, "data")
	}
	return "data"
}

// findRepoRoot 从 start 开始向上找带 go.mod 的目录，最多找 8 层。
func findRepoRoot(start string) string {
	dir := start
	for i := 0; i < 8; i++ {
		if strings.TrimSpace(dir) == "" || dir == filepath.Dir(dir) {
			return ""
		}
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	return ""
}

// ConfigPath 返回默认配置文件路径。
func ConfigPath() string { return filepath.Join(DataDir(), "config.json") }

// LogPath 返回默认日志文件路径。
func LogPath() string { return filepath.Join(DataDir(), "picohop.log") }

// Today 返回本地时区下的今天日期字符串。
func Today() string { return nowTime().Format("2006-01-02") }

// ------------------------------------------------------------------
// 解析 / 生成辅助
// ------------------------------------------------------------------

// ParseProxySpec 解析常见的代理地址写法，返回 (类型, 用户名, 密码, 主机, 端口)。
//
// 支持的形式：
//
//	user:pass@host:port
//	host:port
//	socks5://user:pass@host:port
//	http://user:pass@host:port
//	socks5h://host:port
func ParseProxySpec(input string) (typ, user, pass, host string, port int, err error) {
	s := strings.TrimSpace(input)
	if s == "" {
		return "", "", "", "", 0, errors.New("代理地址为空")
	}

	// 1) 拆掉 scheme
	hasScheme := false
	if idx := strings.Index(s, "://"); idx >= 0 {
		hasScheme = true
		scheme := strings.ToLower(s[:idx])
		s = s[idx+3:]
		switch {
		case strings.HasPrefix(scheme, "socks"):
			typ = ProtocolSOCKS5
		case strings.HasPrefix(scheme, "http"):
			typ = ProtocolHTTP
		default:
			return "", "", "", "", 0, fmt.Errorf("不支持的协议前缀 %q", scheme)
		}
	}

	// 2) 拆掉路径
	if idx := strings.IndexAny(s, "/?#"); idx >= 0 {
		s = s[:idx]
	}

	// 3) 拆掉凭据（取最后一个 '@'，避免密码里含 '@' 时被提前切开）
	if idx := strings.LastIndex(s, "@"); idx >= 0 {
		cred := s[:idx]
		s = s[idx+1:]
		user = cred
		if ci := strings.Index(cred, ":"); ci >= 0 {
			user = cred[:ci]
			pass = cred[ci+1:]
		}
		// URI 形式（带 scheme）允许 %40 这类百分号转义；裸格式则按字面量处理，
		// 免得把真实密码里的 '%' 吃掉。
		if hasScheme {
			if v, err := url.PathUnescape(user); err == nil {
				user = v
			}
			if v, err := url.PathUnescape(pass); err == nil {
				pass = v
			}
		}
	}

	// 4) 拆 host:port，支持 IPv6 的 [::1]:port
	h, p, e := net.SplitHostPort(s)
	if e != nil {
		// 没写端口：允许 "host" 形式配合默认端口
		if typ == "" {
			typ = ProtocolSOCKS5
		}
		return typ, user, pass, strings.Trim(s, "[]"), defaultPortFor(typ), nil
	}
	port, e = strconv.Atoi(p)
	if e != nil {
		return "", "", "", "", 0, fmt.Errorf("端口 %q 不是数字", p)
	}
	if typ == "" {
		typ = ProtocolSOCKS5
	}
	return typ, user, pass, h, port, nil
}

func defaultPortFor(typ string) int {
	if typ == ProtocolHTTP {
		return 80
	}
	return 1080
}

// NewID 生成一个足够随机的短 ID（仅用于界面内部索引，无需密码学强度）。
func NewID() string {
	var b [8]byte
	if _, err := randRead(b[:]); err != nil {
		return strconv.FormatInt(nowNano(), 36)
	}
	return fmt.Sprintf("%x", b[:])
}

// SortNodesByCreated 按创建时间排序（仅供测试与导出使用）。
func SortNodesByCreated(list []Node) {
	sort.SliceStable(list, func(i, j int) bool { return list[i].CreatedAt.Before(list[j].CreatedAt) })
}

// maxPortRangeSegments 是端口跳跃集合的段数上限。
//
// 【为什么是 28】这是 mihomo 自己的限制：它解析 "1000-2000,3000" 这类写法时
// （`common/utils/ranges.go`），超过 28 段直接报 "maximum support 28 ranges"。
// 我们提前拦住，让错误出现在"配置校验"这一步（界面上能直接指到那一格），
// 而不是延迟到构造出站时以一句 mihomo 内部报错冒出来。
const maxPortRangeSegments = 28

// ValidatePortRanges 校验端口跳跃的端口集合写法（例如 "1000-2000,3000"）。
//
// 空串合法 —— 表示不做端口跳跃。逗号与 / 等价（mihomo 会把 ',' 当成 '/'）。
func ValidatePortRanges(s string) error {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	segs := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '/' })
	if len(segs) == 0 {
		return errors.New("没有解析出任何端口段")
	}
	if len(segs) > maxPortRangeSegments {
		return fmt.Errorf("段数 %d 超过上限 %d", len(segs), maxPortRangeSegments)
	}
	for _, seg := range segs {
		lo, hi, ok := cutRange(seg)
		if !ok {
			return fmt.Errorf("%q 不是合法的端口或区间", seg)
		}
		start, err := strconv.Atoi(lo)
		if err != nil || start < 1 || start > 65535 {
			return fmt.Errorf("%q 的起始端口不是 1-65535 之间的整数", seg)
		}
		if hi == "" {
			continue
		}
		end, err := strconv.Atoi(hi)
		if err != nil || end < 1 || end > 65535 {
			return fmt.Errorf("%q 的结束端口不是 1-65535 之间的整数", seg)
		}
		if end < start {
			return fmt.Errorf("%q 的起止写反了（应当小在前）", seg)
		}
	}
	return nil
}

// cutRange 把 "1000" / "1000-2000" 切成起止两段（单端口时第二段为空）。
func cutRange(seg string) (lo, hi string, ok bool) {
	head, tail, found := strings.Cut(strings.TrimSpace(seg), "-")
	head = strings.TrimSpace(head)
	if head == "" {
		return "", "", false
	}
	if !found {
		return head, "", true
	}
	tail = strings.TrimSpace(tail)
	if tail == "" {
		return "", "", false
	}
	return head, tail, true
}

// ValidateHopInterval 校验端口跳跃间隔（"15" 或 "5-10"）。
//
// 【为什么不允许逗号】mihomo 只按 '-' 把它切成 1~2 段（`common/utils/range.go`），
// 写成 "5,10" 会被它当成一个数去解析而报错；这里提前给出人话。
func ValidateHopInterval(s string) error {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if strings.ContainsAny(s, ",/") {
		return errors.New("只能写一个值或一个区间（例如 15 或 5-10），不能有逗号")
	}
	lo, hi, ok := cutRange(s)
	if !ok {
		return fmt.Errorf("%q 不是合法的秒数或区间", s)
	}
	start, err := strconv.Atoi(lo)
	if err != nil || start < 1 {
		return fmt.Errorf("%q 不是正整数秒", s)
	}
	if hi == "" {
		return nil
	}
	end, err := strconv.Atoi(hi)
	if err != nil || end < 1 {
		return fmt.Errorf("%q 不是正整数秒区间", s)
	}
	if end < start {
		return fmt.Errorf("%q 的起止写反了（应当小在前）", s)
	}
	return nil
}
