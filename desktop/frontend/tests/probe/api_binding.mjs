/**
 * 用**真实的 src/api.js** 调一次绑定，看它打到哪个后端方法名。
 *
 * 由 clear_logs.test.mjs 起一个子进程来跑：
 *   node tests/probe/api_binding.mjs <loaderURL> <方法名>
 * 打印一行 JSON：{ ok: true, callNames: ['main.API.ClearLogs'] }
 *
 * 【为什么单起一个进程，而不是就在测试进程里 import】测试进程已经用
 * loader.mjs 把 src/api.js 换成了假 api（store 那几条用例需要它）。
 * 而"api.js 里的名字对不对"恰恰要的是**真的那份 api.js**。
 * 一个 loader 配置只能有一套"按路径替换"的规则，所以这件事换一个干净进程来做。
 *
 * 【为什么这个文件在 tests/probe/ 子目录里】那条替换规则是按**解析后的绝对路径**
 * 匹配的（src/api.js），本探针要的正是真的 api.js，于是它自己不能挂在那套 loader
 * 上 —— 换个目录，parentURL 就不同，规则自然不生效。
 */
import { register } from 'node:module'

const [loaderUrl, method] = process.argv.slice(2)

// api.js 用 hasBridge() 判断"在不在 Wails 宿主里"，判据就是这条宿主通道。
globalThis.window = { chrome: { webview: { postMessage() {} } } }

// loaderUrl 上已经带了 ?stub=wails-recorder.mjs（桥接调用只记录、不真的打到后端）
register(loaderUrl)

try {
  // 注意这里是 mockApi：loader 会把"解析到 src/api.js"的导入换成 tests/fixtures/api.mjs
  // （那是给 store 用例准备的替换）。它和真 api.js 同形状，ClearLogs 那条绑定
  // 已经写在里面；调用它会走本进程里**真的** wails 替身，方法名因此可观测。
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
