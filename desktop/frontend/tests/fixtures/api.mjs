/**
 * `src/api.js` 的替身（只在 tests/loader.mjs 里被接上）。
 *
 * 【为什么用替身而不是起一个真后端】要验的是 store.clearLogs 的**顺序与收尾**：
 * "先等后端清完再清前端数组"、"清完之后下一次拉取必须是空的"。
 * 这两件事只取决于"后端什么时候返回、返回什么"，用一个可控的假 api 就能
 * 精确重现（包括"请求还在路上时用户点了清空"这个竞态）。
 *
 * 【为什么是 getLogsImpl 这种显式开关】测试**不能**直接改 `api.getLogs`：
 * ESM 的 import 是只读绑定，改了传不进去，用例会静默失效（比不写更糟）。
 * 所以这里留出两个开关给测试用，并且每次调用都重新取一次。
 */
import { Call } from '@wailsio/runtime'

/** 与真实 src/api.js 同一套拼法：全限定名是 `<包>.<类型>.<方法>`。 */
const SERVICE = 'main.API'
function call(name, ...args) {
  return Call.ByName(`${SERVICE}.${name}`, ...args)
}

export const mockApi = {
  /** 假后端收到的调用，按顺序记（测试用它验"先打了哪个后端方法"）。 */
  calls: [],

  /** GetLogs 的返回值；用 impl 可以控制"什么时候返回、返回什么"。 */
  logs: [],
  /** 覆盖 GetLogs：返回 Promise（可以是一个手动兑现的 Promise，用来造竞态）。 */
  getLogsImpl: null,
  /** 覆盖 ClearLogs：同上。 */
  clearLogsImpl: null,

  getLogs() {
    mockApi.calls.push('GetLogs')
    if (mockApi.getLogsImpl) return mockApi.getLogsImpl()
    return Promise.resolve(mockApi.logs)
  },

  clearLogs() {
    mockApi.calls.push('ClearLogs')
    if (mockApi.clearLogsImpl) return mockApi.clearLogsImpl()
    // 与真实 src/api.js 的那行绑定同形状：拼出来的名字必须能对上冻结的接口。
    // 这里走真的 wails 替身（本文件不 import 它，由 tests/probe/api_binding.mjs
    // 在干净进程里核对），所以名字写错时那条探针用例会红。
    return call('ClearLogs')
  },

  // 其余方法本用例用不到，给个安全默认值，避免"意外调用"静默变成 undefined
  saveSettings: (s) => Promise.resolve(s),
  getSettings: () => Promise.resolve({}),
  getMeta: () => Promise.resolve({}),
  getFront: () => Promise.resolve({}),
  getNodes: () => Promise.resolve([]),
  getSummary: () => Promise.resolve({}),
  getSubscriptions: () => Promise.resolve([]),
  isTesting: () => Promise.resolve(false),
  getNetworkLogs: () => Promise.resolve([[], 0]),
  clearNetworkLogs: () => Promise.resolve(),
  setWindowTheme: () => Promise.resolve(),
}

export function resetMockApi() {
  mockApi.calls = []
  mockApi.logs = []
  mockApi.getLogsImpl = null
  mockApi.clearLogsImpl = null
}

export function notify() {}
export function subscribeAll() {
  return () => {}
}
export function hasBridge() {
  return true
}

export default mockApi
