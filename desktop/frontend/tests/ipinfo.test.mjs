/**
 * 「我的 IP 信息」渐进轮询规则的验证脚本（node --test）。
 *
 * 【要盯住的因果链】用户进面板后，界面必须**在拿到可用结果（或明确失败）之前
 * 一直拉**。上一版的规则是"固定 6 次 × 1 秒"：三个源里最慢的那个只要在这约
 * 6 秒窗口之后才回来（走一层代理时很常见），界面就停在中间态 ——
 * 用户在真机上看到的就是"我的 IP 信息一直加载不出来"。
 *
 * 这里测的是**真实的 src/ipinfo.js**（组件 loadInfoProgressive 用的就是它），
 * 不是复制一份规则来测。跑法：cd desktop/frontend && npm test
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

const modUrl = new URL('../src/ipinfo.js', import.meta.url).href
const {
  IPINFO_POLL_TOTAL_MS,
  IPINFO_LOCATION_GRACE_MS,
  IPINFO_MAX_POLLS,
  IPINFO_POLL_INTERVALS,
  pollIntervalMs,
  shouldPollIPInfo,
} = await import(modUrl)

const sfcPath = fileURLToPath(new URL('../src/components/bottom/SiteTestView.vue', import.meta.url))
const sfc = readFileSync(sfcPath, 'utf8')

/** 后端真实快照的几种形态（字段与 app.IPInfo 一致）。 */
const shell = {} // 刚挂载：后台那轮还没回来
const ipOnly = { ip: '27.187.130.163' } // 中间态：IP 已有、详情还在路上
const full = { ip: '27.187.130.163', lat: '38.0414', lon: '114.4786', city: '保定' }
const failed = { err: '没有可用的公网 IP' }

/**
 * 按 ipinfo.js 的规则把轮询**算**一遍（不真的等）。
 *
 * 时间线上写"到第几毫秒变成什么快照"，每次拉取按当次时刻取那一刻的快照 ——
 * 与后端"缓存里始终是最新的一轮结论"是同一个语义。
 *
 * 【记录顺序要和生产代码一致】组件每次都真的会拉（`await loadInfo()`），
 * 判定只是决定**还要不要有下一次**。所以这里先把当次拉取记下来，再看停不停 ——
 * 反过来的写法会把"收手那一次拿到的值"整条丢掉（那恰恰是最关键的一次）。
 *
 * 返回每次真正发生的拉取（时刻 + 拿到的快照）与收手时刻。
 */
function simulate(timeline) {
  const at = (ms) => {
    let current = shell
    for (const step of timeline) {
      if (ms < step.from) break
      current = step.info
    }
    return current
  }
  const polls = []
  let elapsed = 0
  let attempts = 0
  for (let guard = 0; guard < 500; guard++) {
    elapsed += pollIntervalMs(attempts)
    attempts += 1
    const info = at(elapsed)
    polls.push({ at: elapsed, info })
    if (!shouldPollIPInfo({ info, elapsedMs: elapsed, attempts })) break
  }
  return { polls, attempts, duration: elapsed }
}

// ---------------------------------------------------------------------------
// 一、什么时候该停
// ---------------------------------------------------------------------------

test('还没拿到 IP：继续拉（不能空着等 300 秒倒计时）', () => {
  assert.equal(shouldPollIPInfo({ info: shell, elapsedMs: 0, attempts: 1 }), true)
  assert.equal(shouldPollIPInfo({ info: {}, elapsedMs: 1200, attempts: 3 }), true)
})

test('只有 IP、没有地区：还要继续拉（详情后到，但得有人去拿）', () => {
  assert.equal(shouldPollIPInfo({ info: ipOnly, elapsedMs: 300, attempts: 2 }), true)
  assert.equal(
    shouldPollIPInfo({ info: ipOnly, elapsedMs: IPINFO_LOCATION_GRACE_MS - 1, attempts: 9 }),
    true,
    '宽限期内必须继续 —— 这正是"IP 先出来、详情后到"能兑现的原因',
  )
})

test('详情宽限用完就收手：IP 留着，不为几列地区把轮询拖满 30 秒', () => {
  assert.equal(shouldPollIPInfo({ info: ipOnly, elapsedMs: IPINFO_LOCATION_GRACE_MS, attempts: 9 }), false)
})

test('IP 与详情都到位：停', () => {
  assert.equal(shouldPollIPInfo({ info: full, elapsedMs: 3900, attempts: 5 }), false)
})

test('明确失败：立刻停，并把文案留在界面上（不是一片空白）', () => {
  assert.equal(shouldPollIPInfo({ info: failed, elapsedMs: 100, attempts: 1 }), false)
  assert.equal(shouldPollIPInfo({ info: failed, elapsedMs: 9000, attempts: 9 }), false)
})

test('没拿到 IP 时也有总时长上限：到点就停，不会无限轮询', () => {
  assert.equal(shouldPollIPInfo({ info: shell, elapsedMs: IPINFO_POLL_TOTAL_MS - 1, attempts: 20 }), true)
  assert.equal(shouldPollIPInfo({ info: shell, elapsedMs: IPINFO_POLL_TOTAL_MS, attempts: 21 }), false)
  assert.ok(IPINFO_POLL_TOTAL_MS <= 60000, '总时长上限不该长到让人以为卡死')
})

test('单轮次数有保险丝（上限之外一律停）', () => {
  assert.equal(shouldPollIPInfo({ info: shell, elapsedMs: 0, attempts: IPINFO_MAX_POLLS }), false)
})

// ---------------------------------------------------------------------------
// 二、时间表本身
// ---------------------------------------------------------------------------

test('轮询总时长足以覆盖「最慢的源 + 详情」（后端最坏约 2.5s + 5s）', () => {
  const worstCaseBackend = 2500 + 5000
  assert.ok(
    IPINFO_POLL_TOTAL_MS >= worstCaseBackend * 2,
    `总时长上限 ${IPINFO_POLL_TOTAL_MS}ms 对后端最坏 ${worstCaseBackend}ms 余量太少`,
  )
})

test('第一次拉取要快：后端第一个源实测 ~200ms 就有值，等满 1 秒就是白白空白', () => {
  assert.ok(pollIntervalMs(0) <= 300, `第一次间隔 ${pollIntervalMs(0)}ms 太长`)
  assert.ok(pollIntervalMs(0) + pollIntervalMs(1) <= 1000, '前两次加起来不该超过 1 秒')
})

test('时间表铺满总等待窗口：任何时刻慢源回来都有下一次拉取去接', () => {
  // 把时间表加到最后一次：必须盖过总时长上限。否则"最慢的源"回来时
  // 已经没有人再去拉了 —— 这正是旧实现（6 次 × 1 秒）的形态。
  let acc = 0
  for (const ms of IPINFO_POLL_INTERVALS) acc += ms
  assert.ok(acc >= IPINFO_POLL_TOTAL_MS, `时间表只铺了 ${acc}ms，盖不住 ${IPINFO_POLL_TOTAL_MS}ms 窗口`)
  // 保险丝（单轮次数）必须离正常路径足够远：正常路径由"总时长"收口，
  // 一旦是它先停，说明时间表算错了。
  assert.ok(IPINFO_MAX_POLLS > IPINFO_POLL_INTERVALS.length, '单轮次数上限不该成为正常路径的边界')
})

test('时间表单调不减，且超出表长后按最后一档继续', () => {
  for (let i = 1; i < IPINFO_POLL_INTERVALS.length; i++) {
    assert.ok(IPINFO_POLL_INTERVALS[i] >= IPINFO_POLL_INTERVALS[i - 1], '间隔不该变密')
  }
  const last = IPINFO_POLL_INTERVALS[IPINFO_POLL_INTERVALS.length - 1]
  assert.equal(pollIntervalMs(IPINFO_POLL_INTERVALS.length + 5), last)
  assert.equal(pollIntervalMs(-1), IPINFO_POLL_INTERVALS[0], '异常入参也要给一个合法间隔')
})

// ---------------------------------------------------------------------------
// 三、按真机时序演一遍（本次真实网络探针实测的时刻）
// ---------------------------------------------------------------------------

// 探针：T+501ms 第一次拿到 IP；T+2.002s 三个源收齐并带上详情。
const REAL_TIMELINE = [
  { from: 0, info: shell },
  { from: 500, info: ipOnly },
  { from: 2000, info: full },
]

test('真机时序：IP 先被拉到，详情随后也被拉到（两段都不落空）', () => {
  const { polls, duration } = simulate(REAL_TIMELINE)
  const firstWithIP = polls.find((p) => p.info.ip)
  const firstWithDetail = polls.find((p) => p.info.lat)

  assert.ok(firstWithIP, 'IP 到了就该被拉到（否则界面一直空着）')
  // 后端在 ~500ms 给出 IP；按时间表第一次/第二次拉取就该拿到它。
  // （组件挂载时还会先直接拉一次，所以真机上的首次可见只会更早。）
  assert.ok(firstWithIP.at <= 1500, `第一次拿到 IP 的时刻 ${firstWithIP.at}ms 太晚`)
  assert.ok(firstWithDetail, '详情到了也该被拉到（否则地区那几列永远是 —）')
  assert.ok(firstWithDetail.at >= 2000, '详情不可能在它到达之前就被拿到')
  assert.ok(duration < IPINFO_POLL_TOTAL_MS, `拿到完整数据后就该停，实际跑了 ${duration}ms`)
})

test('只有最慢的源成功（1.8 秒才回来）：不会在它回来之前收手', () => {
  const { polls } = simulate([
    { from: 0, info: shell },
    { from: 1800, info: full },
  ])
  assert.ok(polls.some((p) => p.info.ip), '慢源回来后必须有一次拉取把 IP 拿到')
  // 旧实现（6 次 × 1 秒）的窗口在这里也够，但把慢源挪到 6 秒之后就不够了 ——
  // 下一条用纯计算把那个形态钉死。
})

test('慢源 9 秒后才回来（远超旧实现的 6 秒窗口）：仍然能拿到', () => {
  const { polls } = simulate([
    { from: 0, info: shell },
    { from: 9000, info: full },
  ])
  const got = polls.find((p) => p.info.ip)
  assert.ok(got, '旧实现的 6 秒窗口会漏掉这个源，现在必须还能拿到')
  assert.ok(got.at >= 9000, '拿到它的时刻不可能早于它到达')
})

test('三个源全失败：拿到文案就停，不会空转到上限', () => {
  const { duration } = simulate([{ from: 0, info: failed }])
  assert.ok(duration < 2000, `明确失败后应立即收手，实际 ${duration}ms`)
})

test('连 IP 都一直拿不到：会一直拉到总时长上限才收手（不无限轮询）', () => {
  const { duration, attempts } = simulate([{ from: 0, info: shell }])
  assert.ok(duration >= IPINFO_POLL_TOTAL_MS - 1, `应当拉到上限附近，实际 ${duration}ms`)
  assert.ok(duration <= IPINFO_POLL_TOTAL_MS + 2000, `不该远超上限，实际 ${duration}ms（${attempts} 次）`)
})

test('只有 IP、详情始终不来：最多等满地区宽限就收手（不会拖满 30 秒）', () => {
  const { duration } = simulate([{ from: 0, info: ipOnly }])
  assert.ok(duration >= IPINFO_LOCATION_GRACE_MS, '宽限期内应当继续等详情')
  assert.ok(
    duration <= IPINFO_LOCATION_GRACE_MS + 3000,
    `宽限用完就该收手，实际 ${duration}ms`,
  )
})

// ---------------------------------------------------------------------------
// 四、组件必须真的用这套规则（钉住"被改回固定次数"这类回归）
// ---------------------------------------------------------------------------

test('组件的渐进拉取用 ipinfo.js 的规则，而不是写死的轮询次数', () => {
  assert.match(sfc, /from '\.\.\/\.\.\/ipinfo\.js'/, '组件必须 import 这套规则')
  assert.match(sfc, /shouldPollIPInfo\(/, '组件必须按规则判断要不要继续拉')
  assert.match(sfc, /pollIntervalMs\(/, '组件必须按时间表决定下一次隔多久')
  assert.doesNotMatch(
    sfc,
    /for\s*\(\s*let\s+i\s*=\s*0\s*;\s*i\s*<\s*\d+\s*;/,
    '渐进拉取不该再写死次数（上一版 6 次 × 1 秒就是这次故障的成因）',
  )
  // 传给判定函数的形状也要对：它依赖 info / elapsedMs / attempts 三个
  const call = sfc.match(/shouldPollIPInfo\(\s*\{([\s\S]*?)\}\s*\)/)
  assert.ok(call, '组件里应当有一次 shouldPollIPInfo({…}) 调用')
  const args = call[1]
  assert.match(args, /info:/, '必须把当前快照传进去')
  assert.match(args, /elapsedMs:/, '必须把已过去的时间传进去（总时长上限靠它）')
  assert.match(args, /attempts/, '必须把已拉次数传进去（保险丝靠它）')
})

test('api.js 里 GetIPInfo 的绑定名与 Go 侧一致', () => {
  const api = readFileSync(fileURLToPath(new URL('../src/api.js', import.meta.url)), 'utf8')
  assert.match(api, /getIPInfo:\s*\(\)\s*=>\s*call\('GetIPInfo'\)/)
})

// ---------------------------------------------------------------------------
// 五、真定时器跑一遍（确认时间表在真实事件循环里也是这个行为）
// ---------------------------------------------------------------------------

test('真定时器：IP 500ms 到、详情 2s 到 → 两段都被拉到，且不到 30 秒就收手', async () => {
  const start = Date.now()
  const polls = []
  let attempts = 0
  for (;;) {
    const wait = pollIntervalMs(attempts)
    if (wait > 0) await new Promise((r) => setTimeout(r, wait))
    attempts += 1
    const elapsedMs = Date.now() - start
    const info = elapsedMs >= 2000 ? full : elapsedMs >= 500 ? ipOnly : shell
    polls.push({ at: elapsedMs, info })
    if (attempts > IPINFO_MAX_POLLS) throw new Error('轮询没有停下来')
    if (!shouldPollIPInfo({ info, elapsedMs, attempts })) break
  }
  assert.ok(polls.some((p) => p.info.ip), 'IP 要被拉到')
  assert.ok(polls.some((p) => p.info.lat), '详情要被拉到')
  assert.ok(Date.now() - start < IPINFO_POLL_TOTAL_MS, '拿到数据后应当立刻收手')
})
