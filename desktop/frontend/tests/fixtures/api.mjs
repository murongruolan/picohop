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

  /**
   * GetNodes 返回的节点列表（测试按需替换）。
   *
   * "测完一个就更新一个"要验的正是"事件到达之后那一行拿到了新值"，所以这一份
   * 必须能被测试驱动。
   */
  nodes: [],
  /** GetNodes 被调用的次数（测试用它区分"立刻刷新"与"700ms 去抖"）。 */
  getNodesCount: 0,
  /** IsTesting 的返回值：真后端在整批测试期间为 true，结束时才变 false。 */
  testing: false,

  /**
   * bindEvents 注册进来的事件处理器（由 subscribeAll 的替身存下来）。
   *
   * 【为什么要留这一手】"测完一个节点就更新一行"的唯一入口就是 testDone 事件
   * （见 store.onTestDone）。没有这个开关，测试就只能复制一份事件处理逻辑去验，
   * 验的就不是生产代码了。
   */
  handlers: {},

  getLogs() {
    mockApi.calls.push('GetLogs')
    if (mockApi.getLogsImpl) return mockApi.getLogsImpl()
    return Promise.resolve(mockApi.logs)
  },

  /**
   * 拖拽排序 / 拖到别的分组。
   *
   * 【为什么这里走真的 wails 替身】方法与参数名是**冻结的接口**
   * （App.MoveNodes(ids, targetGroup, beforeID)）。探针用例在干净进程里核对
   * "api.moveNodes 打出去的是 main.API.MoveNodes + 三个参数"，名字写错就会红。
   */
  moveNodes(ids, targetGroup, beforeID) {
    mockApi.calls.push('MoveNodes')
    mockApi.moved.push({ ids: [...ids], targetGroup, beforeID })
    return call('MoveNodes', ids, targetGroup, beforeID)
  },

  /** 记录每一次 MoveNodes 的参数（测试用它验"落点是不是邻居 id 而不是屏幕下标"）。 */
  moved: [],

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
  saveBottomPanelPrefs: () => Promise.resolve(),
  getSettings: () => Promise.resolve({}),
  getMeta: () => Promise.resolve({}),
  getFront: () => Promise.resolve({}),
  /**
   * 「分流端口」的运行状态。
   *
   * 【为什么要走 call() 而不是返回一个常量】ruledrag.test.mjs 用的是**真实的**
   * src/api.js（这个文件只在 store 那几条用例里被替换），它调 getRulesPortStatus
   * 会打到本文件里这个同形状的方法、再经 wails 替身记下方法名 —— 名字写错时
   * 测试立刻红，而不是等到运行期界面上一句"后端未连接"。
   */
  getRulesPortStatus() {
    mockApi.calls.push('GetRulesPortStatus')
    return call('GetRulesPortStatus')
  },
  getNodes() {
    mockApi.getNodesCount++
    return Promise.resolve(mockApi.nodes)
  },
  getSummary: () => Promise.resolve({}),
  getSubscriptions: () => Promise.resolve([]),
  isTesting: () => Promise.resolve(mockApi.testing),
  getNetworkLogs: () => Promise.resolve([[], 0]),
  clearNetworkLogs: () => Promise.resolve(),
  setWindowTheme: () => Promise.resolve(),
}

export function resetMockApi() {
  mockApi.calls = []
  mockApi.logs = []
  mockApi.getLogsImpl = null
  mockApi.clearLogsImpl = null
  mockApi.nodes = []
  mockApi.getNodesCount = 0
  mockApi.testing = false
  mockApi.handlers = {}
  mockApi.moved = []
}

export function notify() {}
/**
 * 后端事件订阅的替身：把处理器存下来，测试就能像真后端那样"推一条事件"。
 *
 * 返回的取消函数会清掉它（与真 api.js 的 Events.On 取消语义一致），
 * 这样"解绑之后事件不再生效"这件事也能验。
 */
export function subscribeAll(handlers = {}) {
  mockApi.handlers = handlers
  return () => {
    if (mockApi.handlers === handlers) mockApi.handlers = {}
  }
}
export function hasBridge() {
  return true
}

export default mockApi
