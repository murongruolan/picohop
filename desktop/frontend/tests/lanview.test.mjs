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
  formFromSettings,
  inactiveUnauthCount,
  isDirty,
  lanAlert,
  loopbackHintVisible,
  portDiagnostics,
  settingsFromForm,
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
