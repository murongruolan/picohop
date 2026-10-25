/**
 * 测速成本闸门的验证脚本（node --test）。
 *
 * 【要盯住的那条因果链】设置界面读回来的 → 界面显示/保存的 → 真正生效的，
 * 三者必须是同一件事。这条链最容易断在两个地方：
 *   1. 读回来的值是 0 / 空 / 负数（旧配置、后端还没写入、手工改坏），原样落进
 *      输入框会让用户看到一个非法值，而保存时又把它存回去 —— 后端最后把它填成
 *      默认值时，用户以为自己设过；
 *   2. 前后端默认值各写一份，改了一边没改另一边（这个项目在"真连接地址"上
 *      分叉过一次），于是界面显示 8 秒、实际跑 10 秒。
 *
 * 这里把 src/speedlimit.js 的规则**直接跑一遍**（它是纯函数），再用文本契约钉住
 * SettingsDialog.vue 确实用了它、字段确实在界面上、默认值确实落进了 blankSettings。
 *
 * 【没有验到的】没有 DOM、没有 Element Plus、没有真实保存流程：输入框长什么样、
 * 点保存之后后端收到什么，都只是"组件用了这些函数、模板里有这些字段"的文本证据，
 * 不等于真机点一遍。本仓库的测试设施跑不了真 GUI。
 *
 * 跑法：cd desktop/frontend && npm test
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { execFileSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import {
  SPEED_MAX_MIB_DEFAULT,
  SPEED_MAX_MIB_LIMIT,
  SPEED_SECONDS_DEFAULT,
  normalizeSpeedBudgets,
  normalizeSpeedTestMaxMiB,
  normalizeSpeedTestSeconds,
} from '../src/speedlimit.js'

const src = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8')
const dialog = src('../src/components/dialogs/SettingsDialog.vue')

// ---------------------------------------------------------------------------
// 一、默认值：两个数就是"成本模型"本身，不能被悄悄改
// ---------------------------------------------------------------------------

test('默认采样时长是 10 秒（与参考客户端同款，数字才有可比性）', () => {
  assert.equal(SPEED_SECONDS_DEFAULT, 10)
})

test('默认字节上限是 20 MiB（省流量的那一道闸门）', () => {
  assert.equal(SPEED_MAX_MIB_DEFAULT, 20)
  assert.ok(
    SPEED_MAX_MIB_LIMIT > SPEED_MAX_MIB_DEFAULT,
    '防呆上限必须大于默认值，否则默认值自己就非法了',
  )
})

test('前后端默认值必须一致（界面显示 20 而实际跑 30 是这类改动最容易出的错）', () => {
  // 【为什么要跨语言读】Go 那三个常量是权威（真正生效的是它）。这里直接把
  // config.go 读出来比数字，比"两边各写一份注释说保持一致"可靠得多。
  const goPath = fileURLToPath(new URL('../../../internal/config/config.go', import.meta.url))
  const goSrc = readFileSync(goPath, 'utf8')
  const grab = (name) => {
    const m = goSrc.match(new RegExp(`const\\s+${name}\\s*=\\s*(-?\\d+)`))
    assert.ok(m, `没有在 config.go 里找到常量 ${name}`)
    return Number(m[1])
  }
  assert.equal(grab('DefaultSpeedTestSeconds'), SPEED_SECONDS_DEFAULT, '采样时长默认值分叉了')
  assert.equal(grab('DefaultSpeedTestMaxMiB'), SPEED_MAX_MIB_DEFAULT, '字节上限默认值分叉了')
  assert.equal(grab('MaxSpeedTestMiB'), SPEED_MAX_MIB_LIMIT, '字节上限的防呆上限分叉了')
})

// ---------------------------------------------------------------------------
// 二、采样时长的归一化
// ---------------------------------------------------------------------------

test('时长：0 / 空 / 非数字 都当"没设过"，补默认值', () => {
  for (const v of [0, -1, -3, null, undefined, '', 'abc', NaN]) {
    assert.equal(
      normalizeSpeedTestSeconds(v),
      SPEED_SECONDS_DEFAULT,
      `${JSON.stringify(v)} 应当补默认值 ${SPEED_SECONDS_DEFAULT}`,
    )
  }
})

test('时长：用户显式设的值原样保留（包括小数取整）', () => {
  assert.equal(normalizeSpeedTestSeconds(5), 5)
  assert.equal(normalizeSpeedTestSeconds('15'), 15, '输入框交回来的是字符串')
  assert.equal(normalizeSpeedTestSeconds(7.4), 7)
})

test('时长：超过防呆上限就截到上限（不许出现"测一年"）', () => {
  assert.equal(normalizeSpeedTestSeconds(1e9), 600)
})

// ---------------------------------------------------------------------------
// 三、字节上限的归一化
// ---------------------------------------------------------------------------

test('字节上限：0 / 空 / 负数 都当"没设过"，补默认值（不解释成"不限量"）', () => {
  for (const v of [0, -1, -1024, null, undefined, '', 'x', NaN]) {
    assert.equal(
      normalizeSpeedTestMaxMiB(v),
      SPEED_MAX_MIB_DEFAULT,
      `${JSON.stringify(v)} 应当补默认值 ${SPEED_MAX_MIB_DEFAULT}`,
    )
  }
})

test('字节上限：用户显式设的值原样保留', () => {
  assert.equal(normalizeSpeedTestMaxMiB(50), 50)
  assert.equal(normalizeSpeedTestMaxMiB('64'), 64)
  assert.equal(normalizeSpeedTestMaxMiB(1024), 1024, '正好等于防呆上限是合法的')
})

test('字节上限：超过防呆上限就截到上限（写错一个数量级等于关掉省流量）', () => {
  assert.equal(normalizeSpeedTestMaxMiB(2000000), SPEED_MAX_MIB_LIMIT)
})

// ---------------------------------------------------------------------------
// 四、保存前一起收口
// ---------------------------------------------------------------------------

test('normalizeSpeedBudgets：两个闸门一起收拾，并就地改写', () => {
  const form = { speedTestSeconds: -1, speedTestMaxMiB: 0, theme: 'dark' }
  const out = normalizeSpeedBudgets(form)
  assert.equal(out, form, '就地改写（组件里用的是 reactive 的 form 对象）')
  assert.equal(form.speedTestSeconds, SPEED_SECONDS_DEFAULT)
  assert.equal(form.speedTestMaxMiB, SPEED_MAX_MIB_DEFAULT)
  assert.equal(form.theme, 'dark', '不该碰别的字段')
})

test('normalizeSpeedBudgets：空值不能让保存流程崩', () => {
  assert.equal(normalizeSpeedBudgets(null), null)
  assert.equal(normalizeSpeedBudgets(undefined), undefined)
})

// ---------------------------------------------------------------------------
// 五、设置界面的文本契约：字段真的在、真的用了这套规则
// ---------------------------------------------------------------------------

test('默认值来自 speedlimit.js（不许在组件里再写一遍数字）', () => {
  assert.match(dialog, /speedTestSeconds:\s*SPEED_SECONDS_DEFAULT/, '时长默认值应当引用常量')
  assert.match(dialog, /speedTestMaxMiB:\s*SPEED_MAX_MIB_DEFAULT/, '字节上限默认值应当引用常量')
  assert.doesNotMatch(
    dialog,
    /speedTestSeconds:\s*\d/,
    '组件里写死数字就是又开了一处默认值副本 —— 后端改了它不会跟着改',
  )
})

test('三个入口都收口了（打开弹窗 / 保存 / 恢复默认）', () => {
  const hits = dialog.match(/normalizeSpeedBudgets\(form\)/g) || []
  assert.equal(
    hits.length,
    3,
    `应当正好有 3 处调用（读回来、保存前、恢复默认），实际 ${hits.length} 处：漏一处就会把非法值显示出来或存回去`,
  )
})

test('组件导入的东西都真的用到了（未使用的导入会让构建告警/报错）', () => {
  // 【为什么值得一条用例】改了导入列表却没改用法（或反过来）是最常见的一种
  // "看着没问题、构建时才炸"的错误；文本断言对它是瞎的 —— 名字写在导入里，
  // 正则照样匹配得上。
  // 【为什么要用 matchAll 而不是 `^import...` 配多行标志】后者会在第一个
  // import 处开始跨行匹配，一路吃到 speedlimit 那一行 —— 抓到的名字里混进
  // vue / icons 的导入，用例就会对着无关的名字报错（写这条时踩到过）。
  // 逐个 import 分别匹配就没有这个跨语句的问题（多行 import 也能整段覆盖）。
  const statements = [...dialog.matchAll(/import\s*\{([\s\S]*?)\}\s*from\s*'([^']+)'/g)]
  const block = statements.find((m) => m[2] === '../../speedlimit')
  assert.ok(
    block,
    `应当从 ../../speedlimit 导入；实际匹配到的导入是 ${JSON.stringify(statements.map((m) => m[2]))}`,
  )
  const names = block[1]
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean)
  assert.ok(names.length > 0, '导入列表不该是空的')
  // 只看 <template> 之前的脚本主体：模板里出现的同名字符串不算"用到了导入"。
  const body = dialog.slice(dialog.indexOf('const store = useStore()'), dialog.indexOf('<template>'))
  for (const n of names) {
    assert.match(
      body,
      new RegExp(`\\b${n}\\b`),
      `导入的 ${n} 在组件脚本里没有被用到 —— 请删掉这个导入`,
    )
  }
})

test('两个闸门在界面上都有输入框，且各配一句讲成本的提示', () => {
  assert.match(dialog, /v-model="form\.speedTestSeconds"/, '采样时长必须有输入框')
  assert.match(dialog, /v-model="form\.speedTestMaxMiB"/, '字节上限必须有输入框')

  // tooltip 要说的两件事：每个节点最多几秒 / 最多多少 MB。
  assert.match(dialog, /每个节点最多测几秒/, '采样时长的提示要讲清"每个节点最多测几秒"')
  assert.match(dialog, /每个节点最多下载多少 MB/, '字节上限的提示要讲清"每个节点最多下载多少 MB"')
})

test('字节上限的绑定名与 Go 侧的 JSON 字段一致（写错了后端收不到）', () => {
  // 【为什么要单独钉一次】前后端之间是 JSON 字段名（Go 的 json tag），编译器
  // 管不着。名字打错的表现是"设置看着保存了、测速还是老样子"，最难查的一类。
  const goPath = fileURLToPath(new URL('../../../internal/config/config.go', import.meta.url))
  const goSrc = readFileSync(goPath, 'utf8')
  assert.match(
    goSrc,
    /SpeedTestMaxMiB\s+int\s+`json:"speedTestMaxMiB"`/,
    'Go 侧的 json tag 变了，前端也要跟着改',
  )
  assert.match(dialog, /form\.speedTestMaxMiB/, '组件绑定的字段名必须与 json tag 同名')
})

// ---------------------------------------------------------------------------
// 六、构建产物：改了组件必须真的能过 vite（这一条是"文本契约"的兜底）
// ---------------------------------------------------------------------------

test('SettingsDialog.vue 能被 vite 构建（语法/导入都要真的成立）', () => {
  // 【为什么在用例里再构建一次】上面全是文本断言：把 `normalizeSpeedBudgets` 写成
  // 一个不存在的导入名，正则照样匹配得上、用例照样绿 —— 而真机一打开设置就白屏。
  // 这里跑一次真正的构建（只对这一个文件所在的工程），把这类错误拦在 npm test 里。
  // npm run build 的产物落在 desktop/frontend/dist/，与 check.ps1 用的是同一份。
  const root = fileURLToPath(new URL('..', import.meta.url))
  const out = execFileSync(process.execPath, [
    fileURLToPath(new URL('../node_modules/vite/bin/vite.js', import.meta.url)),
    'build',
  ], { cwd: root, encoding: 'utf8' })
  assert.ok(/\d+\s+modules transformed/.test(out) || out.includes('built in'), `构建没有正常完成：${out}`)
})
