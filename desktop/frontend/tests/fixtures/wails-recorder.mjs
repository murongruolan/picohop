/**
 * `@wailsio/runtime` 的替身（录制版）：把桥接调用**记下来**，不真的打到后端。
 *
 * 用途见 clear_logs.test.mjs 的最后一节：验 api.js 里新加的绑定调用的是哪个
 * 后端方法名（Go 侧的接口是冻结的，名字对不上就会"点了没反应"）。
 */
export const callNames = []

export const Call = {
  ByName: async (name, ...args) => {
    callNames.push(name)
    return args.length ? args : undefined
  },
}

export const Events = {
  On: () => () => {},
}
