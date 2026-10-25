/**
 * `@wailsio/runtime` 的替身（只在 tests/loader.mjs 里被接上）。
 *
 * store.js / api.js 是给浏览器（Wails 宿主）写的，直接 import 会拉到真实的
 * runtime 包 —— 那个包在导入时就要碰 window。这里给一个同形状的空壳，
 * 让被测代码能真的跑起来，同时**不改变它的任何逻辑**。
 */
export const Call = {
  ByName: async () => {
    throw new Error('测试里不该真的调用后端：请替换 api.* 的实现')
  },
}

export const Events = {
  On: () => () => {},
}
