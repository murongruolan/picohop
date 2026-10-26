/**
 * 「域名分流」规则行拖拽排序：纯判定 + 组件文本契约的验证脚本（node --test）。
 *
 * 【要盯住的那几条】这套交互里最容易"看起来对、其实错"的地方有四类：
 *   1. **3px 位移门槛**：没有它，点一下抓手（或手抖一像素）就被当成拖动，
 *      顺序会莫名其妙地跳；门槛也不能太大（这个项目刚因为"长按 260ms"被投诉过，
 *      所以这里只有位移、没有时间门槛）。
 *   2. **落点必须是"邻居 id"**，不是下标。拖动过程中列表可能已被别处改过
 *      （用户中途删了一行、或关掉某条规则），下标会指到另一条规则上。
 *   3. **空操作必须被判掉**：拖回原位时不能重排数组 —— 一重排 `settingsDirty`
 *      就变真，用户什么都没改却被要求保存。
 *   4. **拖完那一下 click 必须被吞掉**（组件文本契约那条钉住守卫还在）。
 *
 * 【没有验到的】没有 DOM、没有 Element Plus、没有真机拖拽：抓手长什么样、
 * 插入线画在哪一像素、光标有没有变，都只是文本契约，不等于观感与手感。
 *
 * 跑法：cd desktop/frontend && npm test
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { spawnSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import {
  RULE_DRAG_TOLERANCE_PX,
  beyondDragTolerance,
  ensureRuleIds,
  isRuleDragStart,
  makeRuleId,
  moveRule,
  resolveRuleDrop,
  ruleDropZone,
  stripRuleIds,
} from '../src/ruledrag.js'

const src = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8')

const rule = (id, extra = {}) => ({
  id,
  type: 'domain-suffix',
  value: `${id}.example.com`,
  action: 'direct',
  enabled: true,
  ...extra,
})

const rows = (ids) => ids.map((id) => ({ id }))
const idsOf = (list) => list.map((r) => r.id)

// ---------------------------------------------------------------------------
// 3px 位移门槛
// ---------------------------------------------------------------------------

test('位移门槛：正好 3px 就算开始拖（含边界），2px 不算', () => {
  assert.equal(RULE_DRAG_TOLERANCE_PX, 3)
  assert.equal(beyondDragTolerance(0, 2), false)
  assert.equal(beyondDragTolerance(0, 3), true)
  assert.equal(beyondDragTolerance(0, -3), true)
})

test('拖动判定逐轴比较：斜着划一点点不算（直线距离过线也不能算）', () => {
  const start = { x: 100, y: 100 }
  assert.equal(isRuleDragStart(start, { x: 102, y: 102 }), false)
  assert.equal(isRuleDragStart(start, { x: 103, y: 100 }), true)
  assert.equal(isRuleDragStart(start, { x: 100, y: 97 }), true)
  // 缺坐标时不许崩、也不许当成拖动
  assert.equal(isRuleDragStart(null, { x: 0, y: 0 }), false)
})

// ---------------------------------------------------------------------------
// 落点：上半 = 插到这一行之前，下半 = 之后
// ---------------------------------------------------------------------------

test('落点按行的中线分：上半 before / 下半 after', () => {
  const rect = { top: 100, height: 40 }
  assert.equal(ruleDropZone(110, rect), 'before')
  assert.equal(ruleDropZone(139, rect), 'after')
  // 正好在中线：归 after（与表格那边同一个判据）
  assert.equal(ruleDropZone(120, rect), 'after')
  assert.equal(ruleDropZone(110, null), 'after')
})

test('落到某一行下半 → 插到**下一行**之前；最后一行下半 → 末尾（null）', () => {
  const list = rows(['a', 'b', 'c'])
  assert.deepEqual(resolveRuleDrop({ rows: list, draggedId: 'a', hit: { id: 'b' }, zone: 'before' }), {
    beforeId: 'b',
    noop: true, // 落在自己的下一行上半 = 原位
  })
  assert.deepEqual(resolveRuleDrop({ rows: list, draggedId: 'a', hit: { id: 'b' }, zone: 'after' }), {
    beforeId: 'c',
    noop: false,
  })
  assert.deepEqual(resolveRuleDrop({ rows: list, draggedId: 'a', hit: { id: 'c' }, zone: 'after' }), {
    beforeId: null,
    noop: false,
  })
  // 相邻回拖：c 落在 b 的下半 = 插到 c 自己之前（也就是原位），
  // 组件拿到 noop 就不动数组
  assert.deepEqual(resolveRuleDrop({ rows: list, draggedId: 'c', hit: { id: 'b' }, zone: 'after' }), {
    beforeId: 'c',
    noop: true,
  })
  // 非相邻回拖：c 落在 a 的下半 = 插到 b 之前（真的往前挪了）
  assert.deepEqual(resolveRuleDrop({ rows: list, draggedId: 'c', hit: { id: 'a' }, zone: 'after' }), {
    beforeId: 'b',
    noop: false,
  })
})

test('拖到自己身上：没有可落的语义（null），绝不把它甩到末尾', () => {
  const list = rows(['a', 'b', 'c'])
  assert.equal(resolveRuleDrop({ rows: list, draggedId: 'b', hit: { id: 'b' }, zone: 'before' }), null)
  assert.equal(resolveRuleDrop({ rows: list, draggedId: 'b', hit: { id: 'b' }, zone: 'after' }), null)
  // 没有命中任何行（指针在列表外）
  assert.equal(resolveRuleDrop({ rows: list, draggedId: 'b', hit: null }), null)
})

test('拖回原位是空操作：noop 为真，组件据此**什么都不做**', () => {
  const list = rows(['a', 'b', 'c', 'd'])
  // b 落在 c 的上半 = 还是排在 c 前面 = 原位
  assert.deepEqual(resolveRuleDrop({ rows: list, draggedId: 'b', hit: { id: 'c' }, zone: 'before' }), {
    beforeId: 'c',
    noop: true,
  })
  // b 落在 a 的下半 = 插到 b（自己的下一行）之前 = 原位
  assert.deepEqual(resolveRuleDrop({ rows: list, draggedId: 'b', hit: { id: 'a' }, zone: 'after' }), {
    beforeId: 'b',
    noop: true,
  })
  // 已经在末尾的那一条，落在自己的下半（= 末尾）也没有可落的语义
  assert.equal(resolveRuleDrop({ rows: rows(['a', 'b']), draggedId: 'b', hit: { id: 'b' }, zone: 'after' }), null)
  // 真正要动的时候 noop 必须是假（否则拖动会"看起来没反应"）
  assert.equal(resolveRuleDrop({ rows: list, draggedId: 'd', hit: { id: 'a' }, zone: 'before' }).noop, false)
})

// ---------------------------------------------------------------------------
// 重排
// ---------------------------------------------------------------------------

test('moveRule：插到某条之前 / 末尾，并且不改原数组', () => {
  const list = [rule('a'), rule('b'), rule('c'), rule('d')]

  assert.deepEqual(idsOf(moveRule(list, 'd', 'b')), ['a', 'd', 'b', 'c'])
  assert.deepEqual(idsOf(moveRule(list, 'a', 'c')), ['b', 'a', 'c', 'd'])
  assert.deepEqual(idsOf(moveRule(list, 'a', null)), ['b', 'c', 'd', 'a'])
  // 原数组必须原封不动（v-model 绑的是它，就地改不会触发重渲染）
  assert.deepEqual(idsOf(list), ['a', 'b', 'c', 'd'])
})

test('moveRule：id 或落点不存在时保持原顺序，且不丢行', () => {
  const list = [rule('a'), rule('b')]
  assert.deepEqual(idsOf(moveRule(list, 'nope', 'b')), ['a', 'b'])
  assert.deepEqual(idsOf(moveRule(list, 'a', 'nope')), ['b', 'a'])
  assert.deepEqual(idsOf(moveRule(null, 'a', null)), [])
  // 内容（不只是 id）必须跟着走
  const moved = moveRule(list, 'a', null)
  assert.equal(moved[1].value, 'a.example.com')
})

test('落点契约：resolveRuleDrop + moveRule 合起来就是用户看到的结果', () => {
  const list = [rule('a'), rule('b'), rule('c'), rule('d')]
  // 把 a 拖到 c 的下半（= 插到 d 之前）
  const drop = resolveRuleDrop({ rows: rows(idsOf(list)), draggedId: 'a', hit: { id: 'c' }, zone: 'after' })
  assert.equal(drop.noop, false)
  assert.deepEqual(idsOf(moveRule(list, 'a', drop.beforeId)), ['b', 'c', 'a', 'd'])

  // 往前拖一格（d 落在 c 的上半）必须真的往前挪一位
  const back = resolveRuleDrop({ rows: rows(idsOf(list)), draggedId: 'd', hit: { id: 'c' }, zone: 'before' })
  assert.equal(back.noop, false)
  assert.deepEqual(idsOf(moveRule(list, 'd', back.beforeId)), ['a', 'b', 'd', 'c'])
})

// ---------------------------------------------------------------------------
// 界面坐标（id）：不落盘，读回来补、提交前剥
// ---------------------------------------------------------------------------

test('ensureRuleIds：每一行都有稳定 id；已有的 id 不被改写', () => {
  const out = ensureRuleIds([{ type: 'domain', value: 'a.com', action: 'direct', enabled: true }], 1)
  assert.equal(out.length, 1)
  assert.equal(typeof out[0].id, 'string')
  assert.ok(out[0].id)

  const keep = ensureRuleIds([rule('r7')], 1)
  assert.equal(keep[0].id, 'r7')
  // 空数组 / null 都不能炸
  assert.deepEqual(ensureRuleIds(null), [])
})

test('makeRuleId 是给界面用的坐标，stripRuleIds 提交前必须把它剥掉', () => {
  assert.equal(makeRuleId(3), 'r3')
  const rules = ensureRuleIds([rule('r1'), rule('r2')], 3)
  const wire = stripRuleIds(rules)
  assert.deepEqual(wire, [
    { type: 'domain-suffix', value: 'r1.example.com', action: 'direct', enabled: true },
    { type: 'domain-suffix', value: 'r2.example.com', action: 'direct', enabled: true },
  ])
  for (const r of wire) {
    assert.equal('id' in r, false, '配置里不许出现界面坐标 id')
  }
  // 缺字段的行也要给全四个键（否则后端拿到 undefined 会当成"没填"）
  assert.deepEqual(stripRuleIds([{}]), [{ type: '', value: '', action: '', enabled: true }])
})

// ---------------------------------------------------------------------------
// 组件文本契约（本仓库的测试设施没有 DOM，只能钉"用了这些函数、接上了这些事件"）
// ---------------------------------------------------------------------------

test('SettingsDialog 的规则行：接上了纯判定模块、抓手、指示线与吞 click', () => {
  const vue = src('../src/components/dialogs/SettingsDialog.vue')
  // 复用同一套判定（而不是在组件里重写一遍门槛/落点）
  assert.match(vue, /from '\.\.\/\.\.\/ruledrag'/)
  assert.match(vue, /isRuleDragStart\(/)
  assert.match(vue, /ruleDropZone\(/)
  assert.match(vue, /resolveRuleDrop\(/)
  assert.match(vue, /moveRule\(/)
  // 抓手 + 指针事件（不是 HTML5 拖放：那会抢走文本框的选择与点击）
  assert.match(vue, /class="cp-rule-grip"/)
  assert.match(vue, /@pointerdown\.stop="startRuleDrag/)
  assert.match(vue, /addEventListener\('pointermove'/)
  // 拖完吞掉紧随其后的 click
  assert.match(vue, /settledDrag/)
  assert.match(vue, /@click="onRuleHandleClick"/)
  // 插入指示线挂在 body 上（要能画到列表容器之外）
  assert.match(vue, /cp-rule-dropline/)
  // 键盘可达的替代：上移 / 下移
  assert.match(vue, /moveRuleBy\(r\.id, -1\)/)
  assert.match(vue, /moveRuleBy\(r\.id, 1\)/)
})

test('SettingsDialog：分流端口与默认动作的读写与兜底都在', () => {
  const vue = src('../src/components/dialogs/SettingsDialog.vue')
  // 端口：数字输入 + "0 = 关闭"的说明 + 读回/保存前的兜底
  assert.match(vue, /v-model="form\.rulePort"/)
  assert.match(vue, /0 = 关闭/)
  assert.match(vue, /function normalizeRulePort/)
  assert.match(vue, /form\.rulePort = normalizeRulePort\(form\.rulePort\)/)
  // 默认动作：空串 = 直连这一档必须能在下拉里选到
  assert.match(vue, /v-model="form\.ruleDefaultAction"/)
  assert.match(vue, /label="直连" value=""/)
  // 默认动作与规则动作都指向节点 id（与后端同一套表示法）
  assert.match(vue, /ruleActionOptions/)
  // 提交前剥掉界面坐标、补上空默认动作
  assert.match(vue, /rules: stripRuleIds\(form\.rules\)/)
  assert.match(vue, /ruleDefaultAction: form\.ruleDefaultAction \|\| ''/)
})

test('api.js：分流端口状态查询与后端方法名逐字一致', () => {
  const api = src('../src/api.js')
  assert.match(api, /getRulesPortStatus: \(\) => call\('GetRulesPortStatus'\)/)

  // 【为什么还要另起一个进程】"名字对不对"不该只靠文本契约：真实 src/api.js 里
  // 有 `./notify` 这种没扩展名的导入，只有 loader 能补上；而主进程的 loader 又把
  // src/api.js 换成了假 api。所以与 clear_logs.test.mjs 同款：起一个带
  // ?stub=wails-recorder.mjs 的子进程，让桥接调用只记录、不真的打到后端。
  // 名字写错（漏 Get、大小写不对）时这条立刻红。
  const loaderUrl = `${new URL('./loader.mjs', import.meta.url).href}?stub=wails-recorder.mjs`
  const probe = new URL('./probe/rules_port_binding.mjs', import.meta.url)
  const out = spawnSync(process.execPath, [fileURLToPath(probe), loaderUrl, 'getRulesPortStatus'], {
    encoding: 'utf8',
  })
  const line = out.stdout.trim().split('\n').pop() || ''
  const report = JSON.parse(line || '{}')
  assert.deepEqual(
    report.callNames,
    ['main.API.GetRulesPortStatus'],
    `名字必须与 Go 侧冻结的接口逐字一致（子进程输出：${out.stdout.trim()} ${out.stderr.trim()}）`,
  )
})

test('文案边界：界面上要写明"只在分流端口生效"与"本期不做 DNS / 进程分流"', () => {
  const vue = src('../src/components/dialogs/SettingsDialog.vue')
  assert.match(vue, /规则只在「分流端口」上生效/)
  assert.match(vue, /绝不静默直连/)
  assert.match(vue, /DNS 分流/)
  assert.match(vue, /进程 \/ 应用分流不在本期/)
})
