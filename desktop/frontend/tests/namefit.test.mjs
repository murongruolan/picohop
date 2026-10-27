/**
 * 「别名」列长名字必须是**规范省略号**（而不是从中间硬切断字）的回归测试。
 *
 * 【为什么值得单独一个文件】这次的坏法**不抛异常、也不让别的测试变红**：
 * 名字盒右边界与 `.cell` 的裁剪边界重合时，`text-overflow:ellipsis` 画出的"…"
 * 会被 `.cell` 的 `overflow:hidden` 切掉最后一个点 —— 页面照常渲染，
 * 只是长名字看起来"断字"。真机数字（WebView2 + CDP，132px 列宽）：
 *   · `.cell` 边框盒 131、内边距 10/10 ⇒ 裁剪右界在相对 121.00px；
 *   · 名字 span 右边界 **也**在 121.00px（零预留）；
 *   · 省略号三个点的墨迹落在 x 276-277 / 280-281 / **283-284**，裁剪边界 287，
 *     而"…"的墨迹跨 5 列 —— 最后一个点就只有 3px 可用，被切半颗；
 *   · 给 `.cp-name` 留 8px 后，末点退到 277-278（离边界 9px），三点完整。
 *
 * 【本文件能钉住什么、钉不住什么】能钉住"结构前提"（预留、三件套、title 兜底、
 * 抓手与别名盒的既有口径），钉不住最终像素 —— 像素那部分靠 .cache/probe3 下的
 * 真机量测与截图。判据与算术收在 tests/namefit.mjs。
 *
 * 【每一条怎么才会变红】见文件末尾。
 */
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import {
  ELLIPSIS_INK_PX,
  MIN_NAME_PADDING_RIGHT_PX,
  NAME_TEXT_SELECTOR,
  cascadeProblems,
  nameEllipsisProblems,
  ruleSourcesOf,
} from './namefit.mjs'
import { effectiveValue } from './tagfit.mjs'

const read = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8')

const NODE_TABLE = read('../src/components/NodeTable.vue')
const NODE_CELL = read('../src/components/NodeCell.vue')
const STYLES = read('../src/styles.css')

const sources = { 'NodeTable.vue': NODE_TABLE, 'NodeCell.vue': NODE_CELL, 'styles.css': STYLES }
const rules = ruleSourcesOf(sources)

/** 别名那一支模板（从 `col === 'name'` 到下一个分支）。 */
const nameBranch = (() => {
  const tpl = NODE_CELL.slice(NODE_CELL.indexOf('<template>'))
  const a = tpl.indexOf(`v-else-if="col === 'name'"`)
  const b = tpl.indexOf(`v-else-if="col === 'listenPort'"`)
  return a >= 0 && b > a ? tpl.slice(a, b) : ''
})()

/** 抓手那一整条规则（NodeCell.vue 的 .cp-grip 声明块：宽度/占位）。 */
const gripRule = (NODE_CELL.match(/\.cp-grip\s*\{[^}]*\}/) || [''])[0]
/** 抓手"钉住不收缩"那条（NodeTable.vue 的 td.cp-name-cell .cp-grip）。 */
const gripFitRule = (NODE_TABLE.match(/\.cp-table-wrap \.el-table__body td\.cp-name-cell \.cp-grip\s*\{[^}]*\}/) || [''])[0]

/** 便捷：拿当前源码跑一遍检查器。 */
const check = (over = {}) =>
  nameEllipsisProblems({
    rules,
    nameCellTemplate: nameBranch,
    gripRuleBody: `${gripRule}\n${gripFitRule}`,
    ...over,
  })

// ---------------------------------------------------------------------------
// 一、前提：真的读到了东西（否则下面的断言全是"空过"）
// ---------------------------------------------------------------------------
test('前提：取到了别名模板、名字盒规则与抓手规则', () => {
  assert.ok(nameBranch.length > 100, 'NodeCell.vue 里没切出「别名」那一支模板')
  assert.ok(nameBranch.includes('class="cp-name"'), '别名模板里没有 .cp-name')
  assert.ok(rules.some((r) => r.selector.split(',').some((s) => s.trim() === '.cp-name')), 'styles.css 里找不到 .cp-name 规则')
  assert.ok(rules.some((r) => r.selector.split(',').some((s) => s.trim() === NAME_TEXT_SELECTOR)), `找不到 ${NAME_TEXT_SELECTOR} 规则`)
  assert.ok(gripRule.includes('width'), 'NodeCell.vue 里找不到 .cp-grip 规则')
})

// ---------------------------------------------------------------------------
// 二、当前代码必须合格
// ---------------------------------------------------------------------------
test('当前代码：别名省略号口径全部合格', () => {
  const problems = check()
  assert.deepEqual(problems, [], `别名省略号口径有问题：\n  - ${problems.join('\n  - ')}`)
})

test('名字盒的右侧预留必须真的够画一个省略号', () => {
  // 这条是本次修复的核心：预留不足时"…"的墨迹会被 .cell 的 overflow:hidden 切掉。
  assert.ok(
    ELLIPSIS_INK_PX > 5,
    `省略号墨迹宽 ${ELLIPSIS_INK_PX}px 必须大于 5px（真机量出来的 5 个像素列），否则本文件的算术前提变了`,
  )
  // 预留下限必须落在 [6, 墨迹宽]：太小会切点（真机 0/4px 都切），
  // 太大等于白白从名字上扣掉可用宽度（真机 8px 已够）。
  assert.ok(
    MIN_NAME_PADDING_RIGHT_PX >= 6 && MIN_NAME_PADDING_RIGHT_PX <= Math.ceil(ELLIPSIS_INK_PX),
    `预留下限 ${MIN_NAME_PADDING_RIGHT_PX}px 必须落在 [6, ${Math.ceil(ELLIPSIS_INK_PX)}] 之间：太小会切点，太大会白占列宽`,
  )
  // 当前实现留的就是 8px（见 styles.css）——比下限宽、又不像 10px 以上那样白扣一个字符。
  assert.equal(effectiveValue(rules, '.cp-name', 'padding-right'), '8px')
})

test('三件套必须落在"真正被约束的那个盒子"（名字 span）上', async () => {
  const { effectiveValue: eff } = await import('./tagfit.mjs')
  assert.equal(eff(rules, NAME_TEXT_SELECTOR, 'overflow'), 'hidden')
  assert.equal(eff(rules, NAME_TEXT_SELECTOR, 'text-overflow'), 'ellipsis')
  assert.equal(eff(rules, NAME_TEXT_SELECTOR, 'white-space'), 'nowrap')
})

test('别名格的 .cell 规则特异性必须赢过 Element Plus 的 .el-table .cell', () => {
  const problems = cascadeProblems({ rules })
  assert.deepEqual(problems, [], `级联口径有问题：\n  - ${problems.join('\n  - ')}`)
})

// ---------------------------------------------------------------------------
// 三、能红证明：把源码改坏，检查器**必须**报出来
// ---------------------------------------------------------------------------

/** 只动 styles.css 的规则文本，其余来源不变。 */
const breakStyles = (fn) => {
  const next = fn(STYLES)
  assert.notEqual(next, STYLES, '替换没生效 —— 那段规则文本变了？')
  return ruleSourcesOf({ ...sources, 'styles.css': next })
}

test('能红①：删掉 .cp-name 的 padding-right → 必须报', () => {
  const brokenRules = breakStyles((css) =>
    css.replace(/(\.cp-name\s*\{[^}]*?)\n\s*padding-right:\s*8px;/, '$1'),
  )
  const problems = check({ rules: brokenRules })
  assert.ok(
    problems.some((p) => p.includes('padding-right')),
    `删掉预留必须报出来，实际：${JSON.stringify(problems)}`,
  )
})

test('能红②：把 .cp-name 的 padding-right 改小到 2px → 必须报', () => {
  const brokenRules = breakStyles((css) => css.replace(/(\.cp-name\s*\{[^}]*?)padding-right:\s*8px;/, '$1padding-right: 2px;'))
  const problems = check({ rules: brokenRules })
  assert.ok(
    problems.some((p) => p.includes('小于所需下限')),
    `预留不足必须报出来，实际：${JSON.stringify(problems)}`,
  )
})

test('能红③：去掉名字 span 的 text-overflow:ellipsis → 必须报', () => {
  const brokenRules = breakStyles((css) =>
    css.replace(/(\.cp-name span\s*\{[^}]*?)\n\s*text-overflow:\s*ellipsis;/, '$1'),
  )
  const problems = check({ rules: brokenRules })
  assert.ok(
    problems.some((p) => p.includes('text-overflow')),
    `去掉 text-overflow 必须报出来，实际：${JSON.stringify(problems)}`,
  )
})

test('能红④：去掉名字 span 的 overflow:hidden → 必须报', () => {
  const brokenRules = breakStyles((css) => css.replace(/(\.cp-name span\s*\{[^}]*?)\n\s*overflow:\s*hidden;/, '$1'))
  const problems = check({ rules: brokenRules })
  assert.ok(
    problems.some((p) => p.includes('overflow=')),
    `去掉 overflow:hidden 必须报出来，实际：${JSON.stringify(problems)}`,
  )
})

test('能红⑤：把名字 span 的 white-space 改成 normal（会长名字折行/断字）→ 必须报', () => {
  const brokenRules = breakStyles((css) => css.replace(/(\.cp-name span\s*\{[^}]*?)white-space:\s*nowrap;/, '$1white-space: normal;'))
  const problems = check({ rules: brokenRules })
  assert.ok(
    problems.some((p) => p.includes('white-space')),
    `white-space 改成 normal 必须报出来，实际：${JSON.stringify(problems)}`,
  )
})

test('能红⑥：把模板里 :title="row.name" 删掉（切掉就完事）→ 必须报', () => {
  const brokenBranch = nameBranch.replace(':title="row.name"', '')
  const problems = check({ nameCellTemplate: brokenBranch })
  assert.ok(
    problems.some((p) => p.includes('title')),
    `删掉 title 兜底必须报出来，实际：${JSON.stringify(problems)}`,
  )
})

test('能红⑦：把抓手的 width:14px 改掉 → 必须报（保护它的占位与命中区）', () => {
  const brokenGrip = gripRule.replace('width: 14px;', 'width: 10px;')
  const problems = check({ gripRuleBody: brokenGrip })
  assert.ok(
    problems.some((p) => p.includes('14px')),
    `改掉抓手宽度必须报出来，实际：${JSON.stringify(problems)}`,
  )
})

test('能红⑧（自检）：显式删掉 span 的 min-width:0 **不**报 —— 如实记录它不是必需项', () => {
  // 【为什么这条要写成"不报"】真机实测：名字 span 自己带 overflow:hidden，
  // 按 flexbox 口径这已经让它的自动最小尺寸变成 0，显式 min-width:0 是冗余的。
  // 如果哪天有人把它变成必需项（比如 span 的 overflow 被去掉），这里的断言会红，
  // 提醒把口径同步改回"必需"。
  const brokenRules = breakStyles((css) => css.replace(/(\.cp-name span\s*\{[^}]*?)\n\s*min-width:\s*0;/, '$1'))
  const problems = check({ rules: brokenRules })
  assert.deepEqual(
    problems,
    [],
    `实测 min-width:0 对名字 span 是冗余的（span 自带 overflow:hidden）；若它变成必需，请把 namefit.mjs 的口径改成必需并更新这条：${JSON.stringify(problems)}`,
  )
})

// ---------------------------------------------------------------------------
// 四、触类旁通：其余"可能很长 + 纯文本"的列不许退回成"硬切"
// ---------------------------------------------------------------------------
test('其余长文本列（地址/备注/前置）必须继续用 .cp-ellipsis 三件套', () => {
  assert.equal(effectiveValue(rules, '.cp-ellipsis', 'overflow'), 'hidden')
  assert.equal(effectiveValue(rules, '.cp-ellipsis', 'text-overflow'), 'ellipsis')
  assert.equal(effectiveValue(rules, '.cp-ellipsis', 'white-space'), 'nowrap')
  assert.equal(effectiveValue(rules, '.cp-ellipsis', 'display'), 'block')
  // 三处用它的模板都还在，并且都带 title 兜底
  const cellTpl = NODE_CELL.slice(NODE_CELL.indexOf('<template>'))
  for (const key of ['server', 'remark', 'front']) {
    assert.ok(
      new RegExp(`col === '${key}'`).test(cellTpl),
      `NodeCell.vue 里找不到 col === '${key}' 分支`,
    )
  }
  const ellipsisUses = cellTpl.match(/class="[^"]*cp-ellipsis[^"]*"[^>]*:title=/g) || []
  assert.ok(ellipsisUses.length >= 3, `用 .cp-ellipsis 且带 title 的模板只剩 ${ellipsisUses.length} 处（应为 地址/备注/前置 三处）`)
})

/**
 * 【怎么让它变红】（每条都在本次改动里实跑过一次，确认不是"永远绿"的装饰性断言）
 *   ① 删掉 `.cp-name { padding-right: 8px }`            → ① 红
 *   ② 把它改成 `padding-right: 2px`                      → ② 红
 *   ③ 删掉 `.cp-name span { text-overflow: ellipsis }`   → ③ 红
 *   ④ 删掉 `.cp-name span { overflow: hidden }`          → ④ 红
 *   ⑤ 把它改成 `white-space: normal`                     → ⑤ 红
 *   ⑥ 删掉模板里的 `:title="row.name"`                   → ⑥ 红
 *   ⑦ 把 `.cp-grip { width: 14px }` 改掉                 → ⑦ 红
 *   ⑧ 删掉 `.cp-name span { min-width: 0 }`              → **不报**（实测冗余，断言的就是这一点）
 *   ⑨ 把 `.cp-ellipsis` 任一声明改掉 / 删掉一个用它的模板分支 → 第四节红
 */
