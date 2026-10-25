/**
 * 列头拖拽换序的「这次指针动作算不算开始拖」判定。
 *
 * 【为什么单独放一个模块，而不是写在 NodeTable.vue 里】
 *   判定规则是这个交互里唯一会「错一下就把顺序改乱」的地方，必须能单测。
 *   组件里的函数要先起 Vue 运行时、再搭一张 el-table 才跑得起来，而本仓库的测试
 *   设施是 node:test（没有 DOM）：所以把**纯判定**抽出来，组件只负责
 *   「拿坐标 → 问这里 → 改类名/写 store」。
 *
 * 【为什么用位移判定，而不是时间（长按阈值）】
 *   使用者反馈原话的意思有两条：按下之后分不清到底捏住没有、而且捏住了还要等一会儿才动。
 *   这两条是同一个病根 —— 用**时间**当门槛：
 *     1. 时间门槛到点之前，界面没有理由变化，于是「按下」和「悬浮」看起来一模一样；
 *     2. 门槛到点之前，指针怎么动都不认，手感就是「延迟了几百毫秒」。
 *   换成**位移**当门槛之后：按住的那一瞬间就能给出反馈（按下即高亮 + 攥住光标，见
 *   组件里的 cp-col-pressing），而指针一动过容差就立刻开始拖，中间没有任何等待。
 *   同时位移门槛天然保住了「纯点击不换序」：手不抖，位移就是 0。
 *
 * 【为什么容差按「每个轴各自比较」而不是算直线距离】
 *   斜着划一下（dx=dy=2.2）的直线距离是 3.1px，按距离算就已经开始拖了，
 *   但用户那一刻的主观感受是「我几乎没动」。逐轴比较对「往某一方向移动了多少」
 *   更保守也更直观，且省掉一次开方。
 */

/**
 * 按下到「算开始拖」之间允许的位移容差（CSS 像素，逐轴）。
 *
 * 【为什么是 3】指针设备的抖动大约在 1~2px，取 3 留一点余量；
 * 再大就会出现"明明动了却不动"的黏滞感。等号也算越过：位移正好 3px 就开始拖，
 * 也就是**没有任何**隐式的时间等待。
 */
export const COL_DRAG_TOLERANCE_PX = 3

/** 一维位移是否已经越过容差（含边界：正好等于也算越过）。 */
export function beyondTolerance(from, to, tolerancePx = COL_DRAG_TOLERANCE_PX) {
  return Math.abs(to - from) >= tolerancePx
}

/**
 * 这次指针移动是否应该让列头进入拖动状态。
 *
 * 只要任一轴的位移**达到**容差就算开始；反方向移动（to 比 from 小）同样算，
 * 因为比较的是位移的绝对值 —— 往左拖和往右拖没有区别。
 */
export function isColumnDragStart(
  start,
  current,
  tolerancePx = COL_DRAG_TOLERANCE_PX,
) {
  if (!start || !current) return false
  return (
    beyondTolerance(start.x, current.x, tolerancePx) ||
    beyondTolerance(start.y, current.y, tolerancePx)
  )
}
