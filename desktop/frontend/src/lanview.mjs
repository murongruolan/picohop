/**
 * 「网络设置」页的纯逻辑（T2.2）。
 *
 * 【为什么单独抽成 .mjs 而不是留在组件里】前端测试跑的是 `node --test`，
 * 没有 jsdom / 组件挂载能力（见 tests/*.test.mjs 全是纯函数用例）。把
 * "哪些节点会被拦、告警文案怎么说、哪些端口没起来、表单脏没脏"这些**判断**
 * 搬到这里，组件只负责渲染 —— 于是它们能被 314 条那套门禁真正覆盖。
 */

/** 允许局域网相关的默认值（与后端 Settings 的零值一致）。 */
export const LAN_DEFAULTS = {
  allowLan: false,
  allowLanAnonymous: false,
  lanAuthExemptLoopback: false,
}

/**
 * 会被"允许局域网 + 强制鉴权"拦下的节点名。
 *
 * 【只算已激活的节点】后端拦截发生在**启动那一个监听器**的时刻：
 * 没激活的订阅节点根本没打算启动，把它们也点名只会拉出一串几百个名字，
 * 把真正的原因埋掉（这就是主人报的"提醒框超长、看不到内容"）。
 *
 * @param {Array} nodes store.nodes（NodeView 数组，含 active / listenAuth / name）
 * @param {boolean} allowLan
 * @param {boolean} allowLanAnonymous
 */
export function blockedNames(nodes, allowLan, allowLanAnonymous) {
  if (!allowLan || allowLanAnonymous) return []
  return (nodes || []).filter((n) => n.active && !n.listenAuth).map((n) => n.name)
}

/** 未激活、且没配齐鉴权的节点数量（只做一行汇总，不点名）。 */
export function inactiveUnauthCount(nodes) {
  return (nodes || []).filter((n) => !n.active && !n.listenAuth).length
}

/**
 * 「允许局域网」下面那条告警的文案模型。
 *
 * 返回 null 表示开关没开、不必显示。
 * kind: 'danger'（会拦节点/已匿名）| 'warn'（安全但需说明）| 'ok'
 */
export function lanAlert({ nodes = [], allowLan = false, allowLanAnonymous = false } = {}) {
  if (!allowLan) return null

  if (allowLanAnonymous) {
    return {
      kind: 'danger',
      title: '局域网内任何人都能直接使用这台机器上网（免密）',
      desc: '你已在下方显式打开「允许局域网免密访问」：没有配置用户名密码的节点不会再被拦截。仅建议在完全可信的网络里使用，用完请关掉。',
    }
  }

  const blocked = blockedNames(nodes, allowLan, allowLanAnonymous)
  const inactive = inactiveUnauthCount(nodes)

  if (blocked.length) {
    const tail = inactive
      ? `（另有 ${inactive} 个未激活节点未配置鉴权，不影响本次开启）`
      : ''
    return {
      kind: 'danger',
      title: `${blocked.length} 个已激活节点会被拒绝启动`,
      desc:
        `这些节点没有配齐本地端口鉴权（用户名和密码都要填）：${blocked.join('、')}。` +
        `请到「编辑节点 → 高级 → 本地端口鉴权」补上，或在下方打开「允许局域网免密访问」。${tail}`,
    }
  }

  const tail = inactive ? `另有 ${inactive} 个未激活节点未配置鉴权，不影响本次开启。` : ''
  return {
    kind: 'ok',
    title: '局域网内其它设备可以使用这台机器上网',
    desc: `已激活的节点都配齐了本地端口鉴权，对方需要在代理设置里填上用户名密码才能用。${tail}`,
  }
}

/**
 * 三个监听口的诊断行（节点端口 / 全局节点端口 / 分流端口）。
 *
 * 【为什么要放在一起】主人踩的坑正是"节点看着好好的，实际是全局端口/分流端口
 * 静默起不来"。分开显示时用户只盯着节点列表，永远找不到真正坏的那一个。
 *
 * 每行 { key, label, kind: 'ok'|'warn'|'off'|'info', text }
 */
export function portDiagnostics({
  nodes = [],
  allowLan = false,
  allowLanAnonymous = false,
  globalPort = 0,
  globalStatus = null,
  rulesPort = 0,
  rulesStatus = null,
  rulesAuth = false,
  rulesLocalOnly = false,
} = {}) {
  const rows = []

  // 1. 节点端口（按激活状态）
  if (!allowLan) {
    rows.push({ key: 'nodes', label: '节点端口', kind: 'off', text: '只监听 127.0.0.1（仅本机可用）' })
  } else if (allowLanAnonymous) {
    const n = (nodes || []).filter((x) => x.active).length
    rows.push({
      key: 'nodes',
      label: '节点端口',
      kind: 'info',
      text: `监听 0.0.0.0，免密已开启（${n} 个已激活节点，未配鉴权的同样可用）`,
    })
  } else {
    const blocked = blockedNames(nodes, allowLan, allowLanAnonymous)
    if (blocked.length) {
      rows.push({
        key: 'nodes',
        label: '节点端口',
        kind: 'warn',
        text: `${blocked.length} 个已激活节点会被拒绝启动：${blocked.join('、')}`,
      })
    } else {
      rows.push({ key: 'nodes', label: '节点端口', kind: 'ok', text: '监听 0.0.0.0，已激活节点均需账密' })
    }
  }

  // 2. 全局节点端口
  rows.push(portRow('global', '全局节点端口', globalPort, globalStatus, {
    off: '未启用（0 = 关闭）',
    waiting: '已启用，等待后台启动',
  }))

  // 3. 分流端口
  const rulesRow = portRow('rules', '分流端口', rulesPort, rulesStatus, {
    off: '未启用（0 = 关闭）',
    waiting: '已启用，等待后台启动',
  })
  // 【T2.3 的关键补齐】分流端口以前既没有账密字段、也强制绑 0.0.0.0：
  // 开局域网（非免密）后它必然被"非回环必须鉴权"拦死。现在它有两档出路，
  // 所以诊断要在它没起来时直接点明这两条 —— 否则用户只会看到"起不来"。
  if (
    rulesPort > 0 &&
    rulesRow.kind !== 'ok' &&
    allowLan &&
    !allowLanAnonymous &&
    !rulesAuth &&
    !rulesLocalOnly
  ) {
    rulesRow.text += ' —— 可为分流端口设置账密，或勾选「仅本机监听」'
  }
  rows.push(rulesRow)

  return rows
}

function portRow(key, label, port, status, texts) {
  if (!Number(port)) return { key, label, kind: 'off', text: texts.off }
  if (status && status.running) {
    return { key, label, kind: 'ok', text: `正在监听 ${status.addr || `:${port}`}` }
  }
  if (status && status.error) {
    return { key, label, kind: 'warn', text: `启动失败：${status.error}` }
  }
  return { key, label, kind: 'info', text: texts.waiting }
}

/** 把 store.settings 收成表单值（空/非法一律按约定兜底）。 */
export function formFromSettings(s = {}, normalizeGlobalNodePort = (v) => Number(v) || 0) {
  return {
    allowLan: !!s.allowLan,
    allowLanAnonymous: !!s.allowLanAnonymous,
    lanAuthExemptLoopback: !!s.lanAuthExemptLoopback,
    portStart: s.portStart || 10810,
    idleTimeoutSec: s.idleTimeoutSec || 300,
    globalNodePort: normalizeGlobalNodePort(s.globalNodePort),
  }
}

/** 表单是否有未保存改动（含两个新开关 —— 漏了它们就会出现"点了开关不亮保存键"）。 */
export function isDirty(form = {}, settings = {}, normalizeGlobalNodePort = (v) => Number(v) || 0) {
  return (
    !!form.allowLan !== !!settings.allowLan ||
    !!form.allowLanAnonymous !== !!settings.allowLanAnonymous ||
    !!form.lanAuthExemptLoopback !== !!settings.lanAuthExemptLoopback ||
    Number(form.portStart) !== (settings.portStart || 10810) ||
    Number(form.idleTimeoutSec) !== (settings.idleTimeoutSec || 300) ||
    normalizeGlobalNodePort(form.globalNodePort) !== normalizeGlobalNodePort(settings.globalNodePort)
  )
}

/** 保存时把表单拼进整份 settings（后端要的是完整 Settings，不是补丁）。 */
export function settingsFromForm(form = {}, settings = {}, normalizeGlobalNodePort = (v) => Number(v) || 0) {
  return {
    ...settings,
    allowLan: !!form.allowLan,
    allowLanAnonymous: !!form.allowLanAnonymous,
    lanAuthExemptLoopback: !!form.lanAuthExemptLoopback,
    portStart: Number(form.portStart) || 10810,
    idleTimeoutSec: Number(form.idleTimeoutSec) || 300,
    globalNodePort: normalizeGlobalNodePort(form.globalNodePort),
  }
}

/**
 * 是否该给"本机回环免密"一个醒目提示：已开局域网、有节点配了账密、而免密是关的。
 * 这正是"本机系统代理突然不通"的处境 —— Windows 系统代理没法填账密。
 */
export function loopbackHintVisible({ allowLan = false, lanAuthExemptLoopback = false, nodes = [] } = {}) {
  if (!allowLan || lanAuthExemptLoopback) return false
  return (nodes || []).some((n) => n.listenAuth)
}

// ---------------------------------------------------------------------------
// T2.3：局域网连接指南（纯逻辑）
// ---------------------------------------------------------------------------

/**
 * 从网卡列表里挑一条"默认展示"的地址。
 *
 * 优先级：后端标的 recommended → 第一条物理网卡 → 第一条（全部是虚拟也只能给一条）
 * → null（没有可用地址，界面给空态）。
 */
export function pickAddress(addresses = []) {
  const list = addresses || []
  if (!list.length) return null
  return list.find((a) => a.recommended) || list.find((a) => !a.isVirtual) || list[0]
}

/** 一条端点该不该出现在"怎么连"表里：只有正在跑（或激活了但报错）的才有意义。 */
export function visibleEndpoints(endpoints = []) {
  return (endpoints || []).filter((e) => e && e.port > 0)
}

/**
 * 端点的"可达范围与鉴权"标签。
 *
 * 返回 { kind, text }，kind 用于上色（ok / warn / off）。
 * 文案必须让用户一眼看出"我这台设备要不要填账密"—— 这是本项需求的核心。
 */
export function endpointBadge(ep = {}, info = {}) {
  if (!ep.running) {
    return { kind: 'off', text: ep.error ? `未启动：${ep.error}` : '未启动' }
  }
  const localOnly = ep.listenHost === '127.0.0.1' || ep.listenHost === 'localhost'
  if (localOnly) {
    return ep.hasAuth
      ? { kind: 'ok', text: '仅本机 · 需账密' }
      : { kind: 'ok', text: '仅本机 · 免密' }
  }
  if (!ep.hasAuth) {
    // 对局域网开放且不要账密 —— 这是危险状态，红色
    return { kind: 'warn', text: '局域网免密' }
  }
  return info.lanAuthExemptLoopback
    ? { kind: 'ok', text: '需账密（本机免密）' }
    : { kind: 'ok', text: '需账密（含本机）' }
}

/** "host:port" 文本（IPv6 用方括号，避免粘贴到客户端里解析错）。 */
export function hostPortText(host, port) {
  const h = String(host || '').trim() || '127.0.0.1'
  const withBrackets = h.includes(':') && !h.startsWith('[') ? `[${h}]` : h
  return `${withBrackets}:${port}`
}

/**
 * 端点的复制项（按钮文案 + 怎么拿值）。
 *
 * hostPort 永远可直接 copyText；url 需要走后端拼（可能含账密，交给敏感复制）。
 */
export function endpointCopyItems(ep = {}, host) {
  const hp = hostPortText(host, ep.port)
  return [
    { key: 'socks5', label: 'SOCKS5', scheme: 'socks5', needsBackend: true, text: `socks5://${hp}` },
    { key: 'http', label: 'HTTP', scheme: 'http', needsBackend: true, text: `http://${hp}` },
    { key: 'hostport', label: 'IP:端口', scheme: '', needsBackend: false, text: hp },
  ]
}

/** 端点表里"用途"那一列：名字 + 出口说明。 */
export function endpointPurpose(ep = {}) {
  const name = ep.name || (ep.kind === 'rules' ? '域名分流端口' : ep.kind === 'global' ? '全局节点端口' : '节点端口')
  return ep.routeDesc ? `${name} · ${ep.routeDesc}` : name
}
