/**
 * 用**真实的 src/api.js** 调一次 moveNodes，看它打到哪个后端方法名、按什么顺序传参。
 *
 * 【为什么单起一个进程】测试进程已经用 loader.mjs 把 src/api.js 换成了假 api
 * （store 那几条用例需要它）。而"真 api.js 里的名字对不对"恰恰要的是**真的那份**。
 * 一个 loader 配置只能有一套"按路径替换"的规则，所以这件事换一个干净进程来做。
 *
 * 【为什么放在 tests/probe/ 子目录】替换规则是按**解析后的绝对路径**匹配的
 * （src/api.js），本探针要的正是真的 api.js，于是它自己不能挂在那套 loader 上 ——
 * 换个目录，parentURL 就不同，规则自然不生效。
 */
import { register } from 'node:module'

const [loaderUrl] = process.argv.slice(2)

// api.js 用 hasBridge() 判断"在不在 Wails 宿主里"，判据就是这条宿主通道。
globalThis.window = { chrome: { webview: { postMessage() {} } } }

// loaderUrl 上已经带了 ?stub=wails-recorder.mjs（桥接调用只记录、不真的打到后端）
register(loaderUrl)

try {
  // 注意这里是 **src/api.js 本体**：本文件的路径不在 src/ 下，替换规则不会命中它。
  const { default: api } = await import('../../src/api.js')
  const { callNames, callArgs } = await import('../fixtures/wails-recorder.mjs')
  callNames.length = 0
  callArgs.length = 0
  await api.moveNodes(['n1', 'n2'], '__manual', 'n3')
  console.log(JSON.stringify({ ok: true, callNames, callArgs }))
} catch (e) {
  console.log(JSON.stringify({ ok: false, error: String(e?.message || e) }))
  process.exitCode = 1
}
