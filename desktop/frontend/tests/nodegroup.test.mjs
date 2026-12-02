/**
 * nodegroup.js 的验证脚本（node --test）。
 *
 * 【为什么这些用例值得写】这一块只有一条规则，但它极易写反，而写反之后的
 * 表现是"保存看起来成功了、过一会儿自己变回去"：
 *
 *   手动添加的节点（subId 为空）自己选一个分组，后端只接受**真实存在的订阅 ID**
 *   或空串（= 手动节点那一组）；
 *   订阅带进来的节点（subId 非空）的归属只由订阅推导 —— 但**下拉对它也列出全部组**：
 *   选别的组 = 从订阅里取出来变成手动节点（与拖动同一条路径），选回自己那条订阅 = 没改。
 *
 * 所以用例把三件事分别钉住：
 *   1. 归堆的键：手动节点用它自己的 group（后端给的是 groupKey），没有就是手动组；
 *   2. 可选项：**两种节点都列出全部组**（手动组 + 各条订阅）—— 上一轮订阅节点一个都不列
 *      （界面据此禁用下拉），那条规则已经作废，判据搬到 nodedrag.js；
 *   3. 取值转换：界面上的哨兵 __manual 落盘时必须写成空串 —— 存进去就变成一个
 *      永远查不到的订阅 ID，配置校验还会报错。
 *
 * 【没有验到的】这里没有 DOM、没有 Element Plus、没有真机点击：下拉长什么样、
 * 点保存之后请求有没有真的发出去。文件末尾那两条"文本契约"只保证组件引用了
 * 这几个函数与常量，不等于观感与手感。
 *
 * 跑法：cd desktop/frontend && npm test
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import {
  GROUP_MANUAL,
  MANUAL_GROUP_ID,
  MANUAL_GROUP_LABEL,
  groupOptions,
  groupValueToField,
  isSubNode,
  nodeGroupKey,
  nodeGroupValue,
  validateGroupChoice,
} from '../src/nodegroup.js'

const src = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8')

/** 造一条订阅（形状与后端 SubscriptionsView 一致）。 */
const sub = (id, name, sort = 0) => ({ subscription: { id, name, sort } })

/** 造一个手动节点（后端会给 groupKey）。 */
const manual = (id, extra = {}) => ({
  id,
  name: id,
  subId: '',
  group: '',
  groupKey: '',
  groupName: '',
  ...extra,
})

/** 造一个订阅节点。 */
const fromSub = (id, subId, extra = {}) => ({
  id,
  name: id,
  subId,
  group: '',
  groupKey: subId,
  groupName: subId,
  ...extra,
})

test('手动组的固定 ID 与 store 的历史常量一致', () => {
  // 这两个名字必须指向同一个值：一个被 store/右键菜单用来归堆，另一个是
  // 对话框下拉的取值，对不上就会表现为"选完手动分组，节点跑去一个空组"。
  assert.equal(GROUP_MANUAL, MANUAL_GROUP_ID)
  assert.equal(MANUAL_GROUP_ID, '__manual')
})

test('归堆的键：订阅节点看 subId，手动节点看 group', () => {
  assert.equal(nodeGroupKey(fromSub('n1', 'sub-a')), 'sub-a')
  // 手动节点：后端算好的 groupKey 优先
  assert.equal(nodeGroupKey(manual('n2', { groupKey: 'sub-a' })), 'sub-a')
  // 没有 groupKey（老后端/单测裸对象）时退回本地推导
  assert.equal(nodeGroupKey({ id: 'n3', subId: 'sub-b' }), 'sub-b')
  // 手动节点没有分组 → 手动组
  assert.equal(nodeGroupKey(manual('n4')), MANUAL_GROUP_ID)
  assert.equal(nodeGroupKey(null), MANUAL_GROUP_ID)
  // 后端把"手动组"表示为空串，不能原样当成 keys 用（会与"没有分组"混在一起）
  assert.notEqual(nodeGroupKey(manual('n5')), '')
})

test('isSubNode 只看 subId：被放进订阅分组的手动节点仍是手动节点', () => {
  assert.equal(isSubNode(fromSub('n1', 'sub-a')), true, '订阅节点')
  assert.equal(isSubNode(manual('n0')), false, '手动节点')
  // 关键的一条：groupKey 非空但 subId 为空 = 手动节点被放进了订阅分组
  const moved = manual('n2', { group: 'sub-a', groupKey: 'sub-a', groupName: '机场一' })
  assert.equal(isSubNode(moved), false, '它仍然是手动节点，分组可以被改')
  assert.equal(nodeGroupValue(moved), 'sub-a')
  // 订阅节点的"用户设过的分组"恒为空（后端也不接受给它设）
  assert.equal(nodeGroupValue(fromSub('n3', 'sub-a', { group: 'sub-b' })), '')
})

test('可选项：两种节点都列出全部组（手动组 + 各条订阅）', () => {
  const subs = [sub('sub-b', '机场B'), sub('sub-a', '机场A')]

  // 【订阅节点也列出全部组】下拉放开之后，选一个别的组 = 把它从订阅里取出来；
  // 选回它自己那条订阅 = 什么都没改（判定见 nodedrag.js 的 nodeGroupChangeNeedsExtract）。
  // 上一轮这里期望的是空列表（界面据此禁用下拉），现在翻过来。
  // 顺序按 Sort、再按名字：sub-a 在前（传进来的数组顺序不许影响结果）。
  const forSub = groupOptions(subs, fromSub('n1', 'sub-a'))
  assert.deepEqual(
    forSub.map((o) => [o.value, o.label]),
    [
      [MANUAL_GROUP_ID, MANUAL_GROUP_LABEL],
      ['sub-a', '机场A'],
      ['sub-b', '机场B'],
    ],
    '订阅节点同样列出全部组，且顺序与列表一致',
  )
  // 它当前那一项必须在列表里，否则 el-select 会显示成"没选"（用户一保存就把归属改了）
  assert.ok(
    forSub.some((o) => o.value === 'sub-a'),
    '当前所属订阅必须在可选项里，且就是它的显示取值',
  )

  // 【列表行(NodeView)那份形状：没有 group 字段】后端给列表用的是 NodeView，
  // 它只有 subId / groupKey / groupName（见 internal/app 的 NodeView）。
  // 下拉的初值必须取 groupValueToField(nodeGroupKey(node))（NodeDialog 的初始化就是
  // 这么写的），否则订阅节点会以空串开局 —— 空串等于「手动节点」，用户打开对话框
  // 什么都不动也会被判成"换了组"，保存时把它悄悄提取出来。
  const viewRow = fromSub('n9', 'sub-a')
  delete viewRow.group
  assert.equal(nodeGroupKey(viewRow), 'sub-a', 'NodeView 的显示归属仍要靠 subId 推出来')
  assert.equal(groupValueToField(nodeGroupKey(viewRow)), 'sub-a', '它开局的取值就是那条订阅')
  const viewOpts = groupOptions(subs, viewRow)
  assert.ok(
    viewOpts.some((o) => o.value === groupValueToField(nodeGroupKey(viewRow))),
    '缺 group 字段的列表行也必须有对得上的选项（否则显示成没选）',
  )

  // 手动节点：手动组在最前，其余按 Sort
  const opts = groupOptions([sub('sub-b', '机场B', 2), sub('sub-a', '机场A', 1)], manual('n2'))
  assert.deepEqual(
    opts.map((o) => [o.value, o.label]),
    [
      [MANUAL_GROUP_ID, MANUAL_GROUP_LABEL],
      ['sub-a', '机场A'],
      ['sub-b', '机场B'],
    ],
  )
  // 顺序必须是稳定的：Sort 相同时按名字，而不是靠数组原始顺序
  const tie = groupOptions([sub('s2', '乙'), sub('s1', '甲')], manual('n3'))
  assert.deepEqual(tie.map((o) => o.label), [MANUAL_GROUP_LABEL, '甲', '乙'])
})

test('可选项：脏数据不崩、不产生不可选中的取值', () => {
  // 后端没加载完（订阅表是空的）也要能列出"手动节点"
  assert.deepEqual(groupOptions(undefined, manual('n1')), [
    { value: MANUAL_GROUP_ID, label: MANUAL_GROUP_LABEL, disabled: false },
  ])
  assert.deepEqual(groupOptions(null, manual('n1')).length, 1)
  // 元素缺 id、id 与哨兵撞名：跳过，而不是给出一个后端永远查不到的选项
  const opts = groupOptions(
    [null, {}, { subscription: {} }, sub('', '空'), sub(MANUAL_GROUP_ID, '撞名'), sub('ok', '好的')],
    manual('n2'),
  )
  assert.deepEqual(opts.map((o) => o.value), [MANUAL_GROUP_ID, 'ok'])
  // 没有名字的订阅给一个能看的兜底名
  assert.equal(groupOptions([sub('s1', '')], manual('n3'))[1].label, '订阅')
})

test('可选项：当前分组已不存在时要兜住（否则会显示成没选）', () => {
  // 订阅刚被删，这一行还留着那个 ID。下拉里必须有一个与当前值对得上的选项，
  // 否则 el-select 显示"请选择"，用户一按保存就把归属悄悄改掉了。
  const node = manual('n1', { group: 'gone', groupKey: 'gone', groupName: '旧机场' })
  const opts = groupOptions([sub('s1', '新机场')], node)
  const last = opts[opts.length - 1]
  assert.equal(last.value, 'gone')
  assert.match(last.label, /旧机场/)
  assert.match(last.label, /不存在/)
  // 没有分组名可用时也不能崩
  // 【注意 groupKey 必须给对】兜底问的是"下拉里**显示的**取值"（= nodeGroupKey），
  // 而不是 nodeGroupValue：订阅节点显示的是它的 subId，而 nodeGroupValue 对它恒为空串。
  // 少给 groupKey 的话这里会兜到 '手动节点'，用例就没在验它该验的那件事了。
  const opts2 = groupOptions([], manual('n2', { group: 'gone', groupKey: 'gone' }))
  assert.equal(opts2[1].value, 'gone')
})

test('落盘取值：哨兵 __manual 必须写成空串', () => {
  assert.equal(groupValueToField(MANUAL_GROUP_ID), '')
  assert.equal(groupValueToField(''), '')
  assert.equal(groupValueToField(null), '')
  assert.equal(groupValueToField(undefined), '')
  assert.equal(groupValueToField('   '), '')
  assert.equal(groupValueToField('sub-a'), 'sub-a')
  assert.equal(groupValueToField(' sub-a '), 'sub-a')
  // 最关键的一条：哨兵值绝不能原样落盘 —— 那会变成一个查不到的订阅 ID
  assert.notEqual(groupValueToField(MANUAL_GROUP_ID), MANUAL_GROUP_ID)
})

test('保存前校验：能明确说出为什么不行', () => {
  const opts = groupOptions([sub('s1', '机场')], manual('n1'))
  assert.equal(validateGroupChoice(MANUAL_GROUP_ID, opts), '')
  assert.equal(validateGroupChoice('s1', opts), '')
  assert.equal(validateGroupChoice('', opts), '请选择分组')
  assert.equal(validateGroupChoice('nope', opts), '这个分组已不存在，请重新选择')
  assert.equal(validateGroupChoice('s1', []), '当前节点不能修改分组')
  assert.equal(
    validateGroupChoice('s1', [{ value: 's1', label: 'x', disabled: true }]),
    '这个分组不能作为目标',
  )
  // 【订阅节点这一支】它当前所属的那条订阅必须在可选项里，于是"打开对话框原样保存"
  // 不会被判成非法值（那会让用户连改个备注都保存不了）。
  const subOpts = groupOptions([sub('s1', '机场')], fromSub('n2', 's1'))
  assert.equal(validateGroupChoice('s1', subOpts), '', '它自己那条订阅始终是合法取值')
  assert.equal(validateGroupChoice(MANUAL_GROUP_ID, subOpts), '', '手动组也是合法取值（= 提取）')
  // 后端给的 subId 却查不到订阅记录（脏配置 / 订阅刚被删）：选项里仍要有与当前取值
  // 对得上的一项，否则下拉会显示成"没选"，用户一按保存就把归属悄悄改掉了。
  // 【下标是 1 而不是"最后一项"】订阅表为空时列表只有两项（手动组 + 这条兜底）。
  const goneOpts = groupOptions([], fromSub('n3', 'gone'))
  assert.equal(goneOpts[1].value, 'gone')
  assert.equal(validateGroupChoice('gone', goneOpts), '', '兜底项必须能被选中，否则用户卡死在保存不了')
})

test('契约：对话框与右键菜单确实用上了这套判据', () => {
  // 【为什么用文本契约】本仓库的测试设施跑不了真机交互（见 tests/nodesort.test.mjs
  // 的同类说明）。这几条只保证模板没有退回自己写一份判据 —— 那正是这条规则
  // 最容易分叉的地方。
  const dlg = src('../src/components/dialogs/NodeDialog.vue')
  assert.match(dlg, /import\s*\{[^}]*groupOptions as buildGroupOptions[^}]*\}\s*from\s*'\.\.\/\.\.\/nodegroup'/)
  assert.match(dlg, /isSubNode/)
  assert.match(dlg, /label="分组"/)
  // 【下拉必须放开成全部组】上一轮这里钉的是 :disabled="!canPickGroup"（订阅节点禁用）。
  // 现在两种节点都能选，禁用这条路必须彻底删掉 —— 只放开选项而留着 disabled 的话，
  // 界面看上去还是"订阅节点不能改分组"。
  assert.doesNotMatch(dlg, /canPickGroup/, '订阅节点禁选这条路必须删干净，不许留下半截')
  assert.doesNotMatch(dlg, /:disabled="!canPickGroup"/)
  assert.match(dlg, /groupValueToField\(form\.group\)/)
  // 【保存与拖动必须同一套判据】对话框不能自己再写一份"是不是订阅节点"的判定，
  // 那正是最容易分叉的地方（换组的落点见 nodedrag.js 的 nodeGroup*AfterDialogSave）。
  assert.match(dlg, /nodeGroupChangeNeedsExtract/)
  assert.match(dlg, /confirmSubExtraction/)
  // Editing and extraction now share one version-checked backend transaction.
  assert.match(dlg, /payload\.targetGroup = groupValueToField\(form\.group\)/)
  assert.doesNotMatch(dlg, /await store\.moveNodes/)
  assert.doesNotMatch(dlg, /await api\.deactivate/)

  const menu = src('../src/components/ContextMenu.vue')
  assert.match(menu, /移到分组/)
  assert.match(menu, /groupOptions as buildGroupOptions/)
  assert.match(menu, /api\.getNode/)
  assert.match(menu, /api\.updateNode/)
  // 菜单里选择"手动节点"那一组时，落盘同样必须写回空串
  assert.match(menu, /full\.group = groupValueToField\(target\)/)

  // 列表归堆也必须走同一个键，不能自己再写一遍 n.subId || '__manual'
  const store = src('../src/store.js')
  assert.match(store, /nodeGroupKey/)
  assert.doesNotMatch(store, /n\.subId \|\|/)
})
