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
 * 内联展开的子菜单（「移到分组」）：它相对父菜单项绝对定位，横向由 CSS 保证不越界，
 * 唯一会越界的是**纵向**。
 *
 * 【为什么要单独一条】子菜单原本写死 `top:-6px; max-height:60vh`：父菜单自己贴着
 * 视口底边时，它照样按 60vh 撑开，下半截伸到窗口外面（滚不到也点不到）。
 * 这里把"相对父项的 top"夹进视口，并给出**在该位置真正可用**的高度上限。
 *
 * @param {object} o
 * @param {number} o.itemTop   父菜单项在视口里的 top（clientY 坐标系）
 * @param {number} [o.itemLeft] 父菜单项**相对包含块**的 left（见下面第 4 步的说明）
 * @param {number} [o.width] 子菜单渲染后的宽
 * @param {number} o.height 子菜单渲染后的高
 * @param {number} o.viewportHeight
 * @param {number} [o.wantTop] 期望的相对偏移（负值 = 略微高出父项上沿）
 * @param {number} [o.margin]
 * @returns {{top:number, maxHeight:number, scrollable:boolean, left:number|null}}
 */
export function placeSubmenu({
  itemTop,
  height,
  viewportHeight,
  wantTop = -6,
  margin = MENU_EDGE_MARGIN,
  itemLeft = null,
  width = 0,
}) {
  const vh = Math.max(1, Math.round(viewportHeight || 0))
  const h = Math.max(0, Math.round(Number.isFinite(height) ? height : 0))
  const iTop = Math.round(itemTop || 0)

  // 1) 相对父项的偏移：至少露出留白（不能被窗口上边缘切掉）。
  let top = Math.max(wantTop, margin - iTop)
  // 2) 底部装不下：贴着下沿留白放，此时它变得可滚（父菜单项在列表最底下就是这种）。
  let scrollable = false
  if (h > vh - margin - iTop - top) {
    top = vh - margin - iTop - h
    scrollable = true
  }
  // 3) 位置定了，可用高度才算得准 —— 这一步必须在第 2 步之后。
  const maxHeight = Math.max(0, vh - margin - iTop - top)

  // 4) 横向：默认朝左展开（right: calc(100% - 4px)）。父菜单被夹到视口左边缘时
  //    这么放会把子菜单整个推到窗口外面 —— 那几项根本点不到。只有真的出去时才
  //    接管 left（往右挪到贴住视口左侧留白），能朝左就仍然朝左。
  //
  // 【itemLeft 必须是"相对子菜单的包含块"的坐标，不是 clientX】
  // 绝对定位的包含块是最近的**定位祖先的 padding box**：.cp-menu 本身是
  // position:fixed，所以父项上的 position:relative 并不改变包含块 —— 实测真机上
  // 子菜单的 left 是相对 .cp-menu 的左边（也就是相对视口 x=0）算的。传错坐标系
  // 会让"该挪的时候没挪"，右边还留着 right:auto 的空档（这个坑真机踩过一次）。
  let left = null
  if (itemLeft !== null && width > 0) {
    const natural = Math.round(itemLeft) - Math.round(width) + 4
    if (natural < margin) left = margin
  }

  return { top, maxHeight, scrollable, left }
}

/**
 * 算出一个浮层的落点。
 *
 * @param {object} o
 * @param {number} o.x 指针的 clientX
 * @param {number} o.y 指针的 clientY
 * @param {number} o.width  菜单**渲染后**的宽（getBoundingClientRect().width）
 * @param {number} o.height 菜单**渲染后**的高
 * @param {number} [o.viewportWidth]  可视区宽
 * @param {number} [o.viewportHeight] 可视区高（底部能不能放得下只看它）
 * @param {number} [o.margin] 与视口边缘的留白
 * @param {number} [o.anchorTop] 可选：菜单相对指针再往上抬这么多（用于子菜单对齐父项）
 * @returns {{left:number, top:number, maxHeight:number, scrollable:boolean, shifted:boolean}}
 *   left/top 直接写进 style；maxHeight 一定要写（内容短时它不产生任何效果）；
 *   scrollable=true 表示"要显示滚动条了"，只用于加个类名/调试，逻辑不依赖它。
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

  // 1) 横向：优先让左边缘贴指针，右边缘出去就整体左移，最后夹进视口。
  const left = clampBetween(x, margin, vw - w - margin)

  // 2) 纵向：首选"上边缘贴指针"（向下弹），放不下就往上滑**刚好够用**的距离。
  //    【为什么是"滑"而不是"翻到指针上方"】菜单越高、翻过去甩得越远；
  //    菜单比视口高时"翻"更是完全无解（翻上去也一样放不下），只会让它无谓地跳。
  //    滑动量 = 溢出量，菜单离指针尽可能近，手感也更连贯。
  const wanted = y - anchorTop
  const top0 = Math.min(wanted, vh - margin - h)
  const shifted = top0 < wanted
  // 3) 夹进视口：这一步是"贴底不再越界"的兜底。菜单比视口还高时，上下两个界
  //    会交叉（下界 < 上界），clampBetween 取上界 = 钉在顶部留白处。
  const top = clampBetween(top0, margin, vh - h - margin)

  // 4) 比视口还高：钉在顶部，并给自己一个高度上限去滚。
  //    【为什么不干脆让它溢出】溢出部分在窗口外面，用户既滚不到也点不到；
  //    给它 max-height + overflow-y:auto 之后，全部菜单项都能滚到。
  const scrollable = h > vh - margin * 2
  // 注意：这里用"当前量到的高度"反推可用高度，而不是恒定写 vh-2*margin。
  // 恒定值会在"刚才很高、现在变矮"的时候留下不必要的滚动条 —— 高度是每次量、
  // 每次重算的，这里也就跟着自洽。
  const maxHeight = Math.max(0, Math.min(h, vh - top - margin))

  return { left, top, maxHeight, scrollable, shifted, naturalHeight: h }
}
