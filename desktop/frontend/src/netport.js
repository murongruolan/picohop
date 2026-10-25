/**
 * 「全局节点端口」这个输入框的取值与兜底规则。
 *
 * 【为什么单独一个模块】与 src/speedlimit.js 同一类理由：设置界面读回来的值可能
 * 缺失、可能是空的、可能是负数（旧配置、后端还没写入、手工改坏的文件）—— 这些
 * 都必须在**落进输入框之前**收拾成一个合法值，否则用户会看到一个非法值，
 * 保存时又把它存回去。组件本身跑不了单测，所以规则放在这里，由
 * tests/netport.test.mjs 把边界钉死。
 *
 * 【这里只做"给界面看的值"，不是权威】真正生效的规则在后端：
 *   - 0 = 关闭（不监听），由 config.Settings.GlobalNodePortEnabled 判；
 *   - 范围与端口冲突由 config.Validate 报错；
 *   - "从没设过"与"显式设成 0"的区别由后端按键在不在判定
 *     （见 config.Settings.GlobalNodePortExplicit）。
 * 前端这份只保证"别显示非法值、别把非法值存回去"，两边的语义必须一致：
 * 尤其是 0 —— 它在这里是**有意义的值**（关闭），绝不能像测速那两个参数一样
 * 被兜底成某个默认值。
 */

/** 「全局节点端口」的关闭值（也是 Go 侧的默认值）。 */
export const GLOBAL_NODE_PORT_OFF = 0

/** 端口号上限，与 Go 侧 config.Validate 的范围一致。 */
export const GLOBAL_NODE_PORT_MAX = 65535

/**
 * 把输入框/后端交回来的值收拾成一个合法端口号。
 *
 * 规则（与需求逐条对应）：
 *   空 / 非数字 / 负数  → 0（= 关闭）。这是"空值/非法值按 0 处理"那条要求。
 *   0                  → 0（**原样**：0 是有意义的"关闭"，不是"没设过"）。
 *   1..65535           → 原样（小数取整）。
 *   > 65535            → 0。端口号根本不存在这个值，留着只会让后端报错；
 *                        收回"关闭"是唯一不会误导用户的选择（输入框里会
 *                        显示 0，他一看就知道没生效，而不是以为设上了）。
 */
export function normalizeGlobalNodePort(v) {
  const n = Number(v)
  if (!Number.isFinite(n) || n <= 0) return GLOBAL_NODE_PORT_OFF
  const i = Math.round(n)
  if (i > GLOBAL_NODE_PORT_MAX) return GLOBAL_NODE_PORT_OFF
  return i
}
