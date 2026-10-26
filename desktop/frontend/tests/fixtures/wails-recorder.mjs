/**
 * `@wailsio/runtime` 的替身（录制版）：把桥接调用**记下来**，不真的打到后端。
 *
 * 用途见 clear_logs.test.mjs 的最后一节：验 api.js 里新加的绑定调用的是哪个
 * 后端方法名（Go 侧的接口是冻结的，名字对不上就会"点了没反应"）。
 *
 * callNames 只记名字（历史用法，别改它的形状）；callArgs 另外记一份完整的
 * 「名字 + 参数」，给"三个参数到底按什么顺序发出去"这类断言用。
 */
export const callNames = []

/** 每一次桥接调用：{name, args}。参数顺序错了在这里能看出来（名字对了也没用）。 */
export const callArgs = []

export const Call = {
  ByName: async (name, ...args) => {
    callNames.push(name)
    callArgs.push({ name, args })
    return args.length ? args : undefined
  },
}

export const Events = {
  On: () => () => {},
}
