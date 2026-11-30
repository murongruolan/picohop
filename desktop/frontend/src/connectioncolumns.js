import { fitPinnedColumnWidths, headerMinWidth } from './columnfit.js'
import { MAX_COL_WIDTH } from './columns.js'

export const CONNECTION_WIDTHS_KEY = 'cp.connectionColumnWidths'
export const CONNECTION_COLUMNS = [
  { key: 'target', label: '主机', width: 240, min: 80 },
  { key: 'protocol', label: '协议', width: 66 },
  { key: 'node', label: '节点', width: 124, min: 72 },
  { key: 'srcPort', label: '源端口', width: 70, numeric: true },
  { key: 'duration', label: '时长', width: 78, numeric: true },
  { key: 'up', label: '上传', width: 78, numeric: true },
  { key: 'down', label: '下载', width: 78, numeric: true },
]

export function loadConnectionWidths(storage) {
  try {
    const data = JSON.parse(storage.getItem(CONNECTION_WIDTHS_KEY))
    return Object.fromEntries(CONNECTION_COLUMNS.flatMap((c) => {
      const width = data?.[c.key]
      if (!Number.isFinite(width)) return []
      return [[c.key, Math.max(headerMinWidth(c), Math.min(MAX_COL_WIDTH, Math.round(width)))]]
    }))
  } catch {
    return {}
  }
}

export function connectionColumnWidths(available, pinned) {
  return fitPinnedColumnWidths({ available, cols: CONNECTION_COLUMNS, pinned, maxColWidth: MAX_COL_WIDTH })
}
