/**
 * logfmt.js 的验证脚本（node --test）。
 *
 * 【为什么这些用例值得单独写】对齐宽度是**当前行集合**的函数，而"当前行集合"
 * 在真实使用里一直在变（新日志到达、清空、切页签、改过滤）。宽度算错的表现是
 * "同一屏里正文起始列不一样"，肉眼要盯着看才发现，所以这里把三档、混排、
 * 无时间戳的行、洗牌、以及"复制出来的文本还能不能拼回原行"全部钉死。
 *
 * 【为什么还要读 styles.css 和两个 .vue 文件】光验函数不够：真正决定"正文落在
 * 哪一列"的是 CSS 与模板 —— 时间戳段必须占满 --cp-log-indent 这个变量给出来的
 * 宽度（写死列数就会在别的档位上错位），两个 span 之间不能有空白字符（这层是
 * white-space: pre-wrap，多一个空格正文就右移一列）。这两条用文本契约钉住，
 * 不需要浏览器。
 *
 * 【没有验到的】这里没有 CSS 布局引擎，所以"像素级/列级"结论来自上面那份契约
 * 建模，不是真实渲染；真渲染要开浏览器量（本仓库的测试设施里没有）。
 *
 * 跑法：cd desktop/frontend && npm test
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { logIndentWidth, splitLogLine } from '../src/logfmt.js'

// ---------------------------------------------------------------------------
// 一、样例：三档时间戳（与 internal/config/util.go 的 FormatLogTime 一一对应）
// ---------------------------------------------------------------------------

const TODAY_LINE = '12:08:14 节点「香港 01」已启动' // 今天：8 字符
const YESTERDAY_LINE = '10/24 23:59:59 节点「香港 01」已停止' // 今年非今天：14
const OLDER_LINE = '2025/12/31 23:59:59 去年的最后一行' // 跨年：19
const NO_TS_LINE = '接着上一行的内容（没有时间戳）'

const src = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8')

// ---------------------------------------------------------------------------
// 二、splitLogLine：分段要准，认不出就整行当正文
// ---------------------------------------------------------------------------

test('splitLogLine：三档各自分对（含长度 8 / 14 / 19）', () => {
  const cases = [
    { line: TODAY_LINE, ts: '12:08:14', body: '节点「香港 01」已启动' },
    { line: YESTERDAY_LINE, ts: '10/24 23:59:59', body: '节点「香港 01」已停止' },
    { line: OLDER_LINE, ts: '2025/12/31 23:59:59', body: '去年的最后一行' },
  ]
  for (const c of cases) {
    const got = splitLogLine(c.line)
    assert.equal(got.ts, c.ts, `时间戳切错：${c.line}`)
    assert.equal(got.body, c.body, `正文切错：${c.line}`)
  }
  // 三档长度就是 8 / 14 / 19 —— 对齐宽度全从这三个数出发。
  assert.deepEqual(
    cases.map((c) => splitLogLine(c.line).ts.length),
    [8, 14, 19],
  )
})

test('splitLogLine：只有时间戳、没有正文的行也要分对', () => {
  assert.deepEqual(splitLogLine('12:08:14'), { ts: '12:08:14', body: '' })
  assert.deepEqual(splitLogLine('12:08:14 '), { ts: '12:08:14', body: '' })
})

test('splitLogLine：没有时间戳的行（续行 / 空行）安全返回：ts 空、body 是原行', () => {
  for (const line of [NO_TS_LINE, '', '   ', ' 带前导空格的续行', '「测试节点」已启动']) {
    const got = splitLogLine(line)
    assert.equal(got.ts, '', `这一行不该被切出时间戳：${JSON.stringify(line)}`)
    assert.equal(got.body, line, `认不出来时必须原样返回：${JSON.stringify(line)}`)
  }
  // 非字符串输入也不能抛（日志数组理论上都是字符串，但解析函数不该因此炸掉）。
  assert.deepEqual(splitLogLine(null), { ts: '', body: '' })
  assert.deepEqual(splitLogLine(undefined), { ts: '', body: '' })
})

test('splitLogLine：形状不对的绝不误切（宁可整行当正文）', () => {
  const nearMiss = [
    '12:08:14x 正文紧跟着时间戳', // 时间戳后面不是空格/行尾
    '12:8:14 位数不对',
    '2026-10-25 12:08:14 分隔符不是斜杠',
    '2026/10/25 12:08 缺秒',
    '2026/10/25 12:08:14.500 带毫秒（不是本程序写的格式）',
    '12345678 纯数字开头',
    '1/2 03:04:05 月日没补零',
    '12/08/14 三段斜杠但没有时刻',
  ]
  for (const line of nearMiss) {
    assert.equal(splitLogLine(line).ts, '', `误当成时间戳了：${line}`)
    assert.equal(splitLogLine(line).body, line)
  }
})

// ---------------------------------------------------------------------------
// 三、logIndentWidth：宽度由当前行集合决定
// ---------------------------------------------------------------------------

test('logIndentWidth：全是今天的行 → 9（8 + 1 个空格）', () => {
  assert.equal(logIndentWidth([TODAY_LINE, '12:00:00 另一行']), 9)
})

test('logIndentWidth：混进昨天的行 → 整批加宽到 15；混进跨年的 → 20', () => {
  assert.equal(logIndentWidth([TODAY_LINE, YESTERDAY_LINE]), 15)
  assert.equal(logIndentWidth([TODAY_LINE, YESTERDAY_LINE, OLDER_LINE]), 20)
  // 只有跨年的行也是 20（三档里最长的那档）。
  assert.equal(logIndentWidth([OLDER_LINE]), 20)
})

test('logIndentWidth：空数组 / 没有任何时间戳的行 → 0（不缩进）', () => {
  assert.equal(logIndentWidth([]), 0)
  assert.equal(logIndentWidth([NO_TS_LINE, '', '第二行续行']), 0)
  // 缺参数也不能抛（调用方可能先拿到 undefined）。
  assert.equal(logIndentWidth(undefined), 0)
  assert.equal(logIndentWidth(null), 0)
})

test('logIndentWidth：行集合洗牌后宽度不变（宽度只看"最长的那个"）', () => {
  const screen = [TODAY_LINE, YESTERDAY_LINE, NO_TS_LINE, OLDER_LINE, '12:00:00 又一行']
  const want = logIndentWidth(screen)
  assert.equal(want, 20, '前置条件：这批行里有跨年的时间戳')

  // 确定性的洗牌（不用随机数：失败要能原样复现）。用整段轮转 + 反转：
  // 它们都是真正的置换（每一项都还在），不会像取模那样重复取到同一项。
  for (let step = 0; step < screen.length; step++) {
    const rotated = screen.map((_, i) => screen[(i + step) % screen.length])
    assert.deepEqual([...rotated].sort(), [...screen].sort(), '前置条件：轮转必须还是这批行')
    assert.equal(logIndentWidth(rotated), want, `轮转 ${step} 之后宽度变了：${rotated}`)
  }
  assert.equal(logIndentWidth([...screen].reverse()), want)
})

test('宽度变化只影响缩进列，不影响正文内容', () => {
  const todayOnly = [TODAY_LINE, '12:00:00 又一行']
  const mixed = [TODAY_LINE, YESTERDAY_LINE, OLDER_LINE, '12:00:00 又一行']

  assert.equal(logIndentWidth(todayOnly), 9)
  assert.equal(logIndentWidth(mixed), 20, '混排后整批加宽')

  // 两种行集合里都出现的那两行：拆出来的 ts / body 必须逐字节相同 ——
  // 宽度只能改变"从第几列开始"，不能反过来改内容（否则复制出来的就不是原行）。
  const model = (lines) => new Map(lines.map((l) => [l, splitLogLine(l)]))
  const a = model(todayOnly)
  const b = model(mixed)
  for (const line of todayOnly) {
    assert.deepEqual(a.get(line), b.get(line), `宽度变了，这两段也跟着变了：${line}`)
    assert.deepEqual(Object.keys(a.get(line)), ['ts', 'body'], '拆分结果里不该混进宽度')
  }
  // 整个集合里每一行都仍然满足"拼回原行"。
  for (const line of mixed) {
    const { ts, body } = splitLogLine(line)
    assert.equal(ts + (ts ? ' ' : '') + body, line, `正文内容变了（只该动缩进列）：${line}`)
  }
})

// ---------------------------------------------------------------------------
// 四、复制：拼回去必须还是原行
// ---------------------------------------------------------------------------

test('拼回来还是原行：复制/框选出来的文本不会变样', () => {
  // 后端写出来的每一行都是 "时间戳 + 1 个空格 + 正文"（正文可以为空，
  // 于是行尾就是那个空格）—— 下面这些就是它能写出的全部形态。
  const lines = [TODAY_LINE, YESTERDAY_LINE, OLDER_LINE, '12:08:14 ', NO_TS_LINE, '']
  for (const line of lines) {
    const { ts, body } = splitLogLine(line)
    // 界面渲染的是"ts + 1 个空格" + body（见模板与 styles.css 的 .cp-log-ts），
    // 把这两段拼起来必须与原始行逐字节相同 —— 否则用户框选复制出来的就不是原行。
    assert.equal(ts + (ts ? ' ' : '') + body, line, `拼不回原行：${JSON.stringify(line)}`)
  }

  // 只有时间戳、连分隔空格都没有的行（后端写不出这种行：它至少会留下那个空格）：
  // 拆出来是 ts + 空正文，渲染时会补上那个分隔空格。这是本方案唯一的"多一个字符"
  // 情形，且只可能来自外部拼出来的文本，不影响程序自己写的日志。
  assert.deepEqual(splitLogLine('12:08:14'), { ts: '12:08:14', body: '' })

  // 旧版后端把时间戳补到固定宽度（4 个空格）时留下的行：多出来的空白留在正文里，
  // 所以照样能拼回原行（界面显示时正文略微靠右，但复制出来的文本没变）。
  const legacy = '12:08:14    节点「香港 01」已启动'
  const parts = splitLogLine(legacy)
  assert.deepEqual(parts, { ts: '12:08:14', body: '   节点「香港 01」已启动' })
  assert.equal(parts.ts + ' ' + parts.body, legacy)
})

// ---------------------------------------------------------------------------
// 五、"同一屏里正文起始列相同"：按 styles.css 的实际契约建模
// ---------------------------------------------------------------------------

test('同一屏里两行正文起始列相同（三档混排）', () => {
  const screen = [TODAY_LINE, YESTERDAY_LINE, OLDER_LINE, NO_TS_LINE]
  const indent = logIndentWidth(screen)
  assert.equal(indent, 20)

  // 【这条结论是怎么推出来的】三件事合起来才让"正文起始列一致"成立：
  //   1. 模板把时间戳放进 .cp-log-ts（后一个用例钉住模板）；
  //   2. styles.css 里 .cp-log-ts 的宽度**恰好等于** --cp-log-indent，
  //      而不是时间戳自身的长度（后一个用例钉住 CSS）；
  //   3. 容器把 --cp-log-indent 设成 logIndentWidth(这一屏的行) + 'ch'。
  // 于是正文的起始列只由这个变量决定，与这一行的时间戳多长无关：
  //   有时间戳的行 → 正文从 indent 列开始；
  //   没有时间戳的行 → 不渲染时间戳段，从第 0 列开始（那种行本来就是正文/续行）。
  const bodyColumn = (line) => (splitLogLine(line).ts ? indent : 0)

  const stamped = screen.filter((l) => splitLogLine(l).ts)
  const columns = stamped.map(bodyColumn)
  assert.equal(new Set(columns).size, 1, `同一屏里正文起始列不一致：${columns.join(' / ')}`)
  assert.equal(columns[0], indent)

  // 而且每行时间戳与正文之间至少留了 1 列空白（这就是那个 "+1"）。
  for (const line of stamped) {
    const { ts } = splitLogLine(line)
    assert.ok(indent > ts.length, `时间戳与正文之间没有空隙：${line}`)
  }
})

test('styles.css：对齐宽度只由变量决定，没有再写死列数', () => {
  const css = src('../src/styles.css')

  // 【为什么带上前瞻】styles.css 里 .cp-logs-line 出现在两处：一处是"可选中文本"的
  // 基础样式，一处才是悬挂缩进。不带条件的正则匹配到的是前一处，断言就会指向错的东西。
  const shared = css.match(/\.cp-logs-line\s*\{(?=[^}]*--cp-log-indent)([^}]*)\}/)
  assert.ok(shared, 'styles.css 里找不到 .cp-logs-line 的悬挂缩进规则')
  assert.match(shared[1], /padding-left:\s*var\(--cp-log-indent/, '悬挂缩进必须用变量')
  assert.match(
    shared[1],
    /text-indent:\s*calc\(\s*-1\s*\*\s*var\(--cp-log-indent/,
    '负 text-indent 必须用同一个变量',
  )
  // 写死的列数必须一个都不剩：把两个允许的兜底值（变量缺省时的 0ch）摘掉之后，
  // 规则里不该再出现任何 "数字 + ch"。
  const withoutFallback = shared[1].replace(/var\(--cp-log-indent,\s*0ch\)/g, 'var(--cp-log-indent)')
  assert.doesNotMatch(
    withoutFallback,
    /\d+(\.\d+)?ch/,
    `共享规则里不该再有写死的 ch 宽度：${shared[1]}`,
  )

  const tsRule = css.match(/\.cp-log-ts\s*\{([^}]*)\}/)
  assert.ok(tsRule, 'styles.css 里找不到 .cp-log-ts 规则')
  assert.match(tsRule[1], /display:\s*inline-block/, '时间戳段必须是 inline-block 才能定宽')
  assert.match(
    tsRule[1],
    /width:\s*var\(--cp-log-indent/,
    '时间戳段的宽度必须等于对齐变量（否则正文列会随它自己的长度漂移）',
  )
  assert.match(tsRule[1], /text-indent:\s*0/, 'text-indent 是继承的，inline-block 里必须归零')
})

test('两个日志视图的模板：容器下发变量，且时间戳段与正文段之间不留空白字符', () => {
  // 现在只剩底部面板的日志页（用户日志 / 网络日志两个页签共用同一段模板）：
  // 顶栏那个"眼睛图标 + 日志抽屉"是遗留入口，已随组件一起删掉。
  for (const file of ['../src/components/BottomPanel.vue']) {
    const vue = src(file)
    assert.match(vue, /--cp-log-indent/, `${file} 没有把对齐宽度用 CSS 变量下发`)
    assert.match(vue, /class="cp-log-ts"/, `${file} 里没有时间戳段`)
    assert.match(vue, /class="cp-log-body"/, `${file} 里没有正文段`)
    // 这层是 white-space: pre-wrap：两个 span 之间若有一个换行/空格，
    // 正文就会整体右移一列，"正文起始列一致"当场失效。
    assert.match(
      vue,
      /<\/span><span class="cp-log-body">/,
      `${file} 里时间戳段与正文段之间出现了空白字符`,
    )
    // 复制走的仍是原始行：两个视图的复制都不该用拆分后的两段拼。
    assert.doesNotMatch(
      vue,
      /(copyText|copyShown)\([^)]*\brows\b/,
      `${file} 的复制不能用拆分后的两段`,
    )
  }
})
