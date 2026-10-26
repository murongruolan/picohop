/**
 * `element-plus` 的最小替身（只在 tests/loader.mjs 里被接上）。
 *
 * 【为什么需要它】store.js 的「提取确认」用**动态 import** 引 `ElMessageBox`。
 * 真的 element-plus 在导入时就要碰 DOM，而本仓库的测试设施（node:test）没有 DOM。
 * 不换掉的话，两条最关键的路径根本没法验：
 *   - 用户确认 → 真的发出移动请求；
 *   - 用户取消 → **什么都不改**（使用者拍板的要求）。
 *
 * 【为什么把开关留给测试】ESM 的 import 是只读绑定，测试没法直接替换
 * `ElMessageBox.confirm`。所以这里留出 `impl`，每次调用现取一次。
 */
export const ElMessageBox = {
  /** 记录每一次 confirm 的参数（测试用它验"文案说清了提取与不再回来"）。 */
  calls: [],

  /** 覆盖 confirm：返回 Promise（resolve = 用户确认，reject = 用户取消）。 */
  impl: null,

  confirm(message, title, options) {
    ElMessageBox.calls.push({ message, title, options })
    if (ElMessageBox.impl) return ElMessageBox.impl(message, title, options)
    return Promise.resolve('confirm')
  },
}

export function resetElementPlusStub() {
  ElMessageBox.calls = []
  ElMessageBox.impl = null
}
