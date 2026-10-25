/**
 * 「全局节点端口」的验证脚本（node --test）。
 *
 * 【要盯住的那条因果链】设置界面里那个输入框读回来的 → 显示的 → 存回去的，
 * 必须是同一个合法值。这条链最容易断在两个地方：
 *   1. 读回来是空 / null / 负数（旧配置、后端还没写入、手工改坏的文件），
 *      原样落进输入框 → 用户看到非法值 → 保存时又存回去；
 *   2. 把 0 当成"没设过"去兜底成别的数 —— 而 0 在这里是**有意义的**（关闭），
 *      一兜底就等于用户永远关不掉这个端口。
 *
 * 与 speedlimit.test.mjs 一样，这里把 src/netport.js 的纯函数**直接跑一遍**，
 * 再用文本契约钉住 NetworkView.vue 确实用了它、字段确实在界面上、
 * 后端字段名确实没被改过。
 *
 * 【没有验到的】没有 DOM、没有 Element Plus、没有真实保存流程，也没有真的
 * 起一个监听的端口：输入框长什么样、点保存之后后端收到什么，都只是
 * "组件用了这些函数、模板里有这些字段"的文本证据。真机行为由 Go 侧的
 * internal/app/globalport_test.go 覆盖。
 *
 * 跑法：cd desktop/frontend && npm test
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { execFileSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import {
  GLOBAL_NODE_PORT_MAX,
  GLOBAL_NODE_PORT_OFF,
  normalizeGlobalNodePort,
} from '../src/netport.js'

const src = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8')
const view = src('../src/components/bottom/NetworkView.vue')
const goConfig = readFileSync(
  fileURLToPath(new URL('../../../internal/config/config.go', import.meta.url)),
  'utf8',
)

// ---------------------------------------------------------------------------
// 一、0 是"关闭"，不是"没设过"
// ---------------------------------------------------------------------------

test('关闭值就是 0，与 Go 侧的约定一致', () => {
  assert.equal(GLOBAL_NODE_PORT_OFF, 0)
})

test('0 原样返回 —— 绝不能像测速参数那样被兜底成默认值', () => {
  for (const v of [0, '0', -0]) {
    assert.equal(normalizeGlobalNodePort(v), 0, `${JSON.stringify(v)} 必须原样是 0`)
  }
})

// ---------------------------------------------------------------------------
// 二、空 / 非法 → 0（需求："空值/非法值按 0 处理"）
// ---------------------------------------------------------------------------

test('空 / 非数字 / 负数 一律按 0（关闭）处理', () => {
  for (const v of [null, undefined, '', '   ', 'abc', NaN, -1, -65535, {}, []]) {
    assert.equal(
      normalizeGlobalNodePort(v),
      0,
      `${JSON.stringify(v)} 应当按 0 处理`,
    )
  }
})

test('超过 65535 也回到 0（端口号不存在这个值，留着只会让后端一直报错）', () => {
  assert.equal(normalizeGlobalNodePort(GLOBAL_NODE_PORT_MAX + 1), 0)
  assert.equal(normalizeGlobalNodePort(999999), 0)
})

// ---------------------------------------------------------------------------
// 三、合法值原样保留
// ---------------------------------------------------------------------------

test('1..65535 原样保留（输入框交回来的是字符串）', () => {
  assert.equal(normalizeGlobalNodePort(1), 1)
  assert.equal(normalizeGlobalNodePort(10820), 10820)
  assert.equal(normalizeGlobalNodePort('10821'), 10821, '输入框给的是字符串')
  assert.equal(normalizeGlobalNodePort(65535), 65535, '正好等于上限是合法的')
})

test('小数取整（输入框 type=number 也可能给出小数）', () => {
  assert.equal(normalizeGlobalNodePort(10820.4), 10820)
  assert.equal(normalizeGlobalNodePort(10820.6), 10821)
})

// ---------------------------------------------------------------------------
// 四、前后端的名字与范围必须一致（JSON 字段名编译器管不着）
// ---------------------------------------------------------------------------

test('Go 侧的字段名与 json tag 就是 settings.globalNodePort', () => {
  assert.match(
    goConfig,
    /GlobalNodePort\s+int\s+`json:"globalNodePort"`/,
    'Go 侧的 json tag 变了，前端与文档都要跟着改',
  )
})

test('前端绑定的字段名与 json tag 同名（写错的表现是"保存了但没生效"）', () => {
  assert.match(view, /form\.globalNodePort/, '组件绑定的字段名必须与 json tag 同名')
})

test('范围校验与 Go 侧一致（1..65535，0 = 关闭）', () => {
  // Validate 里那段：p != 0 时才判 p < 0 || p > 65535
  assert.match(
    goConfig,
    /GlobalNodePort;\s*p\s*!=\s*0/,
    'Go 侧 Validate 里对全局节点端口的判断找不到了',
  )
  assert.match(
    goConfig,
    /p\s*<\s*0\s*\|\|\s*p\s*>\s*65535/,
    'Go 侧的取值范围判断（负数与超过 65535）找不到了',
  )
  assert.equal(GLOBAL_NODE_PORT_MAX, 65535)
})

// ---------------------------------------------------------------------------
// 五、界面：字段真的在、真的用了这套规则、提示文案讲了那几件事
// ---------------------------------------------------------------------------

test('网络设置里有「全局节点端口」输入框，并用了 netport.js 的规则', () => {
  assert.match(view, /全局节点端口/, '标签必须是「全局节点端口」')
  assert.match(view, /normalizeGlobalNodePort/, '取值必须走 netport.js，不许在组件里另写一套')
  assert.match(
    view,
    /from '\.\.\/\.\.\/netport'/,
    '应当从 ../../netport 导入兜底规则',
  )
})

test('问号提示讲了"不论节点激活与否"以及"0 = 关闭"', () => {
  // 使用者要求的原话意思：设置全局节点后不论节点激活与否该端口都有代理
  assert.match(view, /不论该节点是否处于激活状态/, '提示文案要说明"不论节点是否激活"')
  assert.match(view, /0 = 关闭|0=关闭/, '提示文案要说明 0 = 关闭')
  assert.match(view, /cp-tip-icon/, '问号要用项目现成的 cp-tip-icon 写法')
})

test('提示文案讲了"首次设置全局节点时会自动分配一个端口"', () => {
  assert.match(view, /首次设置全局节点时会自动分配一个端口/, '要说明首次设置会自动分配端口')
})

test('保护性断言：组件里不许再写死一份默认端口', () => {
  // 默认值（0 = 关闭）只有 netport.js 一处定义；组件里写死数字就是又开了一份副本
  assert.doesNotMatch(
    view,
    /globalNodePort:\s*[1-9]\d*/,
    '组件里写死一个非 0 的默认端口 = 又开了一处默认值副本',
  )
})

// ---------------------------------------------------------------------------
// 六、构建产物：改了组件必须真的能过 vite
// ---------------------------------------------------------------------------

test('NetworkView.vue 能被 vite 构建（语法/导入都要真的成立）', () => {
  const root = fileURLToPath(new URL('..', import.meta.url))
  const out = execFileSync(
    process.execPath,
    [fileURLToPath(new URL('../node_modules/vite/bin/vite.js', import.meta.url)), 'build'],
    { cwd: root, encoding: 'utf8' },
  )
  assert.ok(
    /\d+\s+modules transformed/.test(out) || out.includes('built in'),
    `构建没有正常完成：${out}`,
  )
})
