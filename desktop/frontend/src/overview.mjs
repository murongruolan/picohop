/**
 * T2.4 的"当前路由总览"与"跨面板直达"纯逻辑。
 *
 * 为什么要单独一个 .mjs：这张卡上有四格（模式/全局节点/前置/端口），每格的取值都要
 * **组合**三四个来源（settings、summary、lanInfo、端口状态），一旦写在组件里就只能靠
 * 肉眼点；抽出来后 `node --test` 能把这些组合逐个钉住。
 *
 * 组件只负责渲染 + 点击动作（动作里要调后端，不属于纯逻辑）。
 */

/** 设置页的页签白名单（与 SettingsDialog 的 el-tab-pane name 一一对应）。 */
const SETTINGS_TABS = ['front', 'test', 'rules', 'appearance', 'shortcut', 'about']

/**
 * 旧页签名 → 现页签名的兼容映射。
 *
 * 「订阅」页签在 T2.4 被并进「运行与界面」（那里只剩一个下载 UA），
 * 但 `ui.settingsInitialTab = 'subscribe'` 还散落在自测入口与旧调用点里，
 * 如果直接删页签就会落到第一个页签（表现是"点了订阅却看到前置代理"）。
 * 所以这里保留映射：订阅 → 运行与界面。
 */
export function settingsTab(name) {
  const t = String(name || '').trim()
  if (t === 'subscribe') return 'appearance'
  if (SETTINGS_TABS.includes(t)) return t
  return 'front'
}

/**
 * 前置代理的一句话摘要（"全局前置"那一格用）。
 *
 * group 型前置没有单一地址，所以按类型给出可读文本；direct 直接说"直连（未启用前置）"。
 */
export function frontProxyText(front = {}, frontOk = false) {
  const type = String(front.type || '').trim()
  if (!type || type === 'direct') return '直连（未开启前置）'
  const host = String(front.host || '').trim()
  const port = Number(front.port) || 0
  const addr = host && port ? `${host}:${port}` : host || '未填写地址'
  const auth = String(front.username || '').trim() ? ' · 需账密' : ''
  const state = frontOk ? '' : ' · 未验证'
  return `${addr}（${type}${auth}${state}）`
}

/**
 * 分流端口的一句话摘要（"域名分流"快捷入口用）。
 *
 * 三种状态必须能区分开：没开 / 开了但没起（含原因）/ 正在监听。
 * 中间那种恰恰是主人踩过的"静默失败"，不能显示成"已启用"。
 */
export function rulesPortSummary({ settings = {}, status = null } = {}) {
  const port = Number(settings.rulePort) || 0
  const count = (settings.rules || []).length
  if (!port) return { kind: 'off', text: '未启用' }
  if (status && status.running) {
    return { kind: 'ok', text: `${port} 监听中 · ${count} 条规则` }
  }
  if (status && status.error) return { kind: 'warn', text: `${port} 起不来 · ${status.error}` }
  return { kind: 'warn', text: `${port} 等待启动 · ${count} 条规则` }
}

/** 全局节点那一格：名字（找不到 id 对应的节点就直说未设置）。 */
export function globalNodeName({ settings = {}, nodes = [] } = {}) {
  const id = settings.globalNodeId
  if (!id) return ''
  const n = (nodes || []).find((x) => x.id === id)
  return n ? n.name : ''
}

/**
 * 「当前路由总览卡」的四格。
 *
 * 每格都带 `action`，组件据此决定点击行为（纯函数不碰 api）：
 *   mode → toggleSysProxy（开/关停启）
 *   global → selectNode（在列表里选中它）
 *   front → openFront（跳到设置「前置与网络」）
 *   ports → scrollPorts（滚到本页端口路由表）
 */
export function routeOverview({
  settings = {},
  nodes = [],
  summary = {},
  lanInfo = null,
} = {}) {
  const rulesRunning = !!(lanInfo && (lanInfo.endpoints || []).some((e) => e.kind === 'rules' && e.running))
  const mode = settings.systemProxy ? '全局代理' : rulesRunning ? '分流（规则命中）' : '关闭'

  const gName = globalNodeName({ settings, nodes })

  const eps = (lanInfo && lanInfo.endpoints) || []
  const running = eps.filter((e) => e.running).length

  return [
    {
      key: 'mode',
      label: '系统代理',
      value: mode,
      action: 'toggleSysProxy',
      hint: settings.systemProxy ? '点击关闭全局代理（不改节点运行状态）' : '点击开启全局代理',
    },
    {
      key: 'global',
      label: '全局节点',
      value: gName || '未设置',
      action: 'selectNode',
      hint: gName ? '点击在节点列表里选中它（右键可更换）' : '在节点列表右键「设为全局节点」',
    },
    {
      key: 'front',
      label: '全局前置',
      value: summary.frontDesc || frontProxyText({}, false),
      action: 'openFront',
      hint: '点击修改全局前置代理',
    },
    {
      key: 'ports',
      label: '活跃端口',
      value: eps.length ? `${running} / ${eps.length} 个在监听` : '暂无端口',
      action: 'scrollPorts',
      hint: '点击查看下方端口路由表',
    },
  ]
}

/**
 * 底部栏「网络设置」顶部的快捷直达栏。
 *
 * 与「总览卡」的区别：卡是"现在是什么样"，栏是"去哪儿改"。
 */
export function quickLinks({
  front = {},
  frontOk = false,
  settings = {},
  rulesStatus = null,
  ports = [],
} = {}) {
  const rules = rulesPortSummary({ settings, status: rulesStatus })
  const listened = (ports || []).filter((p) => Number(p) > 0).length
  return [
    {
      key: 'front',
      label: '前置代理',
      text: frontProxyText(front, frontOk),
      tab: 'front',
    },
    {
      key: 'rules',
      label: '域名分流',
      text: rules.text,
      kind: rules.kind,
      tab: 'rules',
    },
    {
      key: 'more',
      label: '更多设置',
      text: `${listened} 个端口在配置`,
      tab: 'appearance',
    },
  ]
}
