/**
 * 测速结果"传染"的回归判据（前端那一半）。
 *
 * 现场：测了 A 节点 → 396ms / 3.78MB/s；随后编辑保存 B、C 的跳跃间隔，
 * 每保存一个，那个节点的延迟与速度两列就被填上 396 和 3.78。
 * 前端根因是"对话框复位不删键 + 整份 form 回传"，见 src/nodeform.mjs。
 */
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { RUNTIME_TEST_FIELDS, prepareNewNode, stripRuntimeFields } from '../src/nodeform.mjs'

const src = readFileSync(new URL('../src/components/dialogs/NodeDialog.vue', import.meta.url), 'utf8')

/** 剥注释再断言：注释里原样引用了旧写法（如 Object.assign(form, blankForm())），不剥会自判自红。 */
function stripComments(s) {
  return s
    .replace(/<!--[\s\S]*?-->/g, '')
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/(^|[^:])\/\/[^\n]*/g, '$1')
}
const code = stripComments(src)

test('剥离清单覆盖测试结果整族（数值 / 时间戳 / 失败标记 / 无效判定）', () => {
  const want = [
    'latencyKind',
    'latencyMs',
    'realMs',
    'speedMBps',
    'latencyAt',
    'latencyFailed',
    'speedAt',
    'speedFailed',
    'testFailed',
    'testedAt',
    'testedAddr',
  ]
  assert.deepEqual([...RUNTIME_TEST_FIELDS].sort(), want.sort())
})

test('stripRuntimeFields：摘干净且不动入参，可编辑字段原样保留', () => {
  const input = {
    id: 'n1',
    name: 'AWS-JP-hy2',
    protocol: 'hysteria2',
    hopInterval: '30-60',
    realMs: 396,
    speedMBps: 3.78,
    latencyKind: 'real',
    latencyMs: 0,
    latencyAt: '2026-11-30T09:00:00Z',
    latencyFailed: true,
    speedAt: '2026-11-30T09:00:00Z',
    speedFailed: true,
    testFailed: true,
    testedAt: '2026-11-30T09:00:00Z',
    testedAddr: 'x:443',
  }
  const out = stripRuntimeFields(input)
  for (const k of RUNTIME_TEST_FIELDS) {
    assert.ok(!(k in out), `${k} 必须被摘掉`)
    assert.ok(k in input, `入参不能被改（${k}）`)
  }
  assert.equal(out.hopInterval, '30-60')
  assert.equal(out.name, 'AWS-JP-hy2')
})

test('stripRuntimeFields：空值/非对象一律原样返回，不炸', () => {
  assert.equal(stripRuntimeFields(null), null)
  assert.equal(stripRuntimeFields(undefined), undefined)
  assert.equal(stripRuntimeFields('x'), 'x')
  assert.deepEqual(stripRuntimeFields({}), {})
})

test('new records strip source identity, ownership and runtime fields without changing input', () => {
  const owned = ['id', 'active', 'createdAt', 'lastUsed', 'statsDay', 'upBytes', 'downBytes', 'subId', 'subOrder', 'subMissing', 'nameFromSub', 'editToken', 'targetGroup', 'confirmUnassign', ...RUNTIME_TEST_FIELDS]
  const source = Object.fromEntries(owned.map(key => [key, 'source-only']))
  Object.assign(source, { name: 'new', server: '127.0.0.1', port: 1080, group: 'manual-group', front: 'front-node', listenPort: 12345 })
  const snapshot = structuredClone(source)
  const result = prepareNewNode(source)
  assert.deepEqual(result, { name: 'new', server: '127.0.0.1', port: 1080, group: 'manual-group', front: 'front-node', listenPort: 12345 })
  assert.deepEqual(source, snapshot)
  assert.equal(prepareNewNode(null), null)
  assert.match(code, /isEdit\.value \? src : prepareNewNode\(src\)/)
})

test('组件接线：复位要删光键，保存要走剥离', () => {
  assert.match(code, /for \(const key of Object\.keys\(form\)\) delete form\[key\]/, '复位必须先删键')
  assert.match(code, /Object\.assign\(form, blankForm\(\)\)/, '删完之后再赋默认值')
  assert.match(
    code,
    /const payload = stripRuntimeFields\(JSON\.parse\(JSON\.stringify\(form\)\)\)/,
    'UpdateNode/AddNode 的 payload 必须过剥离',
  )
  // 旧写法必须消失：整份 form 直接回传
  assert.doesNotMatch(code, /const payload = JSON\.parse\(JSON\.stringify\(form\)\)\n/, '不许再整份回传')
})

test('后端同向保留：UpdateNode 必须显式保留测试结果族（双层各拦一道）', () => {
  const go = readFileSync(new URL('../../../internal/app/nodes.go', import.meta.url), 'utf8')
  const i = go.indexOf('func (a *App) updateNode')
  assert.ok(i > 0, '找不到 UpdateNode')
  const body = go.slice(i, i + 3000)
  for (const f of ['RealMs', 'SpeedMBps', 'LatencyKind', 'LatencyAt', 'SpeedAt', 'TestFailed', 'TestedAddr']) {
    assert.match(body, new RegExp(`n\\.${f} = old\\.${f}`), `UpdateNode 必须保留 ${f}`)
  }
})
