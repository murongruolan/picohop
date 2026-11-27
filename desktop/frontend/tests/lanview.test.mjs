// T2.2 的前端纯逻辑用例：都在 src/lanview.mjs 里，组件只负责渲染。
//
// 守的是主人报的核心现象：
//   1. 「允许局域网」的告警不该把**全部**未配鉴权的订阅节点都点名（只看已激活的）；
//   2. 全局节点端口 / 分流端口起不来时，必须出现在诊断里，而不是静默；
//   3. 两个新开关（免密、回环免密）必须参与脏检测与保存 —— 否则点了开关保存键不亮。
import test from 'node:test'
import assert from 'node:assert/strict'

import {
  blockedNames,
  endpointBadge,
  endpointCopyItems,
  endpointPurpose,
  formFromSettings,
  hostPortText,
  inactiveUnauthCount,
  isDirty,
  lanAlert,
  loopbackHintVisible,
  pickAddress,
  portDiagnostics,
  settingsFromForm,
  visibleEndpoints,
} from '../src/lanview.mjs'

const norm = (v) => Number(v) || 0

const nodes = [
  { id: 'a', name: '已激活无鉴权', active: true, listenAuth: false },
  { id: 'b', name: '已激活有鉴权', active: true, listenAuth: true },
  { id: 'c', name: '未激活无鉴权', active: false, listenAuth: false },
  { id: 'd', name: '未激活无鉴权2', active: false, listenAuth: false },
]

test('blockedNames 只算已激活且缺鉴权的节点', () => {
  assert.deepEqual(blockedNames(nodes, true, false), ['已激活无鉴权'])
  // 未开局域网 / 已开匿名：都不阻塞任何节点
  assert.deepEqual(blockedNames(nodes, false, false), [])
  assert.deepEqual(blockedNames(nodes, true, true), [])
})

test('inactiveUnauthCount 只统计未激活的缺鉴权节点', () => {
  assert.equal(inactiveUnauthCount(nodes), 2)
})

test('lanAlert：开关没开时不显示', () => {
  assert.equal(lanAlert({ nodes, allowLan: false }), null)
})

test('lanAlert：只点名受阻的已激活节点，未激活的折叠成一行', () => {
  const a = lanAlert({ nodes, allowLan: true, allowLanAnonymous: false })
  assert.equal(a.kind, 'danger')
  assert.match(a.title, /1 个已激活节点会被拒绝启动/)
  assert.match(a.desc, /已激活无鉴权/)
  assert.ok(!a.desc.includes('未激活无鉴权2'), '未激活节点不该被点名')
  assert.match(a.desc, /另有 2 个未激活节点未配置鉴权/)
})

test('lanAlert：匿名开启后是显式安全降级提示', () => {
  const a = lanAlert({ nodes, allowLan: true, allowLanAnonymous: true })
  assert.equal(a.kind, 'danger')
  assert.match(a.title, /免密/)
})

test('lanAlert：全部配齐时给成功态，未激活的数量仍要交代', () => {
  const a = lanAlert({
    nodes: [{ id: 'x', name: 'x', active: true, listenAuth: true }],
    allowLan: true,
  })
  assert.equal(a.kind, 'ok')
  assert.ok(!a.desc.includes('另有'))
})

test('portDiagnostics：始终三行，全局/分流端口失败必须显形', () => {
  const rows = portDiagnostics({
    nodes,
    allowLan: true,
    globalPort: 10888,
    globalStatus: { enabled: true, running: false, error: '监听地址 0.0.0.0 对局域网开放，但该节点没有配齐本地端口鉴权' },
    rulesPort: 10889,
    rulesStatus: { enabled: true, running: false, error: '端口 10889 绑定失败' },
  })
  assert.equal(rows.length, 3)
  assert.deepEqual(
    rows.map((r) => r.key),
    ['nodes', 'global', 'rules'],
  )
  assert.equal(rows[0].kind, 'warn')
  assert.match(rows[0].text, /已激活无鉴权/)
  assert.equal(rows[1].kind, 'warn')
  assert.match(rows[1].text, /本地端口鉴权/)
  assert.equal(rows[2].kind, 'warn')
  assert.match(rows[2].text, /绑定失败/)
})

test('portDiagnostics：匿名开启时节点端口是信息行，而不是告警', () => {
  const rows = portDiagnostics({ nodes, allowLan: true, allowLanAnonymous: true })
  assert.equal(rows[0].kind, 'info')
  assert.match(rows[0].text, /免密已开启/)
})

test('portDiagnostics：端口为 0 时是关闭态', () => {
  const rows = portDiagnostics({ nodes, allowLan: false, globalPort: 0, rulesPort: 0 })
  assert.equal(rows[0].kind, 'off')
  assert.equal(rows[1].kind, 'off')
  assert.equal(rows[2].kind, 'off')
})

test('formFromSettings / isDirty / settingsFromForm 覆盖两个新开关', () => {
  const settings = { allowLan: true, allowLanAnonymous: false, lanAuthExemptLoopback: false, portStart: 10810, idleTimeoutSec: 300, globalNodePort: 0, rulePort: 10889, theme: 'dark' }
  const form = formFromSettings(settings, norm)
  assert.equal(form.allowLanAnonymous, false)

  assert.equal(isDirty(form, settings, norm), false)

  form.allowLanAnonymous = true
  assert.equal(isDirty(form, settings, norm), true, '打开免密必须让保存键变亮')

  form.allowLanAnonymous = false
  form.lanAuthExemptLoopback = true
  assert.equal(isDirty(form, settings, norm), true, '打开回环免密必须让保存键变亮')

  const next = settingsFromForm(form, settings, norm)
  assert.equal(next.lanAuthExemptLoopback, true)
  assert.equal(next.allowLanAnonymous, false)
  // 其余字段必须原样带回去（后端要完整 Settings，不是补丁）
  assert.equal(next.rulePort, 10889)
  assert.equal(next.theme, 'dark')
})

test('loopbackHintVisible：只有"已开局域网 + 有账密节点 + 免密没开"才提示', () => {
  assert.equal(loopbackHintVisible({ allowLan: true, nodes }), true)
  assert.equal(loopbackHintVisible({ allowLan: true, nodes, lanAuthExemptLoopback: true }), false)
  assert.equal(loopbackHintVisible({ allowLan: false, nodes }), false)
  assert.equal(
    loopbackHintVisible({ allowLan: true, nodes: [{ id: 'x', name: 'x', active: true, listenAuth: false }] }),
    false,
  )
})

// ---------------------------------------------------------------------------
// T2.3：分流端口可选账密 / 仅本机 + 局域网友好标签
// ---------------------------------------------------------------------------

test('portDiagnostics 对分流端口缺鉴权且非仅本机时给出两条出路', () => {
  const base = {
    allowLan: true,
    allowLanAnonymous: false,
    rulesPort: 10820,
    rulesStatus: { running: false, error: '本地端口鉴权未配置' },
  }
  const row = portDiagnostics(base).find((r) => r.key === 'rules')
  assert.equal(row.kind === 'ok', false)
  assert.match(row.text, /仅本机监听/)

  // 任一档补上之后不再提示
  const withAuth = portDiagnostics({ ...base, rulesAuth: true }).find((r) => r.key === 'rules')
  assert.doesNotMatch(withAuth.text, /仅本机监听/)
  const localOnly = portDiagnostics({ ...base, rulesLocalOnly: true }).find((r) => r.key === 'rules')
  assert.doesNotMatch(localOnly.text, /仅本机监听/)
  // 未开局域网时本来就不需要账密
  const lanOff = portDiagnostics({ ...base, allowLan: false }).find((r) => r.key === 'rules')
  assert.doesNotMatch(lanOff.text, /仅本机监听/)
})

test('pickAddress 优先 recommended，其次物理网卡', () => {
  assert.equal(pickAddress([]), null)
  const list = [
    { iface: 'vEthernet (WSL)', ip: '172.20.16.1', isVirtual: true, recommended: false },
    { iface: 'WLAN', ip: '192.168.1.5', isVirtual: false, recommended: true },
  ]
  assert.equal(pickAddress(list).ip, '192.168.1.5')
  assert.equal(pickAddress([list[0], { iface: 'Ethernet', ip: '10.0.0.7', isVirtual: false }]).ip, '10.0.0.7')
  // 全是虚拟网卡也要有一条（不能让界面变空白），且优先非 recommended 的物理已不存在
  assert.equal(pickAddress([list[0]]).ip, '172.20.16.1')
})

test('visibleEndpoints 只留端口不为 0 的行', () => {
  const eps = [{ port: 10811 }, { port: 0 }, { port: 10820 }]
  assert.deepEqual(visibleEndpoints(eps).map((e) => e.port), [10811, 10820])
  assert.deepEqual(visibleEndpoints(undefined), [])
})

test('endpointBadge 按监听地址与鉴权给出四种可达范围', () => {
  const local = { port: 1, running: true, listenHost: '127.0.0.1', hasAuth: false }
  assert.deepEqual(endpointBadge(local, {}), { kind: 'ok', text: '仅本机 · 免密' })
  assert.deepEqual(endpointBadge({ ...local, hasAuth: true }, {}), { kind: 'ok', text: '仅本机 · 需账密' })

  const lan = { ...local, listenHost: '0.0.0.0' }
  assert.deepEqual(endpointBadge(lan, {}), { kind: 'warn', text: '局域网免密' })
  assert.deepEqual(endpointBadge({ ...lan, hasAuth: true }, { lanAuthExemptLoopback: false }), {
    kind: 'ok',
    text: '需账密（含本机）',
  })
  assert.deepEqual(endpointBadge({ ...lan, hasAuth: true }, { lanAuthExemptLoopback: true }), {
    kind: 'ok',
    text: '需账密（本机免密）',
  })
  // 没起来就直说原因，不要伪装成可用
  assert.deepEqual(endpointBadge({ port: 1, running: false, error: '本地端口鉴权未配置' }), {
    kind: 'off',
    text: '未启动：本地端口鉴权未配置',
  })
})

test('hostPortText 与 endpointCopyItems 拼出可粘贴的三档', () => {
  assert.equal(hostPortText('192.168.1.5', 10811), '192.168.1.5:10811')
  assert.equal(hostPortText('::1', 10811), '[::1]:10811')
  assert.equal(hostPortText('', 10811), '127.0.0.1:10811')
  const items = endpointCopyItems({ port: 10811 }, '192.168.1.5')
  assert.deepEqual(items.map((i) => i.key), ['socks5', 'http', 'hostport'])
  assert.equal(items[0].text, 'socks5://192.168.1.5:10811')
  assert.equal(items[1].text, 'http://192.168.1.5:10811')
  assert.equal(items[2].needsBackend, false)
  assert.equal(items[2].text, '192.168.1.5:10811')
})

test('endpointPurpose 带上出口说明', () => {
  assert.equal(endpointPurpose({ kind: 'node', name: 'HK-01', routeDesc: '直连' }), 'HK-01 · 直连')
  assert.equal(endpointPurpose({ kind: 'global', port: 1 }), '全局节点端口')
  assert.equal(endpointPurpose({ kind: 'rules', routeDesc: '3 条分流规则' }), '域名分流端口 · 3 条分流规则')
})

test('formFromSettings / settingsFromForm 不吞掉分流端口三字段', () => {
  const s = {
    rulePort: 10820,
    ruleListenUsername: 'u',
    ruleListenPassword: 'p',
    rulePortLocalOnly: true,
  }
  const next = settingsFromForm(formFromSettings(s, norm), s, norm)
  assert.equal(next.ruleListenUsername, 'u')
  assert.equal(next.ruleListenPassword, 'p')
  assert.equal(next.rulePortLocalOnly, true)
})
