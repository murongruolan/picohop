/**
 * 列表悬停高亮：**"同一时刻只有一行有色"** 的可判定守卫。
 *
 * 【这个文件守的是什么】使用者实报：鼠标压在手动节点上，他刚离开的那一行
 * （例如「kc 分组的第一个节点」）也带底色，而且偶发。真机取证结论两句话：
 *   1. 那一行的 classList 是干净的 —— 底色不是"类"给的，是
 *      `transition: background-color .25s` 把上一行的颜色**淡出**的中间态；
 *   2. 淡入的那一行才是有类的（`.cp-row-hover`，按行身份加）。
 * 所以"只有一行有色"要同时成立两件事：
 *   · 亮哪一行只由一个身份类决定（而且 :hover 那条必须被压成 transparent）；
 *   · 表体单元格**不能有背景过渡**（任何淡出都必然让上一行继续有色）。
 *
 * 【为什么用"规则清单"而不是读图】上一版交付就是拿肉眼看图 + 用颜色字符串精确比对，
 * 结果把 `rgba(79,124,255,0.0x)`（过渡中间态）判成了"没色"，缺陷从眼皮底下漏过去。
 * 这里改成对 CSS 规则清单做**集合断言**：多一条、少一条、改一个值都会红。
 */
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import {
  backgroundPainters,
  backgroundTransitions,
  hoverPaintProblems,
  styleBlockOf,
} from './hoverpaint.mjs'

const vueSrc = readFileSync(new URL('../src/components/NodeTable.vue', import.meta.url), 'utf8')
const css = styleBlockOf(vueSrc)

test('NodeTable.vue：取得到 <style> 段，且里面确实有行底色的规则', () => {
  assert.ok(css.length > 1000, 'style 段没取到（选择器/文件被改动了？）')
  assert.ok(backgroundPainters(css).length >= 4, `行底色规则太少，可能正则失配：${backgroundPainters(css).length}`)
})

test('"只有一行有色"的前提全部成立（缺一条就复现缺陷）', () => {
  const problems = hoverPaintProblems(css)
  assert.deepEqual(problems, [], `行底色规则清单不合格：\n  - ${problems.join('\n  - ')}`)
})

test('清单是正确的：能上底色的规则**恰好**是这几条（多一条就要重审）', () => {
  const got = backgroundPainters(css)
    .map((p) => `${p.selector} => ${p.background}`)
    .sort()
  // 【两边都要排序再比】deepEqual 对数组是**按顺序**比的；只排一边会得到
  // 一份"内容一模一样却报错"的假红（写这条时踩过一次）。
  const want = [
    '.cp-table-wrap .el-table__body tr.cp-group-row.cp-drop-group > td.el-table__cell => var(--cp-brand-soft) !important',
    '.cp-table-wrap .el-table__body tr.cp-group-row.cp-row-hover > td.el-table__cell => var(--cp-group-bg-hover) !important',
    '.cp-table-wrap .el-table__body tr.cp-group-row > td.el-table__cell => var(--cp-group-bg)',
    '.cp-table-wrap .el-table__body tr.cp-row-dragging > td.el-table__cell => var(--cp-brand-soft) !important',
    '.cp-table-wrap .el-table__body tr.cp-row-hover > td.el-table__cell => var(--cp-brand-soft) !important',
    '.cp-table-wrap .el-table__body tr.cp-row-selected > td.el-table__cell => var(--cp-brand-soft) !important',
    '.cp-table-wrap .el-table__body tr.cp-row-selected.cp-row-hover > td.el-table__cell => var(--cp-brand-soft) !important',
    '.cp-table-wrap .el-table__body tr:hover > td.el-table__cell => transparent !important',
  ].sort()
  assert.deepEqual(got, want)
})

test('表体单元格的背景过渡被关掉（有淡出 = 一定有 250ms 两行同时有色）', () => {
  const t = backgroundTransitions(css)
  assert.deepEqual(
    t.map((x) => `${x.selector} => ${x.transition}`),
    ['.cp-table-wrap .el-table--enable-row-transition .el-table__body td.el-table__cell => none'],
    '表体单元格除了"过渡关掉"之外不该再声明 transition（淡出会让上一行继续有色）',
  )
})

// ---------------------------------------------------------------------------
// 能红证明：把关键的两条分别去掉/改坏，检查器**必须**报出来。
// 这四条断言跑在 `npm test` 里，所以"检查器本身失效"也会被抓住。
// ---------------------------------------------------------------------------
test('能红：去掉"过渡关掉"那条 → 必须报问题', () => {
  const broken = css.replace(
    /\.cp-table-wrap \.el-table--enable-row-transition \.el-table__body td\.el-table__cell\s*\{[^}]*\}/,
    '',
  )
  assert.notEqual(broken, css, '替换没生效，说明那条规则的选择器变了')
  const problems = hoverPaintProblems(broken)
  assert.ok(
    problems.some((p) => p.includes('背景过渡')),
    `去掉过渡抑制后必须报出来，实际：${JSON.stringify(problems)}`,
  )
})

test('能红：把过渡改成"慢慢淡出" → 必须报问题', () => {
  const broken = css.replace(
    /(\.cp-table-wrap \.el-table--enable-row-transition \.el-table__body td\.el-table__cell\s*\{[^}]*transition:\s*)none/,
    '$1background-color .25s',
  )
  const problems = hoverPaintProblems(broken)
  assert.ok(
    problems.some((p) => p.includes('过渡必须为 none')),
    `过渡不是 none 时必须报出来，实际：${JSON.stringify(problems)}`,
  )
})

test('能红：去掉压掉 :hover 底色的那条 → 必须报问题', () => {
  const broken = css.replace(/\.cp-table-wrap \.el-table__body tr:hover\s*>\s*td\.el-table__cell\s*\{[^}]*\}/, '')
  assert.notEqual(broken, css)
  const problems = hoverPaintProblems(broken)
  assert.ok(
    problems.some((p) => p.includes('抑制规则')),
    `去掉 :hover 抑制后必须报出来，实际：${JSON.stringify(problems)}`,
  )
})

test('能红：偷偷多加一条能给节点行上底色的规则 → 必须报问题', () => {
  const broken = css + '\n.cp-table-wrap .el-table__body tr.el-table__row:nth-child(3) > td.el-table__cell { background: var(--cp-brand-soft); }\n'
  const problems = hoverPaintProblems(broken)
  assert.ok(
    problems.some((p) => p.includes('多出一条')),
    `多一条上色规则必须报出来，实际：${JSON.stringify(problems)}`,
  )
})
