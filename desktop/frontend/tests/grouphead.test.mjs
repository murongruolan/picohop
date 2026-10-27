/**
 * 分组头行的两个布局缺陷的回归测试。
 *
 * 【为什么需要一个新文件】
 *   这次坏掉的是**两件谁都不会报错的事**：
 *     ① 组头行的横向合并（span-method）拿到的判据必须成立，否则组头被塞进第一列；
 *     ② 组头单元格的纵向居中必须有显式的规则（容器撑满行高 + 一条居中口径）。
 *   两者都不会抛异常、不会让任何别的测试变红，只有截图里能看出来。所以这里
 *   把"能被断言的部分"全部钉住：
 *     · 判据本身是纯函数（src/groupspan.js），直接喂行就能测；
 *     · 样式与模板是**文本契约**（读 SFC / 读 styles.css），本仓库
 *       node:test 没有 DOM（见 nodesort.test.mjs / columnfit.test.mjs 的既有做法）；
 *     · 最要命的那条（类名撞车）也能查：列表的组头行就是 `<tr class="cp-group-row">`，
 *       全局样式里**不许**再有裸 `.cp-group-row` 规则，否则组头行会从 table-row
 *       变成 flex 容器、整行收缩。
 *
 * 【这里查不到的】真实浏览器里的像素结果（一行到底多宽、文字偏几像素）。那部分
 * 靠 .cache\shots 下的截图取证，不在自动化测试的范围内。
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

import { groupSpan } from '../src/groupspan.js'
import { DEFAULT_VISIBLE } from '../src/columns.js'

const src = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8')

const vue = src('../src/components/NodeTable.vue')
const css = src('../src/styles.css')
const dialog = src('../src/components/dialogs/NodeDialog.vue')

/** 组头行对象：与 store.js 的 tableRows 造出来的形状一致。 */
const groupRow = { id: 'g:kc', __group: true, group: { id: 'kc' }, children: [] }
const nodeRow = { id: 'n1', name: '香港', children: undefined }

// ---------------------------------------------------------------------------
// ① 横向合并
// ---------------------------------------------------------------------------
test('groupSpan：组头行横跨当前可见的全部列，其余格子不渲染', () => {
  for (const n of [1, 3, 8, 19]) {
    assert.deepEqual(groupSpan(groupRow, 0, n), [1, n], `可见 ${n} 列时组头第 0 格应跨 ${n} 列`)
    for (let i = 1; i < n; i++) {
      // [0,0] 是 el-table 的"这一格不渲染"（见 table-body/render-helper.mjs）
      assert.deepEqual(groupSpan(groupRow, i, n), [0, 0], `第 ${i} 格应当不渲染`)
    }
  }
})

test('groupSpan：节点行永远是 [1,1]（这次改动不许影响节点行）', () => {
  for (const i of [0, 1, 7]) {
    assert.deepEqual(groupSpan(nodeRow, i, 8), [1, 1])
  }
  // 脏输入也不许把节点行变成合并格
  assert.deepEqual(groupSpan({}, 0, 8), [1, 1])
  assert.deepEqual(groupSpan(null, 0, 8), [1, 1])
})

test('groupSpan：可见列数缺失时兜底成 1 列，组头不许整行消失', () => {
  // 返回 [1,0] 会让这一行一列都不渲染 —— 组头当场不见了
  assert.deepEqual(groupSpan(groupRow, 0, 0), [1, 1])
  assert.deepEqual(groupSpan(groupRow, 0, undefined), [1, 1])
})

test('NodeTable.vue：spanMethod 走 groupSpan，并把当前可见列数传进去', () => {
  const m = vue.match(/function spanMethod\([^)]*\)\s*\{[\s\S]*?\n\}/)
  assert.ok(m, 'NodeTable.vue 里找不到 spanMethod')
  assert.match(m[0], /groupSpan\(row, columnIndex, cols\.value\.length\)/,
    'spanMethod 必须用 groupSpan 并传 cols.value.length（用列目录总数会多跨不存在的格子）')
  assert.ok(!/row\.group(?!\.id)/.test(m[0]), '判据不许换成 row.group，那一份不是组头行的标记')
})

// ---------------------------------------------------------------------------
// ② 纵向居中
// ---------------------------------------------------------------------------
test('NodeTable.vue：组头单元格走统一居中口径（flex + 撑满行高）', () => {
  const m = vue.match(/\.cp-group-cell\s*\{[^}]*\}/)
  assert.ok(m, 'NodeTable.vue 里找不到 .cp-group-cell 规则')
  const rule = m[0]
  assert.match(rule, /display:\s*flex/, '组头要成为 flex 容器')
  assert.match(rule, /align-items:\s*center/, 'flex 容器必须有纵向居中')
  assert.match(rule, /height:\s*100%/, '容器必须撑满行高，否则 align-items 等于没做事')

  const cell = vue.match(
    /\.cp-table-wrap \.el-table__body tr\.cp-group-row td\.el-table__cell \.cell\s*\{[^}]*\}/,
  )
  assert.ok(cell, '找不到"只对组头行的 .cell 撑满行高"那条规则')
  assert.match(cell[0], /height:\s*100%/, '.cell 不撑满，行高比内容高时文字就贴下边框')

  // 【正则为什么允许跨行】组头那一段现在多了一个 data-row-key（悬停高亮按行身份
  // 判定用，见 rowidentity.js），属性会换行排；只认"同一行里 class 紧跟 v-if"
  // 会在无关的属性重排上误红。
  const tpl = vue.match(/<div\s+v-if="row\.__group"[\s\S]{0,240}?class="([^"]+)"/)
  assert.ok(tpl, '找不到组头单元格的模板')
  assert.ok(tpl[1].split(/\s+/).includes('cp-group-cell'),
    '组头单元格必须带上 cp-group-cell，否则上面那条居中规则不会生效')
})

test('NodeTable.vue：居中的两条规则都只作用在组头行上，节点行不受影响', () => {
  // 组头的 .cell 规则里必须同时有 tr.cp-group-row 与 td.el-table__cell 这两个限定
  const cell = vue.match(
    /\.cp-table-wrap \.el-table__body tr\.cp-group-row td\.el-table__cell \.cell\s*\{[^}]*\}/,
  )
  assert.ok(cell)
  const selectors = vue.match(/\.cp-table-wrap \.el-table__body[^{]*\{\s*height:\s*100%/g) || []
  for (const s of selectors) {
    assert.match(s, /tr\.cp-group-row/, `这条 height:100% 没有限定在组头行上：${s}`)
  }
  // 节点行的两条既有口径必须原样在（改动不许把它们顺手带走）
  assert.match(vue, /td\.cp-tag-cell \.cell\s*\{[\s\S]*?align-items:\s*center/,
    '节点行的「类型/传输协议」列居中口径不见了')
  assert.match(vue, /\.cp-name\b/, '节点行别名的 .cp-name 口径不见了')
})

// ---------------------------------------------------------------------------
// ③ 类名撞车（这次真正的根因）
// ---------------------------------------------------------------------------
test('styles.css：全局样式里不许再有裸 .cp-group-row 规则', () => {
  // 列表里的组头行就是 <tr class="cp-group-row">（见 NodeTable.vue 的 rowClass），
  // 一条全局 .cp-group-row { display:flex } 会把它从 table-row 变成 flex 容器：
  // <td colspan=N> 被收缩到内容宽度，组头不再横贯整行。
  //
  // 【为什么要先剥掉注释】这条改动的说明必须写在声明旁边（它得解释"为什么不能叫
  // cp-group-row"），而注释里那个词本身不该被当成规则。检查的是**选择器**。
  const stripped = css.replace(/\/\*[\s\S]*?\*\//g, '')
  const blocks = stripped.match(/(^|\})\s*([^{}]*\.cp-group-row[^{}]*)\{/g) || []
  assert.deepEqual(blocks, [],
    `styles.css 里出现了命中列表组头行的 .cp-group-row 规则：${blocks.join(' | ')}`)
  assert.ok(!stripped.includes('cp-group-row'),
    'styles.css 的注释之外还残留 cp-group-row —— 这条规则会命中列表的组头行')
})

test('NodeDialog.vue：分组选择那一行的类名已经与列表组头行分开', () => {
  assert.match(dialog, /<div class="cp-group-field">/,
    '对话框里的分组行必须用 cp-group-field（不能再用 cp-group-row）')
  // 【为什么要剥掉注释再查】这次改动的说明就写在模板注释里（它必须解释"为什么不能
  // 叫 cp-group-row"），直接搜整个文件会把那句说明本身当成残留 —— 检查的是**属性值**，
  // 不是一个字符串在文件里出现过。
  const markup = dialog.replace(/<!--[\s\S]*?-->/g, '')
  assert.ok(!markup.includes('cp-group-row'), '对话框的模板/脚本里不许再用 cp-group-row 当类名')
  const rule = css.match(/\.cp-group-field\s*\{[^}]*\}/)
  assert.ok(rule, 'styles.css 里找不到 .cp-group-field 规则（对话框那一行会失去排版）')
  assert.match(rule[0], /display:\s*flex/)
  assert.match(rule[0], /align-items:\s*center/)
})

test('列表组头行的判据与选择器口径一致（都是 __group / tr.cp-group-row）', () => {
  // 组头行的类名写在 rowClass 里，DOM 查询（拖拽命中、贴边按钮）也按它找；
  // 两处口径一旦漂开，"拖到组里"与"浮动按钮"会同时失灵。
  assert.match(vue, /if \(row\.__group\) return 'cp-group-row'/)
  assert.match(vue, /querySelectorAll\('tr\.cp-group-row'\)/)
  // 组头横跨的列数只由 cols（当前可见列）决定，与 DEFAULT_VISIBLE 无关地成立
  assert.ok(DEFAULT_VISIBLE.length > 0)
})
