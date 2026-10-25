/**
 * columndrag.js 的验证脚本（node --test）。
 *
 * 【为什么这些用例值得单独写】"这次指针移动算不算开始拖"是这套交互里唯一一处
 * 「错一下就把用户排好的列顺序改乱」的判定，而它恰好是纯函数 —— 不测它就没法
 * 在没有 DOM 的测试设施里验证任何东西。
 *
 * 【为什么边界要卡在 3 和 4】把容差从 6px 收到 3px 是这次改动的核心：
 *   3px 就开始拖（等号算越过，不能有隐式的时间等待）；
 *   4px 当然更算 —— 用它来钉住"门槛没有被改大到需要等时间"。
 * 【为什么必须测"反向移动"】最容易写错的一版是 `to - from >= tol`（忘了取绝对值），
 * 那样往左拖永远不触发、往右拖才触发，手感是"只有一半方向能拖"。
 * 【为什么必须测"只按不动"】位移为 0 是纯点击的形态，它绝不能开始拖 ——
 * 一旦这里错了，用户点一下表头顺序就变了。
 *
 * 【没有验到的】这里没有真实的指针设备、没有浏览器事件时序：判定函数的边界值，
 * 以及组件是否**照它**用了这些函数、CSS 类名是否配齐（下面用文本契约钉住模板与样式），
 * 都不等于"真机上按住拖一拖的手感"。真机拖拽本仓库的测试设施跑不了。
 *
 * 跑法：cd desktop/frontend && npm test
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import {
  COL_DRAG_TOLERANCE_PX,
  beyondTolerance,
  isColumnDragStart,
} from '../src/columndrag.js'

const src = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8')
const at = (x, y) => ({ x, y })

// ---------------------------------------------------------------------------
// 一、常量：3px 这个值本身是被使用者反馈定下来的，不能被悄悄改大
// ---------------------------------------------------------------------------

test('容差是 3px（收到 3 是为了"按了就能动"，改大就等于把延迟加回来）', () => {
  assert.equal(COL_DRAG_TOLERANCE_PX, 3)
})

// ---------------------------------------------------------------------------
// 二、beyondTolerance：一维比较，含边界
// ---------------------------------------------------------------------------

test('beyondTolerance：正好等于容差就算越过（等号是"开始拖"，不是"还差一点"）', () => {
  assert.equal(beyondTolerance(100, 103), true, '正好 3px 必须开始拖')
  assert.equal(beyondTolerance(100, 97), true, '反方向正好 3px 同样开始拖')
})

test('beyondTolerance：差 1px 不算越过（不能把指针抖动当拖动）', () => {
  assert.equal(beyondTolerance(100, 102), false)
  assert.equal(beyondTolerance(100, 98), false)
  assert.equal(beyondTolerance(100, 100), false, '完全没动')
})

// ---------------------------------------------------------------------------
// 三、isColumnDragStart：这次移动算不算开始拖
// ---------------------------------------------------------------------------

test('纯点击：按下又松开、指针一点没动 —— 永远不开始拖', () => {
  // 点击的中间过程可能来好几条 pointermove（有些设备按下就报一条），
  // 坐标都是一样的：一条都不能让它变成拖动。
  for (let i = 0; i < 5; i++) {
    assert.equal(isColumnDragStart(at(400, 300), at(400, 300)), false, `第 ${i} 条`)
  }
})

test('抖动在容差内不算拖动（2px 之内随便抖）', () => {
  assert.equal(isColumnDragStart(at(400, 300), at(402, 300)), false)
  assert.equal(isColumnDragStart(at(400, 300), at(400, 302)), false)
  assert.equal(isColumnDragStart(at(400, 300), at(402, 302)), false, '斜着抖也不行')
})

test('容差边界：正好 3px 开始拖、4px 更算开始拖、2px 不算', () => {
  const start = at(400, 300)
  assert.equal(isColumnDragStart(start, at(403, 300)), true, '正方向正好 3px')
  assert.equal(isColumnDragStart(start, at(404, 300)), true, '正方向 4px')
  assert.equal(isColumnDragStart(start, at(397, 300)), true, '反方向正好 3px')
  assert.equal(isColumnDragStart(start, at(396, 300)), true, '反方向 4px')
  assert.equal(isColumnDragStart(start, at(402, 300)), false, '正方向 2px')
  assert.equal(isColumnDragStart(start, at(398, 300)), false, '反方向 2px')
})

test('反向移动与正向完全对称（忘了取绝对值就会只有一半方向能拖）', () => {
  const start = at(400, 300)
  for (const d of [0, 1, 2, 3, 4, 12, 60]) {
    assert.equal(
      isColumnDragStart(start, at(400 + d, 300)),
      isColumnDragStart(start, at(400 - d, 300)),
      `位移 ${d}px 时两个方向判定不一致`,
    )
  }
  // 上下同理：竖向划过表头也不该被当成拖动（容差内）
  assert.equal(isColumnDragStart(start, at(400, 302)), false)
  assert.equal(isColumnDragStart(start, at(400, 303)), true)
})

test('任一轴越过就算越过（逐轴判定，不是直线距离）', () => {
  assert.equal(isColumnDragStart(at(0, 0), at(3, 0)), true, '只有横轴够')
  assert.equal(isColumnDragStart(at(0, 0), at(0, 3)), true, '只有纵轴够')
  // 逐轴判定的一个刻意后果：斜着各走 2px（直线 2.83px）**不**算开始拖。
  assert.equal(isColumnDragStart(at(0, 0), at(2, 2)), false)
})

test('缺参数不抛（调用方可能先拿到 undefined）', () => {
  assert.equal(isColumnDragStart(undefined, at(0, 0)), false)
  assert.equal(isColumnDragStart(at(0, 0), null), false)
  assert.equal(isColumnDragStart(null, null), false)
})

// ---------------------------------------------------------------------------
// 四、契约：组件真的用了这几个函数，且三个状态的类名/光标都配齐了
// ---------------------------------------------------------------------------

test('NodeTable.vue：拖拽判定走纯函数，且已经没有长按定时器', () => {
  const vue = src('../src/components/NodeTable.vue')

  assert.match(
    vue,
    /import\s*\{[^}]*isColumnDragStart[^}]*\}\s*from\s*'\.\.\/columndrag'/,
    '组件没有用可测的纯函数做判定',
  )
  assert.match(vue, /isColumnDragStart\(/, '判定函数没有被真的调用')

  // 时间门槛必须彻底消失：一旦有人把 setTimeout 加回来，"按了就能动"就没了。
  assert.doesNotMatch(vue, /LONG_PRESS_MS/, '长按阈值又回来了')
  assert.doesNotMatch(
    vue,
    /colDrag\.timer/,
    'colDrag 里不该再有长按定时器（判定只看位移）',
  )

  // 三态类名：按下 → cp-col-pressing；拖动 → cp-col-dragging + body 上的
  // cp-col-reordering。缺任何一个，光标/高亮就有一态回落到"和悬浮没差别"。
  assert.match(vue, /classList\.add\('cp-col-pressing'\)/, '按下态没有加类')
  assert.match(vue, /classList\.remove\('cp-col-pressing'\)/, '按下态没有摘干净')
  assert.match(vue, /classList\.add\('cp-col-dragging'\)/)
  assert.match(vue, /classList\.add\('cp-col-reordering'\)/)

  // 纯点击不能改顺序：算落点这一支必须仍然只在 active 时走。
  assert.match(
    vue,
    /if \(colDrag\.active\) \{\s*const at = insertionAt\(colDrag\.x\)/,
    '落点计算的状态条件被动过 —— 纯点击可能被算成一次换序',
  )
})

test('样式：三态光标齐备，且拖动中的整窗光标带 !important', () => {
  const css = src('../src/styles.css')

  // 悬浮态：可拖列头 grab。
  assert.match(
    css,
    /th\[class\*='cp-col-'\]\s*\{\s*cursor:\s*grab;/,
    '悬浮态（grab）没了',
  )
  // 按下态：抓着的手。
  const pressing = css.match(/th\.cp-col-pressing\s*\{([^}]*)\}/)
  assert.ok(pressing, 'styles.css 里找不到 th.cp-col-pressing 规则')
  assert.match(pressing[1], /cursor:\s*grabbing/, '按下态没有换成攥住的手')
  // 拖动态：整窗攥住手，且必须 !important（Element Plus 往 body 写 inline 光标）。
  const reordering = css.match(/body\.cp-col-reordering\s*\{([^}]*)\}/)
  assert.ok(reordering, 'styles.css 里找不到 body.cp-col-reordering 规则')
  assert.match(
    reordering[1],
    /cursor:\s*grabbing\s*!important/,
    '拖动中的整窗光标必须 !important，否则会被 Element Plus 的 inline col-resize 盖掉',
  )
  assert.doesNotMatch(
    reordering[1],
    /cursor:\s*col-resize/,
    '整窗光标不该被列宽光标取代',
  )

  // 固定三列仍然不可拖：它们的 default 光标必须还在。
  assert.match(
    css,
    /th\.cp-col-protocol,\s*\.cp-table-wrap \.el-table__header th\.cp-col-name,\s*\.cp-table-wrap \.el-table__header th\.cp-col-listenPort\s*\{\s*cursor:\s*default;/,
    '固定三列的 default 光标没了（它们不该看起来能拖）',
  )
})

test('样式：被拖列的高亮比"只有半透明"更明显，且不动尺寸', () => {
  const css = src('../src/components/NodeTable.vue')
  const rule = css.match(/th\.cp-col-dragging\s*\{([^}]*)\}/)
  assert.ok(rule, 'NodeTable.vue 里找不到 th.cp-col-dragging 规则')

  assert.match(rule[1], /opacity:\s*0?\.45/, '半透明被去掉了')
  assert.match(rule[1], /background:\s*var\(--cp-brand-soft\)/, '没有背景色叠加')
  assert.match(rule[1], /border-left:\s*1px solid var\(--cp-brand\)/, '没有描边')
  assert.match(rule[1], /box-shadow:/, '没有阴影')

  // 尺寸属性必须一个都没有：表头盒子一变形，右边缘 10px 列宽热区和插入竖线
  // 的坐标就全错了（竖线是按 getBoundingClientRect 画的）。
  assert.doesNotMatch(
    rule[1],
    /(^|;)\s*(width|min-width|max-width|height|padding|margin|transform|position)\s*:/,
    `被拖列的高亮不许改尺寸/定位：${rule[1]}`,
  )
})

test('样式：按下那一刻就有外观反馈（不只换光标）', () => {
  const vue = src('../src/components/NodeTable.vue')
  const rule = vue.match(/th\.cp-col-pressing\s*\{([^}]*)\}/)
  assert.ok(rule, 'NodeTable.vue 里找不到 th.cp-col-pressing 的外观规则')
  // 底色和光标是两件独立的事：少了底色，"已捏住"就只剩一个常常被热区抢走的光标。
  assert.match(rule[1], /background:\s*var\(--cp-brand-soft\)/, '按下态没有底色变化')
  assert.doesNotMatch(
    rule[1],
    /(^|;)\s*(width|min-width|max-width|height|padding|margin|transform|position)\s*:/,
    `按下态也不许改尺寸/定位：${rule[1]}`,
  )
})
