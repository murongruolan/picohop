/**
 * 「别名」列垂直居中的回归测试。
 *
 * 【为什么需要一个新文件】这次坏掉的事情**不会抛异常、也不会让别的测试变红**：
 *   别名单元格里有**两个层级不同**的孩子 —— 抓手 `⠿`（`.cp-grip`，行内级）与名字盒
 *   `.cp-name`（`display:flex`，**块级**）。行内级盒子后面跟块级盒子时，浏览器会在它俩
 *   之间插一个匿名块，两者不可能排在同一行；于是整格变成两行，名字被挤到第二行。
 *   真机实测（1180×740，真实 WebView2 + 清理过的隔离配置）：
 *     · 行被撑到 37.38px（CSS 里写的是 `td { height: 34px }`）；
 *     · 名字行盒心比行心低 8.5px、**墨迹**心低 10.3~10.8px，下面只剩 0px 留白；
 *     · 同一行其它列都正常（类型 -0.5px、延迟 -0.6px）—— 所以看起来"只有别名列贴着下边框"。
 *
 * 【本文件能钉住什么、钉不住什么】
 *   能钉住的是**结构前提**：这一格的 `.cell` 必须是 flex 容器、这条规则只能落在别名列上、
 *   抓手必须钉住不收缩、`.cp-name` 不许改成行内级（那是实测更差的另一种写法）。
 *   钉不住的是"最终像素偏移"——本仓库的 node:test 没有 DOM（见 nodesort.test.mjs /
 *   columnfit.test.mjs 的既有做法），像素那部分靠 .cache/probe 下的真机量测取证。
 *
 * 【每一条怎么才会变红】见文件末尾注释：逐条删掉对应的源码即可复现。
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

const src = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8')

const vue = src('../src/components/NodeTable.vue')
const css = src('../src/styles.css')
const cell = src('../src/components/NodeCell.vue')

/** 去掉注释：说明文字里会提到这些选择器名，检查的是**规则**本身。 */
const strip = (s) => s.replace(/\/\*[\s\S]*?\*\//g, '')

// ---------------------------------------------------------------------------
// ① 类名必须真的被打到别名列上
// ---------------------------------------------------------------------------
test('cellClass：「别名」列拿到 cp-name-cell，其它列不受影响', () => {
  const fn = vue.match(/function cellClass\(\{ row, column \}\)\s*\{[\s\S]*?\n\}/)
  assert.ok(fn, 'NodeTable.vue 里找不到 cellClass')
  const body = fn[0]
  // 【为什么要查这一句】少了它，下面那条 flex 规则就永远不会命中任何单元格 ——
  // 而页面照旧渲染、照旧"看着歪"，没有任何报错。
  assert.match(body, /prop === 'name'[\s\S]{0,40}cp-name-cell/,
    "cellClass 必须给 prop === 'name' 返回 cp-name-cell")
  // 组头行不许带上它（组头是横跨整行的合并格，走自己那套口径）
  assert.match(body, /if \(row\.__group\) return ''/)
  // 「类型/传输协议」那两列的既有口径不许被顺手改掉
  assert.match(body, /prop === 'protocol' \|\| prop === 'transport'[\s\S]{0,40}cp-tag-cell/)
})

// ---------------------------------------------------------------------------
// ② 别名格的 .cell 必须是 flex 容器
// ---------------------------------------------------------------------------
test('别名列的 .cell 是 flex 容器并居中（本次修复的全部内容）', () => {
  const rule = vue.match(/\.cp-table-wrap \.el-table__body td\.cp-name-cell \.cell\s*\{[^}]*\}/)
  assert.ok(rule, 'NodeTable.vue 里找不到 td.cp-name-cell .cell 规则')
  assert.match(rule[0], /display:\s*flex/, '别名格的内容必须变成 flex 容器')
  assert.match(rule[0], /align-items:\s*center/, 'flex 容器必须有纵向居中')
})

// ---------------------------------------------------------------------------
// ③ 这条口径必须限定在别名列上，不许扩散到全表
// ---------------------------------------------------------------------------
test('给 .cell 加 flex 的规则必须逐列限定（不许整表一起改）', () => {
  const stripped = strip(vue)
  const rules = [...stripped.matchAll(/([^{}]+)\{([^}]*)\}/g)]
  const flexOnCell = rules.filter(([, sel, body]) => /\.cell\b/.test(sel) && /\bdisplay:\s*flex\b/.test(body))
  assert.ok(flexOnCell.length >= 2, `期望至少有类型列与别名列两条，实际 ${flexOnCell.length} 条`)
  for (const [, sel] of flexOnCell) {
    assert.match(sel.trim(), /td\.cp-(name|tag)-cell/,
      `给 .cell 加 flex 的规则必须写到具体列上，否则会改到全表每一格：${sel.trim()}`)
  }
})

// ---------------------------------------------------------------------------
// ④ 抓手必须钉住不收缩
// ---------------------------------------------------------------------------
test('别名格里的抓手钉住不收缩（否则 14px 命中区会被 flex 压窄）', () => {
  const rule = vue.match(/\.cp-table-wrap \.el-table__body td\.cp-name-cell \.cp-grip\s*\{[^}]*\}/)
  assert.ok(rule, '找不到 td.cp-name-cell .cp-grip 规则')
  // 实测：不钉住时它被压到 9.8~10.5px（原本 14px），抓手的命中区跟着变小。
  assert.match(rule[0], /flex:\s*0\s+0\s+auto/)
  // 抓手自己那套"常驻占位、只过渡透明度"的写法不许被改成 display:none / width:0
  // （那会让别名文字在悬停时左右跳一下 —— 见 NodeCell.vue 的说明）。
  const grip = cell.match(/\.cp-grip\s*\{[^}]*\}/)
  assert.ok(grip, 'NodeCell.vue 里找不到 .cp-grip 规则')
  assert.ok(!/display:\s*none/.test(grip[0]), '抓手不许改成 display:none（悬停时别名会左右跳）')
  assert.match(grip[0], /width:\s*14px/, '抓手的占位宽度必须保持 14px')
})

// ---------------------------------------------------------------------------
// ⑤ 名字盒不许改成行内级（那是实测更差的写法）
// ---------------------------------------------------------------------------
test('名字盒 .cp-name 保持块级 flex（改成 inline-flex 实测更糟）', () => {
  const rule = css.match(/\.cp-name\s*\{[^}]*\}/)
  assert.ok(rule, 'styles.css 里找不到 .cp-name 规则')
  assert.match(rule[0], /display:\s*flex/,
    '别名盒必须保持 display: flex')
  // 实测：把它改成 inline-flex 之后，抓手与名字盒按**基线**对齐，行高反而涨到
  // 38.78px，名字仍然比行心低 9.2px（即"两个行内级盒子"并不能修好这件事）。
  assert.ok(!/display:\s*inline-flex/.test(rule[0]),
    '.cp-name 不许改成 inline-flex：实测行高 38.78px、仍偏低 9.2px')
})

// ---------------------------------------------------------------------------
// ⑥ 抓手必须还渲染在「别名」那一支模板里，且排在名字盒之前
// ---------------------------------------------------------------------------
test('抓手渲染在 col === name 那一支里，且排在名字盒之前', () => {
  const tpl = cell.slice(cell.indexOf('<template>'))
  const nameBranch = tpl.indexOf(`v-else-if="col === 'name'"`)
  const nextBranch = tpl.indexOf(`v-else-if="col === 'listenPort'"`)
  const grip = tpl.indexOf('class="cp-grip"')
  const name = tpl.indexOf('class="cp-name"')
  assert.ok(nameBranch >= 0 && nextBranch > nameBranch, 'NodeCell.vue 的模板分支结构变了，本用例需要跟着更新')
  assert.ok(grip >= 0 && name >= 0, '模板里找不到抓手或名字盒')
  // 【为什么要查】抓手与别名盒都由「别名」这一支渲染；两者一旦分到不同的列，
  // 上面那条"同一格里的两个 flex 项"就不成立了，居中口径随之失效。
  assert.ok(grip > nameBranch && grip < nextBranch, '抓手必须渲染在「别名」那一支模板里')
  assert.ok(grip < name, '抓手必须排在名字盒之前（flex 行里它才在左边）')
})

/**
 * 【怎么让它变红】（每条都在本次改动里实跑过一次，确认不是"永远绿"的装饰性断言）
 *   ① 删掉 `if (prop === 'name') return 'cp-name-cell'`     → ①②③ 一起红
 *   ② 删掉 `.cp-table-wrap .el-table__body td.cp-name-cell .cell` 整条规则 → ②③ 红
 *   ③ 把该规则的选择器改成裸 `.cp-table-wrap .el-table__body .cell` → ③ 红
 *   ④ 删掉 `td.cp-name-cell .cp-grip { flex: 0 0 auto }`      → ④ 红
 *   ⑤ 把 styles.css 的 `.cp-name` 改成 `display: inline-flex`  → ⑤ 红
 *   ⑥ 把模板里 `v-else-if="col === 'name'"` 改成别的列        → ⑥ 红
 */
