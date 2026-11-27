/**
 * 浮层（右键菜单 / 就地展开的子菜单）的定位：**按渲染后的真实尺寸把菜单夹进视口**。
 *
 * 【为什么不能估算高度 —— 这是本文件存在的唯一理由】
 * 这里原先走的是"估高"：`menuH = 440`（早先是 396，菜单变长后被手动调过一次），
 * 用它和鼠标位置比出来决定向上弹还是被抬上去。这类常数**必然会过期**：
 * 菜单项随状态增减（单/多选、测试中、全局节点、订阅组头另有一套），
 * 每加一项就多 30px，而估高只在"有人刚好在贴底右键时截图发现"之后才被改一次。
 * 实测：真实菜单 543px、估高 440px，贴底右键时估出来的 top 让菜单多伸出 89px，
 * 于是最后三项（分享 / 清零今日统计 / 移除测试无效项）被窗口下边缘切掉。
 *
 * 所以这里改成"先量真实尺寸、再算位置"，并且：
 *   1. **夹在视口内**：left/top 都进 [edge, 视口 - 尺寸 - edge]；
 *   2. **装不下就让它自己滚**：返回 maxHeight + overflowY，而不再靠溢出/裁断。
 * 这样菜单再长也不会复发 —— 尺寸是量的，不是猜的。
 *
 * 【不在这里做什么】不碰 DOM：输入输出都是纯数，方便直接单测（见 tests/menuplace.test.mjs）。
 */

/** 菜单与视口边缘至少留这么多像素（右侧/底部同宽）。 */
export const MENU_EDGE_MARGIN = 8

/**
 * 视口取哪个高/宽。
 *
 * 用 `document.documentElement.clientHeight` 而不是 `window.innerHeight`：
 * 前者不含横向滚动条占掉的那十几像素，是"真正能画东西的区域"。
 * 本仓的表格在列很多时会出现横向滚动条，这个差别是实打实的。
 */
export function viewportSize(doc = document) {
  const el = doc?.documentElement
  return {
    width: Math.max(1, Math.round(el?.clientWidth || 0)),
    height: Math.max(1, Math.round(el?.clientHeight || 0)),
  }
}

/** 把 v 夹进 [lo, hi]；hi < lo 时取 lo（宁可贴左上角，也不要负数/越界）。 */
function clampBetween(v, lo, hi) {
  if (hi < lo) return lo
  return Math.min(Math.max(v, lo), hi)
}

/**
 * 量一个菜单元素的**渲染后**尺寸。
 *
 * 【为什么要单独一个函数】所有"估高"的根子都是拿不到真实尺寸。这里把
 * "怎么量"收敛到一处：以后换实现（例如改用 ResizeObserver 的 entry）只改这里。
 *
 * @param {Element|null} el
 * @returns {{width:number, height:number}}
 */
export function menuBounds(el) {
  const r = el?.getBoundingClientRect?.()
  if (!r) return { width: 0, height: 0 }
  // 用 offsetWidth/offsetHeight 而不是 rect：菜单是 fixed 定位，rect 会被
  // 祖先的 transform/zoom 影响，而我们要的是"它自己占多大"。
  return {
    width: Math.round(el.offsetWidth || r.width || 0),
    height: Math.round(el.offsetHeight || r.height || 0),
  }
}

/**
 * 内联展开的子菜单（「移到分组」）。
 *
 * 【T2.6 起它不再是"相对父项绝对定位"】子菜单与主菜单一起被 Teleport 到 body，
 * 两者都是 position:fixed 的独立浮层 —— 这样父菜单的 scroll / 裁剪 / 层叠上下文
 * 都不会再影响它。因此这里的输入是**父项在视口里的矩形**（itemRect），
 * 输出是子菜单自己的视口坐标。
 *
 * 三档：
 *   1. 优先贴在父项右侧（翻转横向 = 右侧放不下就放到左侧）；
 *   2. 纵向与父项顶部对齐，底部放不下就向上翻（底边贴父项底部）；
 *   3. 上下都放不下（父项在很矮的视口里）→ 钉在留白处 + 给 maxHeight 让它滚。
 *
 * 【为什么横向要"翻"而不是"夹"】子菜单与父项的相对关系是用户判断"这是哪一项的
 * 子菜单"的唯一线索。夹取会把子菜单挪到离父项很远的地方，翻到左侧则仍然紧贴。
 *
 * @returns {{left:number, top:number, maxHeight:number, scrollable:boolean,
 *            placement:'down'|'up'|'scroll', side:'right'|'left'|'clamped', flipped:boolean}}
 */
export function placeSubmenu({
  itemRect = null,
  width = 0,
  height = 0,
  viewportWidth,
  viewportHeight,
  margin = MENU_EDGE_MARGIN,
  gap = 2,
}) {
  const vw = Math.max(1, Math.round(viewportWidth || 0))
  const vh = Math.max(1, Math.round(viewportHeight || 0))
  const w = Math.max(0, Math.round(Number.isFinite(width) ? width : 0))
  const h = Math.max(0, Math.round(Number.isFinite(height) ? height : 0))
  const r = itemRect || { left: margin, right: margin, top: margin, bottom: margin }

  // ---- 横向：先右后左，两侧都放不下才夹 ----
  let left
  let side
  const rightRoom = vw - margin - r.right - gap
  if (w <= rightRoom) {
    left = Math.round(r.right) + gap
    side = 'right'
  } else if (w <= r.left - gap - margin) {
    left = Math.round(r.left) - gap - w
    side = 'left'
  } else {
    left = clampBetween(Math.round(r.left) - w + 4, margin, vw - w - margin)
    side = 'clamped'
  }

  // ---- 纵向：整屏都装不下就钉住 + 滚 ----
  if (h > vh - margin * 2) {
    return { left, top: margin, maxHeight: vh - margin * 2, scrollable: true, placement: 'scroll', side, flipped: false }
  }

  const top0 = Math.max(Math.round(r.top), margin)
  if (top0 + h <= vh - margin) {
    return { left, top: top0, maxHeight: h, scrollable: false, placement: 'down', side, flipped: false }
  }
  // 向上翻：底边贴父项底边（看起来像"从这一项往上长"）
  const upTop = Math.round(r.bottom) - h
  if (upTop >= margin) {
    return { left, top: upTop, maxHeight: h, scrollable: false, placement: 'up', side, flipped: true }
  }
  const top = clampBetween(top0, margin, vh - h - margin)
  return { left, top, maxHeight: h, scrollable: false, placement: 'clamped', side, flipped: false }
}

/**
 * 算出一个浮层的落点（T2.6 的"优先上翻，装不下才压矮"两段式）。
 *
 * 相比 T1 的"上滑刚好够用"，这里换了一条更符合直觉的规则：
 *
 *   ① 视口能完整装下菜单（`h <= vh - 2*margin`）：
 *      - 指针下方放得下 → 正常向下弹（`top = y`）；
 *      - 下方放不下、上方放得下 → **整体翻到指针上方**（`top = y - h`，菜单底边贴指针）。
 *        点击屏幕下半区时整份菜单往上长，第一项就在指针上方，视线不用往上找；
 *      - 上下单侧都略超（指针在中间附近）→ 夹在 `[margin, vh - margin - h]`，
 *        保证 100% 完整露出 —— 宁可离指针远一点，也绝不截断。
 *   ② 整屏都装不下（矮窗口 / 高 DPI）：`top = margin`、`maxHeight = vh - 2*margin`、可滚。
 *
 * 【为什么从"滑"改成"翻"】"滑"在贴底右键时会把菜单顶上去一大截，指针落在菜单
 * 中间偏下的位置，用户既看不出菜单是从哪一项开始，也容易误点到相邻项。
 * "翻"让菜单底边贴住指针，第一项与指针的相对关系保持稳定。
 *
 * @param {object} o
 * @param {number} o.x 指针的 clientX
 * @param {number} o.y 指针的 clientY
 * @param {number} o.width  菜单**渲染后**的宽
 * @param {number} o.height 菜单**渲染后**的高（自然高度，不是被压过的那份）
 * @param {number} [o.margin] 与视口边缘的留白
 * @param {number} [o.anchorTop] 可选：菜单顶边相对指针再往上抬这么多
 * @returns {{left:number, top:number, maxHeight:number, scrollable:boolean,
 *            placement:'down'|'up'|'clamped'|'scroll', hPlacement:'right'|'left'|'clamped',
 *            shifted:boolean, flippedUp:boolean, naturalHeight:number}}
 */
export function placeMenu({
  x,
  y,
  width,
  height,
  viewportWidth,
  viewportHeight,
  margin = MENU_EDGE_MARGIN,
  anchorTop = 0,
}) {
  const vw = Math.max(1, Math.round(viewportWidth || 0))
  const vh = Math.max(1, Math.round(viewportHeight || 0))
  const w = Math.max(0, Math.round(width || 0))
  // 高度不能是负数；NaN（还没量到）按 0 处理 —— 结果是"贴在指针下方"，
  // 下一帧量到真实值后会被重新算，不会留下越界的中间态。
  const h = Math.max(0, Math.round(Number.isFinite(height) ? height : 0))

  // ---- 横向：右展不够则左翻，两侧都不够则夹进视口 ----
  let left
  let hPlacement
  if (w > vw - margin * 2) {
    // 比视口还宽：交给自身的 max-width，位置钉在左侧留白（绝不出现负坐标）
    left = margin
    hPlacement = 'clamped'
  } else if (x + w <= vw - margin) {
    left = Math.max(Math.round(x), margin)
    hPlacement = 'right'
  } else if (x - w >= margin) {
    left = Math.round(x) - w
    hPlacement = 'left'
  } else {
    left = clampBetween(x, margin, vw - w - margin)
    hPlacement = 'clamped'
  }

  // ---- 纵向：两段式 ----
  const fits = h <= vh - margin * 2
  if (!fits) {
    // 整屏装不下：钉在顶部留白处，给它一个高度上限去滚
    return {
      left,
      top: margin,
      maxHeight: vh - margin * 2,
      scrollable: true,
      placement: 'scroll',
      hPlacement,
      shifted: true,
      flippedUp: false,
      naturalHeight: h,
    }
  }

  const wantDown = Math.max(Math.round(y - anchorTop), margin)
  if (wantDown + h <= vh - margin) {
    return { left, top: wantDown, maxHeight: h, scrollable: false, placement: 'down', hPlacement, shifted: false, flippedUp: false, naturalHeight: h }
  }

  const upTop = Math.round(y - anchorTop) - h
  if (upTop >= margin) {
    return { left, top: upTop, maxHeight: h, scrollable: false, placement: 'up', hPlacement, shifted: true, flippedUp: true, naturalHeight: h }
  }

  const top = clampBetween(wantDown, margin, vh - h - margin)
  return { left, top, maxHeight: h, scrollable: false, placement: 'clamped', hPlacement, shifted: true, flippedUp: false, naturalHeight: h }
}

/**
 * 菜单里"还有没滚到的内容"判定（滚动提示条用它）。
 *
 * 上下各留 1px 容差：浏览器里 scrollTop / clientHeight / scrollHeight 都是取整值，
 * 差 1px 很常见；不留容差会让提示条在滚到底时闪一下才消失。
 *
 * @returns {{canUp:boolean, canDown:boolean, scrollable:boolean}}
 */
export function scrollHints({ scrollTop = 0, clientHeight = 0, scrollHeight = 0, tolerance = 1 } = {}) {
  const top = Math.max(0, Math.round(scrollTop || 0))
  const ch = Math.max(0, Math.round(clientHeight || 0))
  const sh = Math.max(0, Math.round(scrollHeight || 0))
  const overflow = sh - ch
  if (overflow <= tolerance) return { canUp: false, canDown: false, scrollable: false }
  return {
    canUp: top > tolerance,
    canDown: top + ch < sh - tolerance,
    scrollable: true,
  }
}
