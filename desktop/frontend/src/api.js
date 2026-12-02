/**
 * 与 Go 后端的桥接层。
 *
 * 前端只通过这里访问后端，好处是：组件里不出现任何 Wails 路径，改名只需改一处
 * —— 这一点在 v2 → v3 迁移时兑现了：v2 是 window.go.main.API.*，
 * v3 换成了 @wailsio/runtime 的 Call.ByName，本文件之外一行都没改。
 *
 * v3 的桥与 v2 的差别：
 *   - 调用：Call.ByName('main.API.方法名', ...args)（v3 用 <包>.<类型>.<方法>）
 *   - 事件：Events.On(name, e => ...)，回调收到的是 {name, data, sender} 对象，
 *     所以这里统一解包出 e.data，下游处理函数签名保持不变
 *   - 判定"是否在 Wails 里"：v3 的宿主通道是 window.chrome.webview.postMessage
 */
import { Call, Events } from '@wailsio/runtime'
import { notify } from './notify'
import { prepareNewNode } from './nodeform.mjs'

/** 后端服务的全限定名前缀：v3 的格式是 `<包名>.<类型名>.<方法名>`。 */
const SERVICE = 'main.API'

/** 是否运行在 Wails v3 宿主里。
 *
 * 判据用宿主通道本身，而不是 window._wails —— 后者被 runtime 包在导入时就
 * 赋成了 {}，拿它判断会永远为真，那样"后端未连接"的提示就永远不会出现了。
 */
export function hasBridge() {
  return typeof window !== 'undefined' && !!window.chrome?.webview?.postMessage
}

/** 调用后端方法；失败时把后端的 error 原样抛出（v3 会把 Go 的 error 变成 RuntimeError）。 */
async function call(name, ...args) {
  if (!hasBridge()) {
    throw new Error('后端未连接：请通过桌面程序运行')
  }
  try {
    return await Call.ByName(`${SERVICE}.${name}`, ...args)
  } catch (e) {
    // v3 抛的是 RuntimeError（继承自 Error），message 就是 Go 的 error 文本。
    // 上层统一用 String(e?.message || e) 展示，这里不用额外加工。
    throw e
  }
}

/* -------------------------------------------------------------------------
 * 通知
 *
 * 实现搬到了 ./notify.js 与 components/Notifications.vue —— 为什么不用
 * element-plus 的 ElNotification，理由写在 notify.js 顶部（同一 tick 连发多条
 * 会重叠）。这里只做转发，保持 notify(level, title, message, duration)
 * 这个签名不变，调用方一行都不用改。
 * ---------------------------------------------------------------------- */
export { notify }

/* -------------------------------------------------------------------------
 * 事件订阅
 * ---------------------------------------------------------------------- */

/**
 * 订阅后端事件。
 *
 * 后端事件分几种（见 internal/app/app.go 的 Event* 常量）：
 *   log / nodes / stats / notify / testDone
 * notify 的文本用 NUL 分隔成 "level\0title\0text"。
 */
export function onEvent(kind, handler) {
  if (!hasBridge()) return () => {}
  // v3 的回调收到 {name, data, sender}，这里解包出 data，
  // 于是所有 handler 仍然只拿到后端 Emit 的那个字符串。
  return Events.On(`cp:${kind}`, (e) => handler(e?.data))
}

/** 统一注册全部后端事件。 */
export function subscribeAll(handlers = {}) {
  const offs = []
  const bind = (kind, fn) => {
    if (!fn) return
    offs.push(onEvent(kind, fn))
  }
  bind('log', handlers.log)
  bind('nodes', handlers.nodes)
  bind('stats', handlers.stats)
  bind('testDone', handlers.testDone)
  // notify 特殊：在这里就解析成 5 段并弹通知，业务侧不用关心编码格式
  bind('notify', (text) => {
    const parts = String(text ?? '').split('\u0000')
    const level = parts[0] || 'info'
    const title = parts[1] || ''
    const body = parts[2] || ''
    notify(level, title, body)
    if (handlers.notify) handlers.notify(level, title, body)
  })
  return () => offs.forEach((off) => {
    try {
      off()
    } catch {
      /* 忽略 */
    }
  })
}

/* -------------------------------------------------------------------------
 * 后端方法（与 desktop/api*.go 一一对应）
 * ---------------------------------------------------------------------- */

export const api = {
  // 元信息 / 状态
  getMeta: () => call('GetMeta'),
  getNodes: () => call('GetNodes'),
  getSummary: () => call('GetSummary'),
  getLogs: () => call('GetLogs'),
  // 清空的是**内存里那环**（界面显示用的那份），不是磁盘上的日志文件：
  // 只清前端数组的话，后端环里还在，下一次 GetLogs 会原样把旧行送回来。
  clearLogs: () => call('ClearLogs'),
  validate: () => call('Validate'),

  // 设置
  getSettings: () => call('GetSettings'),
  saveSettings: (s) => call('SaveSettings', s),
  saveBottomPanelPrefs: (view, height, open) => call('SaveBottomPanelPrefs', view, height, open),
  getTrafficHistory: (seconds, nodeId) => call('GetTrafficHistory', seconds, nodeId),
  getNetworkLogs: (afterSeq) => call('GetNetworkLogs', afterSeq),
  clearNetworkLogs: () => call('ClearNetworkLogs'),
  getIPInfo: () => call('GetIPInfo'),
  testSites: (sites, nodeIds) => call('TestSites', sites, nodeIds),
  getConnections: () => call('GetConnections'),
  // 全局节点（整个列表只能有一个）：后端第 1 步已经实现
  setGlobalNode: (id) => call('SetGlobalNode', id),
  // 「全局节点端口」的运行状态：没在监听时会给出原因（网络设置里显示在输入框下面）
  getGlobalNodePortStatus: () => call('GetGlobalNodePortStatus'),
  // 「分流端口」（域名分流的规则入口）的运行状态，同样是"没在监听就给出原因"
  getRulesPortStatus: () => call('GetRulesPortStatus'),
  // 「局域网怎么连」的一次性快照：网卡 IPv4 列表 + 当前可用端口路由表（不含明文密码）
  getLanInfo: () => call('GetLanInfo'),
  // 拼一条带凭据的连接串（密码只在后端拼，前端立刻交给 copySensitiveText 写剪贴板）
  lanEndpointURL: (kind, id, host, scheme) => call('LanEndpointURL', kind, id, host, scheme),
  // 开/关"全局代理模式"（=改 Windows 系统代理）。后端内核已在 02a56b1 就位。
  setSystemProxyMode: (on) => call('SetSystemProxyMode', on),
  closeAllConnections: () => call('CloseAllConnections'),
  resetSettings: () => call('ResetSettings'),
  getFront: () => call('GetFront'),
  saveFront: (f) => call('SaveFront', f),
  testFront: () => call('TestFront'),

  // 节点
  addNode: (n) => call('AddNode', prepareNewNode(n)),
  updateNode: (n) => call('UpdateNode', n),
  getBatchNodeEdit: (ids) => call('GetBatchNodeEdit', ids),
  updateNodesBatch: (ids, changes) => call('UpdateNodesBatch', ids, changes),
  deleteNodes: (ids) => call('DeleteNodes', ids),
  cloneNode: (id) => call('CloneNode', id),
  getNode: (id) => call('GetNode', id),
  // 拖拽排序 / 拖到别的分组。**只传 id 序列，绝不回传整批节点对象**：
  // 整行回传会把 speedMBps / 测试时间戳这类字段差异变成静默的数据丢失
  // （后端 App.MoveNodes 的注释里写了完整理由）。
  // targetGroup 传界面上的分组键（'__manual' = 手动组，后端归一成空串）。
  moveNodes: (ids, targetGroup, beforeID) =>
    call('MoveNodes', ids, targetGroup || '', beforeID || ''),

  // 激活
  activate: (ids) => call('Activate', ids),
  deactivate: (ids) => call('Deactivate', ids),
  activateAll: () => call('ActivateAll'),
  deactivateAll: () => call('DeactivateAll'),
  planActivation: (ids) => call('PlanActivation', ids),

  // 端口
  suggestPort: (excludeId) => call('SuggestPort', excludeId || ''),
  randomPort: (excludeId) => call('RandomPort', excludeId || ''),
  checkPort: (port, excludeId) => call('CheckPort', port, excludeId || ''),
  usedPorts: (excludeId) => call('UsedPorts', excludeId || ''),

  // 导入 / 分享
  importFromClipboard: () => call('ImportFromClipboard'),
  parseShareText: (text) => call('ParseShareText', text),

  // ---- 机场订阅 ----
  getSubscriptions: () => call('GetSubscriptions'),
  previewSubscription: (req) => call('PreviewSubscription', req),
  importSubscription: (req) => call('ImportSubscription', req),
  refreshSubscription: (id) => call('RefreshSubscription', id),
  saveSubscriptionMeta: (sub) => call('SaveSubscriptionMeta', sub),
  deleteSubscription: (id, alsoNodes) => call('DeleteSubscription', id, !!alsoNodes),
  clearMissingNodes: (id) => call('ClearMissingNodes', id),
  enableSubscriptionNode: (id) => call('EnableSubscriptionNode', id),
  unassignNodePorts: (ids) => call('UnassignNodePorts', ids),
  beginScreenScan: () => call('BeginScreenScan'),
  scanning: () => call('Scanning'),
  shareNode: (id) => call('ShareNode', id),
  saveShareImage: (id) => call('SaveShareImage', id),
  copyText: (t) => call('CopyText', t),
  // 含凭据的复制（分享链接 / UUID / 私钥）：后端会在 sensitiveClipboardTTL
  // 之后自动清理剪贴板，返回值是"多少秒后清理"，用于如实提示用户。
  copySensitiveText: (t) => call('CopySensitiveText', t),

  // 测试
  runTest: (ids, kind) => call('RunTest', ids, kind),
  cancelTest: () => call('CancelTest'),
  isTesting: () => call('IsTesting'),

  // 杂项
  setWindowTheme: (t) => call('SetWindowTheme', t),
  genWireGuardKey: () => call('GenWireGuardKey'),
  resetTodayStats: (ids) => call('ResetTodayStats', ids),
  // 移除测试无效项是"先取名单、确认、再按名单删"两步：
  // 预览只读，删除必须带上用户确认过的那份 ids（后端还会按当前配置再核一遍）。
  previewInvalidNodes: () => call('PreviewInvalidNodes'),
  removeInvalidNodes: (ids) => call('RemoveInvalidNodes', ids),
  openDataDir: () => call('OpenDataDir'),
  openConfigFile: () => call('OpenConfigFile'),
  openLogFile: () => call('OpenLogFile'),
  openPath: (p) => call('OpenPath', p),
  quit: () => call('Quit'),

  // 托盘菜单里那几个动作。托盘回调直接调同名 Go 方法，
  // 这里暴露出来是为了能在自测里验证"菜单动作本身是对的"。
  copyFirstLocalAddress: () => call('CopyFirstLocalAddress'),

  // ---- 浮动对话框（独立窗口）----
  // OpenFloatDialog 会一直阻塞到用户在浮动窗口里确定/取消，
  // 所以主窗口这边就是一个普通的 await。
  openFloatDialog: (kind, payload, devOpen) =>
    call('OpenFloatDialog', kind, payload || '', devOpen || ''),
  getFloatContext: (id) => call('GetFloatContext', id),
  setFloatSaving: (id, saving) => call('SetFloatSaving', id, saving),
  readyFloatDialog: (id) => call('ReadyFloatDialog', id),
  failFloatDialog: (id) => call('FailFloatDialog', id),
  floatPainted: (id) => call('FloatPainted', id),
  submitFloatDialog: (resultJSON, id = new URLSearchParams(location.search).get('session') || '') =>
    call('SubmitFloatDialog', id, resultJSON || ''),
  // 几何信息由 Go 侧回答：从前端查"另一个窗口"会拿到当前窗口自己的数据
  floatWindowBounds: () => call('FloatWindowBounds'),
  mainWindowBounds: () => call('MainWindowBounds'),
  moveFloatWindow: (x, y) => call('MoveFloatWindow', x, y),
  // 把主窗口叫到前台（托盘单击、全局快捷键也走同一个 Go 方法）
  showWindow: () => call('ShowWindow'),
}

export default api
