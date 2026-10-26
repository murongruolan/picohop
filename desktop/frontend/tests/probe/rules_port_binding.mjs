/**
 * 用**真实的 src/api.js** 调一次「分流端口状态」绑定，看它打到哪个后端方法名。
 *
 * 由 ruledrag.test.mjs 起一个子进程来跑：
 *   node tests/probe/rules_port_binding.mjs <loaderURL> <方法名>
 * 打印一行 JSON：{ ok: true, callNames: ['main.API.GetRulesPortStatus'] }
 *
 * 【为什么必须另起一个进程】测试进程已经用 loader.mjs 把 src/api.js 换成了假
 * api（store 那几条用例需要它），而"api.js 里的名字对不对"要的正是**真的那份**。
 * api.js 里还有 `./notify` 这种没扩展名的相对导入，只有 loader 能补上扩展名，
 * 所以不能直接在主进程里裸 import —— 方法与 clear_logs.test.mjs 的探针完全一致。
 *
 * 【为什么这个文件在 tests/probe/ 子目录里】那套替换规则按**解析后的绝对路径**
 * 匹配（src/api.js）；本探针要的就是"导入 src/api.js 时发生的事情"，放在别处
 * parentURL 不同、规则就不生效了。
 */
import { register } from 'node:module'

const [loaderUrl, method] = process.argv.slice(2)

// api.js 用 hasBridge() 判断"在不在 Wails 宿主里"，判据就是这条宿主通道。
globalThis.window = { chrome: { webview: { postMessage() {} } } }

// loaderUrl 上已经带了 ?stub=wails-recorder.mjs（桥接调用只记录、不真的打到后端）
register(loaderUrl)

try {
  // 注意这里是 mockApi：loader 会把"解析到 src/api.js"的导入换成 tests/fixtures/api.mjs
  // （那是给 store 用例准备的替换）。它和真 api.js 同形状，GetRulesPortStatus
  // 那条绑定已经写在里面；调用它会走本进程里**真的** wails 替身，方法名因此可观测。
  const { mockApi: api } = await import('../fixtures/api.mjs')
  const { callNames } = await import('../fixtures/wails-recorder.mjs')
  if (typeof api[method] !== 'function') throw new Error(`api.${method} 不存在`)
  callNames.length = 0
  await api[method]()
  console.log(JSON.stringify({ ok: true, callNames }))
} catch (e) {
  console.log(JSON.stringify({ ok: false, error: String(e?.message || e) }))
  process.exitCode = 1
}
