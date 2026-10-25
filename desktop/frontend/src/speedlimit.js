/**
 * 测速的两个"闸门"参数：采样时长与字节上限。
 *
 * 【为什么把它们抽成单独的模块】设置界面里读回来的值可能缺失、可能是空的、
 * 也可能是负数（旧配置、手工改坏的文件、后端还没写入）—— 这三类都必须**在
 * 落进输入框之前**收拾成一个合法值。以前这套兜底是写在组件里的（日志上限那段），
 * 组件没法跑单测，于是兜底对不对只能靠手点。抽到这里之后，`npm test` 能直接把
 * 边界钉死（见 tests/speedlimit.test.mjs）。
 *
 * 【这里只做"给界面看的值"，不是权威】真正生效的规则在后端：Go 侧 config.normalize()
 * 会把 0/负数填成默认值、Validate 会把越界值报出来。前端这份是"别让用户看到
 * 一个非法值、别把非法值存回去"，两边的默认值必须一致 —— 所以下面三个常量
 * 与 internal/config 里的 DefaultSpeedTestSeconds / DefaultSpeedTestMaxMiB
 * 是同一个数字，改一处就要改另一处（用例会把它们钉住）。
 */

/** 单节点测速的默认采样时长（秒），与 Go 侧 config.DefaultSpeedTestSeconds 一致。 */
export const SPEED_SECONDS_DEFAULT = 10

/** 单节点测速的默认字节上限（MiB），与 Go 侧 config.DefaultSpeedTestMaxMiB 一致。 */
export const SPEED_MAX_MIB_DEFAULT = 20

/** 字节上限的防呆上限（MiB），与 Go 侧 config.MaxSpeedTestMiB 一致。 */
export const SPEED_MAX_MIB_LIMIT = 1024

/** 采样时长的防呆上限（秒）：再长只是拖时间，读数不会更准。 */
export const SPEED_SECONDS_LIMIT = 600

/**
 * 把读回来的采样时长收拾成一个合法值。
 *
 * 【为什么 0 与负数都当"没设过"】后端就是这么约定的（0 = 用默认值），而负数
 * 在后端也会被拉回默认值。界面若把它原样显示成 "-3 秒"，用户根本无从判断
 * 真正生效的是几秒 —— 显示默认值才是实话。
 */
export function normalizeSpeedTestSeconds(v) {
  const n = Number(v)
  if (!Number.isFinite(n) || n <= 0) return SPEED_SECONDS_DEFAULT
  return Math.min(Math.round(n), SPEED_SECONDS_LIMIT)
}

/**
 * 把读回来的字节上限收拾成一个合法值。
 *
 * 【为什么这里也不能把 0 当"不限量"】后端把 0 解释为"用默认值"，若前端把 0
 * 当成"不限量"显示，用户看到的是"没有上限"，实际却在 20 MiB 就停 —— 两边说的
 * 不是一件事。想放宽就填一个更大的数（上限之外由后端 Validate 报错）。
 */
export function normalizeSpeedTestMaxMiB(v) {
  const n = Number(v)
  if (!Number.isFinite(n) || n <= 0) return SPEED_MAX_MIB_DEFAULT
  return Math.min(Math.round(n), SPEED_MAX_MIB_LIMIT)
}

/**
 * 结算前把两个闸门一起收口。
 *
 * 【为什么保存前还要再收一次】打开弹窗时的兜底只管"读回来"这条路；用户手改
 * 输入框、点恢复默认、以后新增的入口都会绕过它。收口放在一处（保存与恢复默认
 * 都调它）才不会漏。
 */
export function normalizeSpeedBudgets(form) {
  if (!form) return form
  form.speedTestSeconds = normalizeSpeedTestSeconds(form.speedTestSeconds)
  form.speedTestMaxMiB = normalizeSpeedTestMaxMiB(form.speedTestMaxMiB)
  return form
}
