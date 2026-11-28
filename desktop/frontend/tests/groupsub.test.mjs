/**
 * T2.8：分组右键「删除订阅」的判据与文案。
 *
 * 【这些用例防的就是那个真 bug】原先两个菜单项写成 `(alsoNodes) => run(...)`，
 * 模板 `@click` 拿到的是**工厂造出来的包装函数**、没有执行，点下去零反应。
 * 现在删谁/提示什么都在这里算，组件只负责渲染与调用；结构判据另见
 * tests/contextmenu-wiring.test.mjs（锁"模板必须直接绑包装函数"）。
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { groupDeleteTargets, groupDeleteConfirmText } from '../src/groupsub.mjs'

const SUB = 'sub_abc'

/** 一条订阅的 3 个节点 + 1 个外部下游 + 1 个无关节点。 */
const nodes = [
  { id: 'n1', name: '香港 01', subId: SUB, active: true, front: '' },
  { id: 'n2', name: '日本 02', subId: SUB, active: false, front: 'n1' },
  { id: 'n3', name: '美国 03', subId: SUB, active: false, front: '' },
  { id: 'x1', name: '我的下游', subId: '', active: true, front: 'n1' },
  { id: 'm1', name: '手动节点', subId: '', active: false, front: '' },
]

test('删除目标只取 subId 等于订阅 ID 的节点', () => {
  const t = groupDeleteTargets({ id: SUB, name: '机场 A' }, nodes)
  assert.deepEqual(t.ids, ['n1', 'n2', 'n3'])
  assert.equal(t.total, 3, '手动节点与被放进该组的手工节点都不算订阅节点')
})

test('正在运行的节点按 active 统计（不是按 state）', () => {
  const t = groupDeleteTargets({ id: SUB }, nodes)
  assert.deepEqual(t.running, ['香港 01'])
})

test('下游依赖：以被删节点为前置、且自身不在删除集合里的节点', () => {
  const t = groupDeleteTargets({ id: SUB }, nodes)
  assert.deepEqual(t.dependents, ['我的下游'], 'n2 的前置是 n1 但它自己也要被删，不能重复算')
})

test('订阅 ID 缺失（手动组/脏数据）时给出空结果，不误删任何节点', () => {
  const t = groupDeleteTargets({ id: '' }, nodes)
  assert.deepEqual(t.ids, [])
  assert.equal(t.total, 0)
  const t2 = groupDeleteTargets(null, nodes)
  assert.deepEqual(t2.ids, [])
})

test('传进来的不是数组也不炸', () => {
  assert.doesNotThrow(() => groupDeleteTargets({ id: SUB }, null))
})

test('保留节点文案：写明移到「手动节点」且不再随订阅更新', () => {
  const txt = groupDeleteConfirmText({ name: '机场 A', total: 3, alsoNodes: false })
  assert.match(txt, /仅删除订阅源「机场 A」/)
  assert.match(txt, /3 个节点将保留并移至「手动节点」分组/)
  assert.match(txt, /不再随订阅更新/)
  assert.match(txt, /配置与端口不变/)
})

test('保留节点文案：有正在运行的节点时说明它会继续跑', () => {
  const txt = groupDeleteConfirmText({ name: '机场 A', total: 3, running: ['香港 01'], alsoNodes: false })
  assert.match(txt, /1 个正在运行/)
  assert.match(txt, /继续保持运行/)
})

test('连同节点删除文案：写明数量、会先停用、前置改直连', () => {
  const txt = groupDeleteConfirmText({
    name: '机场 A',
    total: 3,
    running: ['香港 01'],
    dependents: ['我的下游'],
    alsoNodes: true,
  })
  assert.match(txt, /删除订阅源「机场 A」及其下 3 个节点/)
  assert.match(txt, /1 个正在运行，会先停用并释放端口/)
  assert.match(txt, /另有 1 个节点以它们为前置，前置会改回「直连」/)
})

test('空订阅（0 个节点）两种模式都有明确说法，不出现"0 个节点会保留"这种怪句', () => {
  const keep = groupDeleteConfirmText({ name: '空订阅', total: 0, alsoNodes: false })
  assert.match(keep, /目前没有节点/)
  assert.doesNotMatch(keep, /0 个节点将保留/)
  const all = groupDeleteConfirmText({ name: '空订阅', total: 0, alsoNodes: true })
  assert.match(all, /目前没有节点/)
})

test('没有正在运行/没有下游时，不拼出多余的半句话', () => {
  const txt = groupDeleteConfirmText({ name: '机场 A', total: 2, alsoNodes: true })
  assert.equal(txt, '将删除订阅源「机场 A」及其下 2 个节点，不可撤销。')
})
