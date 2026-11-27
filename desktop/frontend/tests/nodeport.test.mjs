// T2.5 的纯逻辑用例：端口"未分配"的归一/校验，以及运行态 + 链式下游的确认口径。
//
// 为什么用纯函数钉：这两个入口（编辑框保存、右键释放）都必须走同一套判断，
// 组件里只留"弹不弹、弹完调哪个 API"。判断本身错一次就是"节点还在跑、端口被抹掉"
// 或者"没在跑的节点也要点两次确认"。
import test from 'node:test'
import assert from 'node:assert/strict'

import {
  PENDING_PORT,
  bulkUnassignImpact,
  isPendingPort,
  listenPortValue,
  portRangeError,
  unassignConfirmMessage,
  unassignImpact,
} from '../src/nodeport.mjs'

test('listenPortValue：留空/0/负数/脏值都归一成 0（未分配）', () => {
  assert.equal(listenPortValue(''), PENDING_PORT)
  assert.equal(listenPortValue('   '), PENDING_PORT)
  assert.equal(listenPortValue('0'), PENDING_PORT)
  assert.equal(listenPortValue(0), PENDING_PORT)
  assert.equal(listenPortValue('-3'), PENDING_PORT)
  assert.equal(listenPortValue('abc'), PENDING_PORT)
  assert.equal(listenPortValue(null), PENDING_PORT)
  assert.equal(listenPortValue(undefined), PENDING_PORT)
  // 正常值原样保留（含字符串形态，界面 v-model 给的就是字符串）
  assert.equal(listenPortValue('10810'), 10810)
  assert.equal(listenPortValue(10810.4), 10810)
})

test('isPendingPort 与 portRangeError：未分配跳过范围校验，越界才报', () => {
  assert.equal(isPendingPort(''), true)
  assert.equal(isPendingPort(0), true)
  assert.equal(isPendingPort('10810'), false)

  assert.equal(portRangeError(PENDING_PORT), '')
  assert.match(portRangeError(80), /1024-65535/)
  assert.match(portRangeError(70000), /1024-65535/)
  assert.equal(portRangeError(10810), '')
  // 文案必须自己回答"我能不能不填"
  assert.match(portRangeError(80), /未分配/)
})

test('unassignImpact：未运行节点不拦（新增/闲置节点置 0 直接存）', () => {
  const impact = unassignImpact({
    node: { id: 'a', name: 'A', active: false },
    nodes: [{ id: 'a', name: 'A', active: false }],
  })
  assert.equal(impact.needsConfirm, false)
  assert.deepEqual(impact.dependents, [])
})

test('unassignImpact：运行中节点要拦，并列出运行中的链式下游', () => {
  const nodes = [
    { id: 'a', name: 'A', active: true },
    { id: 'b', name: 'B', active: true, front: 'a' },
    { id: 'c', name: 'C', active: false, front: 'a' }, // 没在跑：不该列
    { id: 'd', name: 'D', active: true, front: 'b' }, // 挂在 B 上：不是本节点的直接下游
    { id: 'e', name: 'E', active: true, front: 'global' },
  ]
  const impact = unassignImpact({ node: nodes[0], nodes })
  assert.equal(impact.needsConfirm, true)
  assert.deepEqual(impact.dependents, ['B'])
})

test('unassignConfirmMessage：三件事都要说清楚（在运行 / 下游 / 按钮含义）', () => {
  const withDeps = unassignConfirmMessage({ subject: '节点「A」', dependents: ['B', 'C'] })
  assert.match(withDeps, /正在运行/)
  assert.match(withDeps, /B、C/)
  assert.match(withDeps, /一并停用/)

  const noDeps = unassignConfirmMessage({ subject: '节点「A」', dependents: [] })
  assert.match(noDeps, /不会连带停用/)

  // 多选时把运行中的清单也列出来，用户才知道这一下会停几个
  const many = unassignConfirmMessage({ subject: '选中的 3 个节点', running: ['A', 'B', 'C'], dependents: [] })
  assert.match(many, /共 3 个/)
})

test('bulkUnassignImpact：右键释放只拦运行中的，且下游不重复列', () => {
  const nodes = [
    { id: 'a', name: 'A', active: true },
    { id: 'b', name: 'B', active: true, front: 'a' },
    { id: 'c', name: 'C', active: false },
  ]
  // 全是未运行 → 无打扰
  const idle = bulkUnassignImpact({ ids: ['c'], nodes })
  assert.equal(idle.needsConfirm, false)
  assert.deepEqual(idle.running, [])

  // 选中运行中的 a：拦，并把不在选中集合里的下游 B 列出来
  const one = bulkUnassignImpact({ ids: ['a'], nodes })
  assert.equal(one.needsConfirm, true)
  assert.deepEqual(one.running, ['A'])
  assert.deepEqual(one.dependents, ['B'])

  // 同时选中 a 与 b：B 已在选中集合里，不该再以"连带"身份重复出现
  const both = bulkUnassignImpact({ ids: ['a', 'b'], nodes })
  assert.deepEqual(both.running, ['A', 'B'])
  assert.deepEqual(both.dependents, [])
})
