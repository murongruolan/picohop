/**
 * 「协议标签会不会被切」的**规则清单检查器**（纯函数 + 一个小型 CSS 级联模型，无 DOM）。
 *
 * 【为什么需要它，以及为什么不能只写"类名存在"】
 * 使用者实报：列表「类型」列里的 `SOCKS5` 显示成 `SOCKS`（最后一个字被切）。
 * 真机取证（WebView2 + CDP，量 `getBoundingClientRect` / `Range.getClientRects` /
 * computed 样式）把根因钉在两条互相叠加的规则上：
 *
 *   1. **标签格被树形缩进占位挤窄**：Element Plus 的树形模式会给第一个自定义列插入
 *      `<span class="el-table__indent" style="padding-left:16px">` 与
 *      `<span class="el-table__placeholder">`（库样式 `width:20px`）。
 *      这两个盒子在 `.cell` 这个 flex 容器里参与排版，把"类型"这一格的内容区从 75px
 *      压到只剩 44.33px 给标签，而标签自己有 `white-space:nowrap`，不会换行、只会溢出，
 *      于是被 `.cell` 的 `overflow:hidden` 从右端切掉。
 *   2. **标签是 flex 项、默认可收缩**：`flex-shrink:1` 让它在空间不够时被压扁，
 *      但 flex 只压"盒子"、不重排已经按 nowrap 排好的文字，视觉上就是"最后一个字少一截"。
 *
 * 这两条只要有一条被改回去，缺陷就会重现，而且**不会报任何错**（只会画歪）。
 * 所以这里把相关 CSS 规则变成可断言的清单：多一条、少一条、改一个值都会红。
 *
 * 【为什么自己写一个小级联模型而不是用 jsdom】项目里没有 jsdom，也不该为一条样式断言
 * 引一个 DOM 实现（引进来就要处理 layout，而 jsdom 根本不做 layout —— 照样量不出宽度）。
 * 这里只需要"哪条声明最终生效"这一点算术：`!important` > 特异性 > 源码顺序。
 */

/** 从 .vue / .css 文本里取出 `<style>` 段（没有 style 标签时按整段 CSS 处理）。 */
export function styleBlocksOf(source) {
  const src = String(source)
  const out = []
  const re = /<style[^>]*>([\s\S]*?)<\/style>/g
  let m
  while ((m = re.exec(src))) out.push(m[1])
  return out.length ? out : [src]
}

/** 去掉 CSS 注释（注释里常引用别处的选择器原文，不剥掉会配对出假规则）。 */
export function stripComments(cssText) {
  return String(cssText).replace(/\/\*[\s\S]*?\*\//g, '')
}

/**
 * 把 CSS 文本拆成规则清单（只处理一层花括号；本项目没有嵌套规则）。
 * @returns {Array<{selector:string, decls:Record<string,{value:string,important:boolean}>, order:number}>}
 */
export function parseRules(cssText) {
  const src = stripComments(cssText)
  const rules = []
  const re = /([^{}]+)\{([^{}]*)\}/g
  let m
  let order = 0
  while ((m = re.exec(src))) {
    const selector = m[1].trim()
    if (!selector || selector.startsWith('@')) continue
    const decls = {}
    for (const part of m[2].split(';')) {
      const i = part.indexOf(':')
      if (i < 0) continue
      const prop = part.slice(0, i).trim().toLowerCase()
      let value = part.slice(i + 1).trim()
      if (!prop || !value) continue
      const important = /!\s*important$/i.test(value)
      if (important) value = value.replace(/!\s*important$/i, '').trim()
      decls[prop] = { value, important }
    }
    rules.push({ selector, decls, order: order++ })
  }
  return rules
}

/**
 * 把一个选择器（取逗号分隔里的某一段）算成特异性 [id, class, type]。
 *
 * 支持本项目的写法：`.cp-table-wrap`、`td.cp-tag-cell`、`tr.cp-row-hover > td.el-table__cell`、
 * `:deep(...)`（当作后面的类算）、`html.dark`；不支持伪类里的复杂参数（本项目没用到）。
 */
export function specificityOf(selector) {
  let s = selector
    .replace(/:deep\(([^)]*)\)/g, ' $1 ')
    .replace(/:global\(([^)]*)\)/g, ' $1 ')
    .replace(/::?[a-z-]+(\([^)]*\))?/gi, ' ')
  const ids = (s.match(/#[\w-]+/g) || []).length
  const classes = (s.match(/\.[\w-]+/g) || []).length + (s.match(/\[[^\]]+\]/g) || []).length
  const types = (s.replace(/[#.][\w-]+/g, ' ').match(/\b[a-z][\w-]*\b/gi) || []).length
  return ids * 10000 + classes * 100 + types
}

/**
 * 在一份规则清单里求某个选择器"最终生效"的声明值。
 *
 * @param {Array} rules          parseRules 的结果
 * @param {string} selector      要检查的**完整选择器**（必须与源码逐字一致，
 *                               这样才能同时挡住"选择器被改写"——改了就找不到规则）
 * @param {string} prop          CSS 属性名（小写）
 * @returns {{value:string, important:boolean, order:number, specificity:number}|null}
 */
export function effectiveDecl(rules, selector, prop) {
  const target = selector.trim()
  const matches = []
  for (const r of rules) {
    for (const one of r.selector.split(',')) {
      if (one.trim() !== target) continue
      const d = r.decls[prop]
      if (d) matches.push({ ...d, order: r.order, specificity: specificityOf(one.trim()) })
    }
  }
  if (!matches.length) return null
  matches.sort((a, b) => {
    if (a.important !== b.important) return a.important ? 1 : -1
    if (a.specificity !== b.specificity) return a.specificity - b.specificity
    return a.order - b.order
  })
  return matches[matches.length - 1]
}

/** 便捷：直接取"最终生效的值"，没有这条规则就返回 null。 */
export function effectiveValue(rules, selector, prop) {
  const d = effectiveDecl(rules, selector, prop)
  return d ? d.value : null
}

/** 「类型」「传输协议」两列的单元格选择器（NodeTable.vue 里的同一条）。 */
export const TAG_CELL_SELECTOR = '.cp-table-wrap .el-table__body td.cp-tag-cell'

/**
 * 标签盒模型里与"装不装得下"有关的常量。
 *
 * 【数字怎么来的】全部是**真机量出来的**，不是猜的：
 *   · 标签内边距 7px、边框 1px：`src/styles.css` 的 `.cp-tag { padding: 1px 7px; border: 1px solid }`；
 *   · 单元格左右内边距：`.el-table .cell { padding: 0 12px }`（Element Plus 主题包），
 *     真机实测该格 computed padding = `0px 10px 0px 14px`，左右合计 24px（左 14 是因为
 *     那一格还带树形缩进；缩进被去掉后是 12/12）。
 */
export const TAG_PADDING_X = 7
export const TAG_BORDER_X = 1
export const CELL_PADDING_X = 24

/**
 * 量出来的标签文本宽度（真机 `Range.getClientRects()` 与 canvas `measureText` 两条路一致，
 * 字体 11.5px "Microsoft YaHei UI" 回退链）。
 *
 * 【这些数字不是编的】测量脚本用页面真实 `.cp-tag` 的计算样式拼 canvas 的 font，
 * 并且**同时**把文字塞进一个离屏的真实 `.cp-tag`、用 Range 量墨迹做交叉核对 ——
 * 两条路的结果在小数点后两位内一致（见 tests/tagfit.test.mjs 的算术自检）。
 */
export const PROTOCOL_LABEL_INK = {
  SOCKS5: 44.38,
  HTTP: 29.35,
  WireGuard: 59.09,
  VMess: 36.18,
  VLESS: 33.28,
  Shadowsocks: 73.81,
  Trojan: 33.57,
  Hysteria2: 51.57,
  未知: 23,
}

/** 「传输协议」列**日常会看到**的短标签（`TransportLabel()` 的取值，实测墨迹宽）。
 *
 * 【这一组是"必须完整显示"的口径】它们全部 <= 17 个字符，是列表里天天会出现的取值。
 *
 * 【为什么长尾那几种不在这里，而没有被悄悄忘掉】`TransportLabel()` 的取值理论上**没有上界**：
 *   · Shadowsocks 直接返回用户填的 `Method`（真机见到的 `2022-blake3-aes-128-gcm` 就有 23 字符）；
 *   · Hysteria2 返回 `"quic+" + Obfs`（用户可填任意混淆名）；
 *   · 其余是 `Network`（tcp/ws/grpc/http/httpupgrade/xhttp，用户填的）再拼 `+tls` / `+reality`。
 * 所以"把列宽设成能装下最长取值"这件事**做不到**（没有最长）。本文件的处理是：
 *   · 日常短标签由 TRANSPORT_COL_MIN 保证完整显示（这条底线在下面断言）；
 *   · 长尾取值仍会被 `.cell` 的 overflow:hidden 裁掉 —— 这是一个**已知且记录在案**的
 *     残留问题，见 `src/columns.js` 里 TRANSPORT_COL_MIN 的说明；要治它得给标签加
 *     省略号/tooltip（`.cp-tag` 自己不做省略号），属于另一件事。
 */
export const TRANSPORT_LABEL_INK = {
  socks5: 36.73,
  http: 22.99,
  udp: 21.79,
  shadowsocks: 72.49,
  'aes-128-gcm': 72.28,
  'aes-256-gcm': 72.28,
  reality: 33.6,
  xhttp: 28.82,
  'xhttp+reality': 70.95,
  httpupgrade: 69.41,
  'grpc+reality': 66.99,
  'http+reality': 65.13,
  'ws+reality': 56.53,
  'quic+salamander': 95.39,
  'httpupgrade+tls': 90.61,
}

/** 「传输协议」列的长尾取值：**已知会被裁**，本文件只把它们记下来（不假装覆盖）。 */
export const TRANSPORT_LABEL_LONGTAIL_INK = {
  'chacha20-poly1305': 107.65,
  'httpupgrade+reality': 111.54,
  '2022-blake3-aes-128-gcm': 145.25,
}

/** 标签盒宽度 = 墨迹 + 左右内边距 + 左右边框。 */
export function tagBoxWidth(ink) {
  return ink + TAG_PADDING_X * 2 + TAG_BORDER_X * 2
}

/** 某一列的单元格"能用来放标签"的宽度 = 列宽 − 左右内边距 −（还留着的占位盒子宽度之和）。 */
export function cellRoomForTag(colWidth, spacerWidths = []) {
  return colWidth - CELL_PADDING_X - spacerWidths.reduce((s, x) => s + x, 0)
}

/**
 * 一组标签里，装得下它们至少要多少列宽（**不取整**），再留 `margin` 的余量。
 *
 * 【为什么不 ceil 到"刚好"】列宽在界面上可以带小数（自适应分配出来的就是小数），
 * 而"装得下"的判据是 `内容区 >= 标签盒`。真机核对的边界是：`Shadowsocks` 的标签盒
 * 89.81px ⇒ 需要列宽 113.81px；列宽 114 时距裁剪边界还有 7.19px，106（修前自适应算出来的
 * 值）时被切掉一截。所以这里给的是"临界值"，由调用方（或下面的 PROTOCOL/TRANSPORT 下限）
 * 加余量后按整数去用。
 *
 * @param {object} inks           文本 → 墨迹宽
 * @param {number[]} spacerWidths 还留在版面里的占位盒子宽度
 * @param {number} margin         额外余量（px），默认 0
 */
export function minColWidthFor(inks, spacerWidths = [], margin = 0) {
  const widest = Math.max(...Object.values(inks).map(tagBoxWidth))
  return widest + CELL_PADDING_X + spacerWidths.reduce((s, x) => s + x, 0) + margin
}

// ---------------------------------------------------------------------------
// 规则清单检查
// ---------------------------------------------------------------------------

/**
 * Element Plus 在本项目里用的是哪两个"缩进占位"，以及它们的原始尺寸。
 * 尺寸**不是写死的**：由 `spacerSpecsOf()` 从库自带的编译产物里读出来，
 * 库升级改了数值，本文件跟着变，断言自动适应。
 */
export const SPACER_CLASSES = ['el-table__indent', 'el-table__placeholder']

/**
 * 从库的 CSS 文本里读出一个类的最终 `display` 与宽度（min/width/max 里取一个）。
 *
 * 【为什么用"逐个规则扫"而不是全量 parseRules】Element Plus 的编译产物是 360KB 单行 CSS，
 * 全量解析成对象在测试里又慢又不好读；这里只找与占位盒子有关的那几条规则。
 * 只处理本文件需要的形式：`.el-table__placeholder{...}`（可带前导选择器）。
 */
export function spacerSpecsOf(cssText) {
  const src = stripComments(cssText)
  const out = {}
  for (const cls of SPACER_CLASSES) {
    // 取最后一条**只由该类自己**构成的选择器（库产物里就是 `.el-table__placeholder{...}`）
    const re = new RegExp(`(^|[,}])\\s*\\.${cls}\\s*\\{([^}]*)\\}`, 'g')
    let m
    let decls = null
    while ((m = re.exec(src))) decls = m[2]
    if (!decls) {
      out[cls] = null
      continue
    }
    const pick = (prop) => {
      const d = decls.match(new RegExp(`(?:^|;)\\s*${prop}\\s*:\\s*([^;]+)`))
      return d ? d[1].trim() : null
    }
    const width = pick('width') || pick('min-width') || pick('max-width')
    out[cls] = {
      display: pick('display'),
      width: width ? parseFloat(width) : null,
      widthRaw: width,
      paddingLeft: pick('padding-left'),
    }
  }
  return out
}

/**
 * 检查一份 CSS + 一套列宽是否满足"协议标签完整显示"。
 *
 * @param {object} o
 * @param {object} o.cssSources      { 名字: CSS 文本 }；名字里含 "element-plus" 的那份被当作库
 * @param {number} o.protocolWidth   「类型」列的宽度
 * @param {number} o.transportWidth  「传输协议」列的宽度
 * @returns {string[]} 问题清单（空数组 = 合格）
 */
export function tagFitProblems({
  cssSources = {},
  protocolWidth,
  protocolInk = PROTOCOL_LABEL_INK,
  transportWidth,
  transportInk = TRANSPORT_LABEL_INK,
} = {}) {
  const problems = []
  const names = Object.keys(cssSources)
  const epName = names.find((n) => n.includes('element-plus'))
  const ownNames = names.filter((n) => !n.includes('element-plus'))
  const allRules = names.flatMap((n) => parseRules(cssSources[n]))
  if (!ownNames.length) problems.push('没有传进项目自己的 CSS（只有库的），检查不到本次的修法')

  // ① 标签格里的两个"树形缩进占位"必须不生成盒子。
  //    判据不是"有没有写 display:none"，而是**级联之后最终值**是不是 none
  //    （写在很弱的选择器上会被库的 inline-block 压过去，那样等于没写）。
  const epSpecs = epName ? spacerSpecsOf(cssSources[epName]) : {}
  let presentSpacerWidth = 0
  for (const cls of SPACER_CLASSES) {
    const selector = `${TAG_CELL_SELECTOR} .${cls}`
    const mine = effectiveDecl(allRules, selector, 'display')
    const libDisplay = epSpecs[cls]?.display ?? null
    if (mine && (mine.value === 'none' || mine.value === '0')) continue
    if (libDisplay === 'none') continue
    if (!mine) {
      problems.push(`缺"把 ${cls} 从标签格里去掉"的规则：${selector} { display: none }`)
    } else {
      problems.push(`${selector} 的 display 应为 none，实际 ${mine.value}`)
    }
    presentSpacerWidth += epSpecs[cls]?.width ?? (cls === 'el-table__placeholder' ? 20 : 16)
  }

  // ② 标签自己不能被当 flex 项压扁（压扁只会让文字被裁，而不是换行）。
  const tagSel = `${TAG_CELL_SELECTOR} .cp-tag-row > .cp-tag`
  const shrinkDecl = effectiveDecl(allRules, tagSel, 'flex-shrink')
  const flexDecl = effectiveDecl(allRules, tagSel, 'flex')
  const shrinkValue = shrinkDecl
    ? Number(String(shrinkDecl.value).replace(/[a-z%]+$/i, ''))
    : flexDecl
      ? Number(String(flexDecl.value).split(/\s+/)[1] ?? 1)
      : 1
  if (!(shrinkValue === 0)) {
    problems.push(
      `标签必须钉住不被压缩：需要 ${tagSel} { flex: 0 0 auto }（或 flex-shrink: 0），` +
        `实际 flex-shrink=${shrinkDecl ? shrinkDecl.value : '（未声明，默认 1）'} flex=${flexDecl ? flexDecl.value : '（未声明）'}`,
    )
  }
  // 两个选择器的特异性必须强过库里给占位写的规则，否则白写。
  const spacerSpec = Math.min(...SPACER_CLASSES.map((c) => specificityOf(`${TAG_CELL_SELECTOR} .${c}`)))
  const epSpacerSpec = Math.max(...SPACER_CLASSES.map((c) => specificityOf(`.${c}`)))
  if (spacerSpec <= epSpacerSpec) {
    problems.push(`去掉占位的选择器特异性(${spacerSpec})必须强于库的占位规则(${epSpacerSpec})，否则库的规则会赢`)
  }

  // ③ **算术**：剩下的内容区必须放得下最宽的标签。
  const checkOne = (label, width, inks) => {
    const room = cellRoomForTag(width, presentSpacerWidth ? [presentSpacerWidth] : [])
    for (const [text, ink] of Object.entries(inks)) {
      const need = tagBoxWidth(ink)
      if (room + 1e-9 < need) {
        problems.push(
          `「${label}」列宽 ${width}px 减去单元格内边距` +
            (presentSpacerWidth ? `与占位 ${presentSpacerWidth}px` : '') +
            ` 只剩 ${room.toFixed(2)}px，装不下标签 "${text}"（需要 ${need.toFixed(2)}px）`,
        )
      }
    }
  }
  if (protocolWidth != null) checkOne('类型', protocolWidth, protocolInk)
  if (transportWidth != null) checkOne('传输协议', transportWidth, transportInk)

  return problems
}
