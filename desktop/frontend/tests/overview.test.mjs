// T2.4 的前端纯逻辑用例：总览卡四格 + 页签兼容映射 + 快捷直达栏。
//
// 守的是"信息架构收敛"这件事本身：页签不能再有孤岛（订阅并进运行与界面但旧名仍能跳）、
// 总览卡的每一格都要能取到值且点得动、分流端口的"没起来"不能被显示成"已启用"。
import test from 'node:test'
import assert from 'node:assert/strict'

import {
  frontProxyText,
  globalNodeName,
  quickLinks,
  routeOverview,
  rulesPortSummary,
  settingsTab,
} from '../src/overview.mjs'

test('settingsTab：订阅并入运行与界面，旧名仍能落到正确页', () => {
  assert.equal(settingsTab('subscribe'), 'appearance')
  assert.equal(settingsTab('test'), 'test')
  assert.equal(settingsTab('rules'), 'rules')
  assert.equal(settingsTab('shortcut'), 'shortcut')
  // 没指定 / 脏值一律回第一页（不能把 undefined 丢给 el-tabs，那会整片空白）
  assert.equal(settingsTab(''), 'front')
  assert.equal(settingsTab(undefined), 'front')
  assert.equal(settingsTab('nope'), 'front')
})

test('frontProxyText：直连 / 地址 / 账密 / 未验证四种写法', () => {
  assert.equal(frontProxyText({ type: 'direct' }), '直连（未开启前置）')
  assert.equal(frontProxyText({}), '直连（未开启前置）')
  assert.match(frontProxyText({ type: 'socks5', host: '127.0.0.1', port: 10808 }, true), /127\.0\.0\.1:10808（socks5）/)
  assert.match(
    frontProxyText({ type: 'http', host: '10.0.0.1', port: 7890, username: 'u' }, true),
    /需账密/,
  )
  assert.match(frontProxyText({ type: 'socks5', host: '127.0.0.1', port: 10808 }, false), /未验证/)
})

test('rulesPortSummary：未启用 / 等待启动 / 起不来 / 监听中互不混淆', () => {
  assert.deepEqual(rulesPortSummary({ settings: { rulePort: 0 } }), { kind: 'off', text: '未启用' })
  assert.equal(
    rulesPortSummary({ settings: { rulePort: 10820, rules: [{}, {}] } }).kind,
    'warn',
    '没有状态时按"等待启动"算，不能冒充正常',
  )
  const bad = rulesPortSummary({
    settings: { rulePort: 10820 },
    status: { running: false, error: '本地端口鉴权未配置' },
  })
  assert.equal(bad.kind, 'warn')
  assert.match(bad.text, /本地端口鉴权未配置/)
  const ok = rulesPortSummary({
    settings: { rulePort: 10820, rules: [{}] },
    status: { running: true },
  })
  assert.equal(ok.kind, 'ok')
  assert.match(ok.text, /10820 监听中 · 1 条规则/)
})

test('globalNodeName 找不到就当未设置', () => {
  assert.equal(globalNodeName({ settings: { globalNodeId: '' } }), '')
  assert.equal(globalNodeName({ settings: { globalNodeId: 'x' }, nodes: [] }), '')
  assert.equal(
    globalNodeName({ settings: { globalNodeId: 'x' }, nodes: [{ id: 'x', name: 'HK-01' }] }),
    'HK-01',
  )
})

test('routeOverview：四格取值与点击动作', () => {
  const rows = routeOverview({
    settings: { systemProxy: true, globalNodeId: 'g' },
    nodes: [{ id: 'g', name: '全局节点A' }],
    summary: { frontDesc: '127.0.0.1:10808' },
    lanInfo: { endpoints: [{ kind: 'node', running: true }, { kind: 'rules', running: false }] },
  })
  assert.deepEqual(rows.map((r) => r.key), ['mode', 'global', 'front', 'ports'])
  assert.deepEqual(rows.map((r) => r.action), ['toggleSysProxy', 'selectNode', 'openFront', 'scrollPorts'])
  assert.equal(rows[0].value, '全局代理')
  assert.equal(rows[1].value, '全局节点A')
  assert.equal(rows[2].value, '127.0.0.1:10808')
  assert.equal(rows[3].value, '1 / 2 个在监听')
})

test('routeOverview：系统代理关着但分流在跑 → 显示分流模式', () => {
  const rows = routeOverview({
    settings: {},
    nodes: [],
    summary: {},
    lanInfo: { endpoints: [{ kind: 'rules', running: true }] },
  })
  assert.equal(rows[0].value, '分流（规则命中）')
  assert.equal(rows[1].value, '未设置')
  assert.equal(rows[3].value, '1 / 1 个在监听')
})

test('routeOverview：没有任何端口时给空态文案而不是 0/0', () => {
  const rows = routeOverview({ settings: {}, nodes: [], summary: {}, lanInfo: null })
  assert.equal(rows[0].value, '关闭')
  assert.equal(rows[3].value, '暂无端口')
})

test('quickLinks：三项直达各带自己的实时摘要', () => {
  const links = quickLinks({
    front: { type: 'socks5', host: '127.0.0.1', port: 10808 },
    frontOk: true,
    settings: { rulePort: 10820, rules: [{}] },
    rulesStatus: { running: true },
    ports: [10811, 0],
  })
  assert.deepEqual(links.map((l) => l.key), ['front', 'rules', 'more'])
  assert.deepEqual(links.map((l) => l.tab), ['front', 'rules', 'appearance'])
  assert.match(links[0].text, /127\.0\.0\.1:10808/)
  assert.equal(links[1].kind, 'ok')
  assert.match(links[1].text, /10820 监听中/)
  assert.match(links[2].text, /1 个端口在配置/)
})
