/**
 * Node 的模块解析钩子：让 tests/*.test.mjs 能直接 import **真实的** src/store.js。
 *
 * 【为什么需要它】store.js 有两处"只有 Wails 宿主里才成立"的导入：
 *   1. `./api` —— 没有扩展名（Vite 会给它补 .js，Node 不会）；
 *   2. `@wailsio/runtime` —— 导入时就要碰 window。
 * 于是 `import('../src/store.js')` 会在解析阶段就失败。
 *
 * 这里只做两件事，都不改变被测代码的逻辑：
 *   - 给相对导入补上 .js；
 *   - 把 src/api.js 与 @wailsio/runtime 换成 tests/fixtures 里的替身。
 * 其余导入（vue / pinia / ./columns 等）原样交给 Node。
 *
 * 【为什么走 loader 而不是把 store.js 改成可注入】为了测试去改生产代码的
 * 导入结构，等于让"好不好测"反过来决定"怎么组织依赖"。这里让测试适配代码。
 *
 * 【踩过的坑：补扩展名之后必须继续往下走，不能直接 return】
 * 第一版是 `if (无扩展名) return nextResolve(spec + '.js')`。那条分支一 return，
 * 后面的"换成替身"就再也轮不到 ./api 了 —— 表现是 store.js 悄悄用上了**真实的**
 * api.js，测试里所有 `mockApi.xxx` 的改动一律不起作用：用例全绿而毫无意义
 * （最坏的一种，"假绿"）。所以这里把"补扩展名"的结果只当作**新说明符**，
 * 解析流程继续往下走。
 *
 * 替身文件靠查询参数选（模块工作线程里没有测试文件的 import.meta.url，
 * 而 initialize 的 data 传不进来，只有 loader 自己的 URL 是确定的）：
 *   loader.mjs                 → fixtures/wails-stub.mjs（默认空壳）
 *   loader.mjs?stub=wails-recorder.mjs → fixtures/wails-recorder.mjs（录制桥接调用）
 */
const ownUrl = new URL(import.meta.url)
const fixturesUrl = new URL('fixtures/', ownUrl).href
const wailsStubName = ownUrl.searchParams.get('stub') || 'wails-stub.mjs'

export async function resolve(specifier, context, nextResolve) {
  // 1) Wails 运行时 → 同形状替身。必须先判：挂到下面会被默认解析器当成包名
  //    去 node_modules 里找。
  if (specifier === '@wailsio/runtime') {
    return nextResolve(new URL(wailsStubName, fixturesUrl).href, context)
  }

  // 1b) element-plus → 最小替身。
  //     store.js 的「提取确认」用**动态 import** 引 ElMessageBox，而真的 element-plus
  //     在导入时就要碰 DOM（本仓库的测试设施没有 DOM）。不换掉的话，"用户取消 → 什么都
  //     不改"这条路根本没法测。替身只提供 ElMessageBox.confirm，并且把"弹了什么、
  //     返回什么"交给测试控制（见 fixtures/element-plus.mjs）。
  if (specifier === 'element-plus') {
    return nextResolve(new URL('element-plus.mjs', fixturesUrl).href, context)
  }

  // 2) 相对导入补扩展名（与 Vite 的行为一致），拿到等价说明符后继续走第 3 步
  let spec = specifier
  if (spec.startsWith('.') && !/\.[cm]?js$/.test(spec)) spec = `${spec}.js`

  const resolved = await nextResolve(spec, context)

  // 3) src/api.js → 可控的假 api。注意替身路径相对 fixturesUrl（它本身就以
  //    fixtures/ 结尾）解析，只能写 'api.mjs'：写 'fixtures/api.mjs' 会解析出
  //    fixtures/fixtures。
  if (resolved?.url?.endsWith('/src/api.js')) {
    return nextResolve(new URL('api.mjs', fixturesUrl).href, context)
  }
  return resolved
}
