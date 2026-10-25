/**
 * 【一次性核验脚本，不是单测】按 CSS 自己的层叠规则算一遍"未排序 / 升序 / 降序"
 * 三种表头里 .caret-wrapper 的最终 display 值。
 *
 * 为什么要它：本仓库的测试设施没有 DOM，而这次改动的要害正是"CSS 选择器到底命中不命中"。
 * 这里用一个最小的选择器匹配器，**直接读 dist 里构建出来的那份 CSS**（不是源码），
 * 把 EP 自己的规则和我们加的规则按 (特异性, 出现顺序) 排序后取胜者 ——
 * 于是"未排序时被我方 display:none 盖住、排序时被我方 display:inline-flex 放回"
 * 这件事就有了可复现的证据，而不是"我觉得应该行"。
 *
 * 匹配器的能力边界（够用即止，不是浏览器）：元素/类/`:is()`/后代组合器、
 * `:focus-visible` 这类状态伪类按"未激活"处理（并单独列出，不参与取胜）。
 *
 * 跑法：node tests/probe/sortcaret_css.mjs
 */
import { existsSync, readFileSync, readdirSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, join } from 'node:path'

const here = dirname(fileURLToPath(import.meta.url))
const assets = join(here, '..', '..', 'dist', 'assets')
if (!existsSync(assets)) {
  console.log(`找不到构建产物目录 ${assets}：先跑 npm run build，再跑本脚本。`)
  process.exit(2)
}
const cssFile = readdirSync(assets).find((f) => f.endsWith('.css'))
if (!cssFile) {
  console.log(`${assets} 里没有 .css：先跑 npm run build，再跑本脚本。`)
  process.exit(2)
}
const css = readFileSync(join(assets, cssFile), 'utf8')

function rules(text) {
  const out = []
  const re = /([^{}]+)\{([^{}]*)\}/g
  let m
  let order = 0
  while ((m = re.exec(text))) {
    const sel = m[1].trim()
    if (sel.startsWith('@')) continue
    out.push({ sel, body: m[2], order: order++ })
  }
  return out
}

/**
 * `th:is(.a,.b) .c` -> ['th:is(.a,.b)', '.c']。
 *
 * 【为什么不能把 :is() 折成其中一支】一折就等于替匹配器做了选择：
 * 折成 `.ascending` 之后，降序的表头（类名是 .descending）就永远命不中 ——
 * 这正是本脚本第一版算错的原因。:is() 交给 matchCompound 按"任意一支命中"处理，
 * 特异性另由 specificity() 按"特异性最高的那一支"算。
 */
function parseComplex(sel) {
  return sel.replace(/\)\s+/g, ') ').trim().split(/\s+/)
}

/** 只按顶层的逗号切分选择器列表（`:is(a,b)` 里的逗号在括号内，不算）。 */
function splitTopLevel(sel) {
  const out = []
  let depth = 0
  let cur = ''
  for (const ch of sel) {
    if (ch === '(') depth++
    if (ch === ')') depth--
    if (ch === ',' && depth === 0) {
      out.push(cur)
      cur = ''
      continue
    }
    cur += ch
  }
  out.push(cur)
  return out
}

/** 单个复合选择器能否命中一个元素。state 里放"已激活的状态伪类"。 */
function matchCompound(part, node, state = new Set()) {
  const isMatch = part.match(/:is\(([^)]*)\)/)
  // `:is(...)` 要**整段**挖掉再去找别的伪类：它的内容是"任意一支命中即可"，
  // 不挖掉的话会把里面的 .ascending / .descending 当成"两个都必须有"（这是踩过的坑）。
  const cleaned = part.replace(/:is\([^)]*\)/g, '')
  const tag = cleaned.replace(/#[\w-]+|\.[\w-]+|\[[^\]]+\]|::?[\w-]+/g, '').trim()
  if (tag && tag !== node.tag) return false
  for (const cls of cleaned.match(/\.[\w-]+/g) || []) {
    if (!node.classes.includes(cls.slice(1))) return false
  }
  for (const id of cleaned.match(/#[\w-]+/g) || []) {
    if (node.id !== id.slice(1)) return false
  }
  for (const pseudo of cleaned.match(/:(?!:)[\w-]+/g) || []) {
    if (!state.has(pseudo.slice(1))) return false
  }
  if (isMatch) {
    const options = isMatch[1].split(',').map((s) => s.trim())
    if (!options.some((o) => matchCompound(o, node, state))) return false
  }
  return true
}

/** 后代组合器匹配：parts 里最后一段命中 subject，前面的段按顺序落在祖先链上。 */
function matchesComplex(sel, ancestors, subject, state = new Set()) {
  const parts = parseComplex(sel)
  if (!matchCompound(parts[parts.length - 1], subject, state)) return false
  let i = parts.length - 2
  for (let a = ancestors.length - 1; a >= 0 && i >= 0; a--) {
    if (matchCompound(parts[i], ancestors[a], state)) i--
  }
  return i < 0
}

function specificity(parts) {
  let a = 0
  let b = 0
  let c = 0
  for (const p of parts) {
    // :is() 的特异性取"其中特异性最高的那一支"（规范如此），不是"第一个/最短的"。
    // 这一条踩过：把 :is(.ascending,.descending) 写成第一支，降序表头就会算错特异性。
    const inner = p.match(/:is\(([^)]*)\)/)
    const variants = inner
      ? inner[1].split(',').map((s) => p.replace(/:is\([^)]*\)/g, s.trim()))
      : [p]
    let best = [0, 0, 0]
    for (const probe of variants) {
      const s = [0, 0, 0]
      s[0] = (probe.match(/#[\w-]+/g) || []).length
      s[1] =
        (probe.match(/\.[\w-]+/g) || []).length +
        (probe.match(/\[[^\]]+\]/g) || []).length +
        (probe.match(/:(?!:)[\w-]+/g) || []).length
      const tag = probe.replace(/#[\w-]+|\.[\w-]+|\[[^\]]+\]|::?[\w-]+/g, '').trim()
      s[2] = tag && /^[a-z]/i.test(tag) ? 1 : 0
      if (s[0] > best[0] || (s[0] === best[0] && (s[1] > best[1] || (s[1] === best[1] && s[2] > best[2])))) {
        best = s
      }
    }
    a += best[0]
    b += best[1]
    c += best[2]
  }
  return [a, b, c]
}

const cmp = (x, y) => {
  for (let i = 0; i < 3; i++) if (x.spec[i] !== y.spec[i]) return x.spec[i] - y.spec[i]
  return x.order - y.order
}

const all = rules(css).filter((r) => r.sel.includes('caret-wrapper'))
console.log(`构建产物：${cssFile}；含 caret-wrapper 的规则 ${all.length} 条\n`)

const el = (tag, ...classes) => ({ tag, classes, id: '' })

/** EP 的列头结构：th 的类名 = column.id / column.order / align / ... / is-leaf / is-sortable / el-table__cell。 */
function headerChain(order) {
  const th = el('th', 'el-table__column_1', 'left', 'is-leaf', 'is-sortable', 'el-table__cell')
  if (order) th.classes.push(order)
  return {
    subject: el('button', 'caret-wrapper'),
    ancestors: [
      el('div', 'cp-table-wrap'),
      el('div', 'el-table', 'el-table--border'),
      el('div', 'el-table__header-wrapper'),
      el('table', 'el-table__header'),
      el('thead'),
      el('tr'),
      th,
    ],
  }
}

function decide(order) {
  const { subject, ancestors } = headerChain(order)
  const hits = []
  for (const r of all) {
    // 【不要把 :is(...) 归约成一支】匹配器已经能对 :is() 的每一支求值，
    // 归约反而会把".ascending"这一支钉死，降序表头就永远命不中。
    // 按逗号切分组选择器也不受影响：:is(...) 里的逗号在括号内，这里只切顶层。
    for (const s of splitTopLevel(r.sel)) {
      const sel = s.trim()
      const state = new Set() // 没有悬浮/聚焦：这次只关心静止态
      if (!matchesComplex(sel, ancestors, subject, state)) continue
      const decl = r.body.match(/display\s*:\s*([\w-]+)/)
      hits.push({
        sel,
        display: decl ? decl[1] : '(未声明 display)',
        spec: specificity(parseComplex(sel)),
        order: r.order,
      })
    }
  }
  hits.sort(cmp)
  return { hits, winner: hits[hits.length - 1] }
}

let bad = 0
const expect = {
  '未排序（th 上没有 order 类）': ['none', 'display:none'],
  '升序（th.ascending）': ['inline-flex', 'display:inline-flex'],
  '降序（th.descending）': ['inline-flex', 'display:inline-flex'],
}
for (const [name, order] of [
  ['未排序（th 上没有 order 类）', null],
  ['升序（th.ascending）', 'ascending'],
  ['降序（th.descending）', 'descending'],
]) {
  const { hits, winner } = decide(order)
  console.log(`【${name}】`)
  for (const h of hits) console.log(`   ${h.display.padEnd(18)} spec=${h.spec.join(',')}  ${h.sel}`)
  const ok = expect[name][0] === winner.display
  console.log(
    `   => 取胜规则：${winner.sel}  →  display: ${winner.display}   ${ok ? '✔ 符合预期' : '✘ 不符合预期'}（期望 ${expect[name][1]}）\n`,
  )
  if (!ok) bad++
}
process.exitCode = bad ? 1 : 0
