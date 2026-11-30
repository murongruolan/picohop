/**
 * 「我的 IP 信息」首次进入面板时的渐进轮询规则（纯判定，不碰 Vue / 不碰网络）。
 *
 * 【为什么单独一个模块】这段逻辑是"要不要再拉一次"的**全部**决策，
 * 而它历史上出过一次真实故障：固定只轮询 6 次（每次先等 1 秒），
 * 于是窗口只有约 6 秒 —— 只要三个源里最慢的那个在这之后才回来（真实网络上很常见），
 * 面板就停在"只有 IP、没有地区"甚至空白的中间态上，一直等到 300 秒倒计时，
 * 用户看到的就是"我的 IP 信息一直加载不出来"。
 * 决策留在组件里就只能靠肉眼看，抽成纯函数才能被用例钉死（见 tests/ipinfo.test.mjs）。
 *
 * 这里只回答两个问题：
 *   1. 还要不要继续拉？（shouldPollIPInfo）
 *   2. 下一次隔多久拉？（pollIntervalMs）
 *
 * 另外还回答第三组问题：**什么时候显示骨架条**（skeletonRowIds / IPINFO_SKELETON_ROWS）——
 * 它和上面两条是同一个组件、同一份快照、同一批字段，放一起才不会各说各话；
 * 界面只按这里的结论渲染，判定不再散在模板的 v-if 里。
 */

let countryNames

export function countryDisplayName(code) {
  const country = code?.trim()
  if (!country) return ''
  try {
    countryNames ??= new Intl.DisplayNames(['zh-CN'], { type: 'region' })
    return countryNames.of(country) || country
  } catch {
    return country
  }
}

export function exitLocationTooltip(location) {
  if (location?.pending) return '正在查询地区…'
  if (location?.error) return location.error
  const country = countryDisplayName(location?.country)
  const city = location?.city?.trim()
  return [country ? `国家：${country}` : '未获取到国家', city ? `城市：${city}` : '未获取到城市'].join(' · ')
}

/** 渐进轮询的**总时长上限**（从挂载那一刻算起）。
 *
 * 【为什么必须有上限】"直到拿到数据才停"如果没有上界，一个全部超时的网络
 * 会让这个计时器一直转下去。30 秒足够覆盖最坏情况：三个源各自 2.5 秒预算
 * （并行，所以约 2.5 秒）+ 详情 5 秒预算 ≈ 8 秒，留了将近四倍余量。 */
export const IPINFO_POLL_TOTAL_MS = 30000

/** 拿到 IP 之后还愿意为了"地区/经纬度"多等多久。
 *
 * 【为什么不是一直等】详情接口（ipinfo.io）在国内网络下可能始终不通。
 * 那种情况下 IP 早就该显示了，不该为了几列地区把轮询拖满 30 秒 ——
 * 等满这一段就收手，把 IP 留在界面上。 */
export const IPINFO_LOCATION_GRACE_MS = 8000

/** 单轮轮询的最多次数（保险丝，正常情况下总时长上限先生效）。
 *
 * 【为什么要它、又为什么给这么大】"单轮次数"和"总时长"是两把不同的尺子：
 * 前者的作用是拦住"时间表被改错导致空转"，不该成为正常路径的边界。
 * 这张时间表加满约 31.7 秒，正好铺满 IPINFO_POLL_TOTAL_MS（30 秒），
 * 所以 60 次这个上限离正常路径很远 —— 一旦它生效，说明时间表算错了。 */
export const IPINFO_MAX_POLLS = 60

/** 两次拉取之间的等待（毫秒），从第一次到最后一次。
 *
 * 【为什么前面这么密】后端是"立刻返回此刻的最佳答案 + 后台取证"，
 * 而取证的第一个源本机实测 ~200ms 就答了 —— 第一次等 1 秒才去看，
 * 等于白让界面空将近一秒（这正是用户抱怨"加载不出来"的那段时间）。
 * 前几次 120/300ms 把"第一时间有值"兑现，之后逐档放稀到 1.5 秒。
 *
 * 【为什么不是一路放到 3 秒】放稀太多会让"拿到第一个源之后、结论被修正之前"
 * 的这段时间看起来像卡住：真机实测里 IP 可能先由 ip3322 给出、随后被
 * "三个源一致"改成同一个值的另一次结论（chosenBy 从 ip3322 变成 ip138），
 * 详情也在中途才回来。1.5 秒一档既能保证这几段都看得到，也不至于把三个源打一串
 * （每一轮取证本身有 30 秒最小触发间隔兜底）。
 *
 * 【为什么这张表要铺满 30 秒】它不是"前几次探一探"，而是**整个等待窗口**：
 * 三个源并行、每个 2.5 秒预算，收齐后详情最多再 5 秒 —— 最坏约 8 秒；
 * 而"最慢的源恰好在旧窗口（6 秒）之后才回来"正是这次故障的形态。
 * 表要一直铺到总时长上限，任何时刻慢源回来都有下一次拉取去接。
 * // 累加（秒）：0.12 0.42 1.22 2.42 3.92 5.42 6.92 8.42 9.92 11.42 … 35.42
 * // （末几次会跨过 30 秒的收手上限，那些时刻不会再拉 —— 表本身盖得住即可） */
export const IPINFO_POLL_INTERVALS = [120, 300, 800, 1200, 1500, 1500, 1500, 1500,
  1500, 1500, 1500, 1500, 1500, 1500, 1500, 1500, 1500, 1500, 1500, 1500, 1500,
  1500, 1500, 1500, 1500, 1500]

/**
 * 第 n 次轮询前该等多久（n 从 0 开始；超出表长就按最后一档）。
 *
 * @param {number} attempt 第几次轮询（0 起）
 * @returns {number} 毫秒
 */
export function pollIntervalMs(attempt) {
  const i = Math.max(0, Math.floor(attempt) || 0)
  const table = IPINFO_POLL_INTERVALS
  return table[Math.min(i, table.length - 1)]
}

/**
 * 还要不要继续拉？
 *
 * 判定顺序就是"什么情况下可以停"的优先级：
 *
 *   1. 后端明确报错（`err`）→ 停。这既包括"三个源全失败"（后端会写成
 *      "没有可用的公网 IP"），也包括 RPC 本身失败（api.js 会把异常写进 err）。
 *      此时再拉也不会变，界面已经有一句人能看懂的原因。
 *   2. IP 和详情都到位 → 停（这一轮已经完整）。
 *   3. IP 到位、只差详情 → 在"地区宽限"内继续等（宽限从挂载算起）；
 *      宽限用完就停，把 IP 留在界面上。
 *   4. 连 IP 都还没有 → 只要没到总时长上限就继续拉。
 *
 * 【为什么 3 和 4 不能合成一句"有 IP 就停"】后端在"第一轮源答完但 IP 可能会被
 * 修正、详情还在路上"时会先把中间态发出来，这时界面上的 IP 可能是**暂时**的。
 * 立刻停手会让面板停在中间态上 —— 正是这次要修的毛病。
 *
 * @param {{info?: object|null, elapsedMs?: number, attempts?: number}} s
 *   info：当前快照（后端 IPInfo）；elapsedMs：距挂载过了多久；
 *   attempts：已经拉过几次。
 * @returns {boolean} true = 还要继续拉
 */
export function shouldPollIPInfo(s) {
  const info = s?.info || {}
  const elapsed = Number(s?.elapsedMs) || 0
  const attempts = Number(s?.attempts) || 0

  if (attempts >= IPINFO_MAX_POLLS) return false
  if (info.err) return false

  const hasIP = !!info.ip
  const hasLocation = !!info.lat && !!info.lon
  if (hasIP && hasLocation) return false
  if (hasIP) return elapsed < IPINFO_LOCATION_GRACE_MS

  return elapsed < IPINFO_POLL_TOTAL_MS
}

// ---------------------------------------------------------------------------
// 骨架屏：这一块"现在该显示骨架条，还是该显示真值/—"
// ---------------------------------------------------------------------------

/**
 * 「我的 IP 信息」里需要骨架条覆盖的行，顺序 = 界面从上到下的真实顺序
 * （见 SiteTestView.vue 的模板；测试会核对两边的顺序一致）。
 *
 * 【为什么连宽度分档也放这里】需求是"每条骨架条的宽度要贴近该字段真实内容的宽度"。
 * 分档写进模板样式表里就没人能测了：JS 这边只交出档位名（见下），
 * 具体像素由样式按档位给，于是"哪个字段用哪档"能被用例钉死。
 *
 * label 是给骨架行用的可见标签（与真值行完全同一套词）：标签这一列本来就
 * 不加载，把它一起灰掉等于凭空多闪一次。
 *
 * band 分三档，按"真实内容大概多宽"分，不是按字段名长短：
 *   short —— IP、自治域：定长或很短；
 *   mid   —— 国家名（中文）、时区：中等；
 *   long  —— 位置（城市 · 省份）、组织（形如 "AS4134 CHINANET BACKBONE"）：最宽。
 */
export const IPINFO_SKELETON_ROWS = [
  { id: 'country', label: '', band: 'short' },
  { id: 'countryName', label: '', band: 'mid' },
  { id: 'ip', label: 'IP', band: 'short' },
  { id: 'location', label: '位置', band: 'long' },
  { id: 'org', label: '组织', band: 'long' },
  { id: 'asn', label: '自治域', band: 'short' },
  { id: 'timezone', label: '时区', band: 'mid' },
  { id: 'coords', label: '经纬度', band: 'mid' },
]

/**
 * 这一块现在该不该用骨架屏？（纯函数）
 *
 * 【为什么用骨架而不是转圈的 spinner】右侧这一栏最宽 360px、窄了只有 250px，
 * 里面是 8 行「标签 + 值」。一个转圈图标占的地方不小，却对不上任何一行 ——
 * 它只说明"在忙"，不说明"这里将会有哪几行、各多宽"。
 * 骨架条占的是**每一行真实所在的位置**，所以值一到就直接落进原格子，观感是"填上"，
 * 而不是"换一个界面"。
 *
 * 【为什么必须分"还没 IP"和"IP 到、详情未到"两段】后端是"立刻返回此刻的最佳答案
 * + 后台取证"（见 internal/app/ipinfo.go 的 onProgress）：IP 通常 0.1–0.5 秒就来，
 * 详情（国家/城市/经纬度/时区）大概 2 秒才补齐，最晚 30 秒收手。
 * 如果整块一起等到详情到位，那 0.1–2 秒里界面明明已经有 IP 了却还是一条空条 ——
 * 使用者要的渐进观感正是**先把 IP 落下来、其余继续骨架**。
 *
 * 【为什么有 err 就一根骨架都不留】后端给了 err 说明这一轮**已经结束**（三个源全失败
 * 或 RPC 失败）：不会再有值落进来，骨架条只会让人一直等。这时该显示的是一句
 * 人能看懂的原因。同理，详情失败时后端会把原因写进 detailErr（IP 已经有了、
 * 详情确定拿不到了）—— 那也是"结束了"，缺的字段给 `—`，不能永远骨架。
 *
 * @param {object|null|undefined} info 后端快照（app.IPInfo 的形状）
 * @returns {string[]} 该显示骨架条的字段 id（可能为空数组）
 */
export function skeletonRowIds(info) {
  const it = info || {}
  if (it.err) return []
  // 有 IP 就说明"取证"这一段完成了：IP 显示真值，其余等详情 —— 只把详情那几行留成骨架。
  // 用国家/城市的实际形态判断"详情到了"，而不是只看某个布尔：
  // 详情失败时后端给的是 detailErr（字段留空），也会落进这里。
  const hasDetail = !!(it.city || it.region || it.country || it.timezone || it.detailErr)
  if (it.ip && hasDetail) return []
  return IPINFO_SKELETON_ROWS.filter((r) => (it.ip ? r.id !== 'ip' : true)).map((r) => r.id)
}
