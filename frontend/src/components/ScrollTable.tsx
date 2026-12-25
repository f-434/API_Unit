import { useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Table } from 'antd'
import type { TableProps } from 'antd'

/** 列宽自适应：按单元格实际内容计算，显式 width 作为下限。 */
const AUTOFIT_MIN_WIDTH = 64
const AUTOFIT_MAX_WIDTH = 640
// 每列最多抽样多少行；避免未分页的大表在测量上花掉过多时间。
const AUTOFIT_SAMPLE_ROWS = 40
// 没有声明宽度的列（通常是截断列）在计算 scroll.x 时预留的宽度。
const AUTOFIT_FALLBACK_WIDTH = 120
const AUTOFIT_CLASS = 'autofit-col'

let measurer: HTMLDivElement | null = null

/**
 * 离屏测量容器。把表头/单元格的 innerHTML 克隆进来，按单行布局量取
 * 内容宽度，避免表格当前列宽影响测量结果（否则只会越量越宽）。
 * 关键样式同时写在 JS 里，避免样式表缺失时退化成整页宽。
 */
function getMeasurer(): HTMLDivElement | null {
  if (typeof document === 'undefined') return null
  if (!measurer) {
    measurer = document.createElement('div')
    measurer.className = 'autofit-measurer'
    measurer.setAttribute('aria-hidden', 'true')
    Object.assign(measurer.style, {
      position: 'fixed',
      top: '0',
      left: '-10000px',
      zIndex: '-1',
      display: 'inline-block',
      width: 'max-content',
      maxWidth: 'none',
      whiteSpace: 'nowrap',
      visibility: 'hidden',
      pointerEvents: 'none',
    })
    document.body.appendChild(measurer)
  }
  return measurer
}

function measureElement(el: HTMLElement, box: HTMLDivElement): number {
  const cs = window.getComputedStyle(el)
  box.style.fontFamily = cs.fontFamily
  box.style.fontSize = cs.fontSize
  box.style.fontWeight = cs.fontWeight
  box.style.fontStyle = cs.fontStyle
  box.style.letterSpacing = cs.letterSpacing
  box.style.textTransform = cs.textTransform
  box.innerHTML = el.innerHTML
  const padding = (parseFloat(cs.paddingLeft) || 0) + (parseFloat(cs.paddingRight) || 0)
  const border = (parseFloat(cs.borderLeftWidth) || 0) + (parseFloat(cs.borderRightWidth) || 0)
  // 向上取整并补 1px，吸收小数像素误差，避免文字压到相邻列。
  return Math.ceil(box.getBoundingClientRect().width + padding + border) + 1
}

/** 内容里带 `Space wrap` 时，本来就允许折行，不该按单行宽度撑宽列。 */
function hasWrappingSpace(el: HTMLElement): boolean {
  const spaces = el.querySelectorAll<HTMLElement>('.ant-space')
  for (const space of spaces) {
    if (space.style.flexWrap === 'wrap') return true
  }
  return false
}

function columnWidth(col: any): number | undefined {
  return typeof col?.width === 'number' ? col.width : undefined
}

function columnKey(col: any, index: number): string {
  const key = col?.key ?? col?.dataIndex ?? (typeof col?.title === 'string' ? col.title : '')
  return Array.isArray(key) ? key.join('.') : String(key ?? index)
}

/**
 * 只有普通叶子列参与自适应：
 * - `ellipsis` 列本来就靠固定宽度截断，放宽反而会撑爆表格；
 * - 分组表头（children）的列宽由浏览器自行分配，不在这里处理。
 * 单列可通过 `autoFit: false` 主动退出（例如用户手动拖拽过的列）。
 */
function autoFitEnabled(col: any): boolean {
  return !col?.children && col?.autoFit !== false && !col?.ellipsis
}

/** 统计叶子列的声明宽度，用于推算 scroll.x。 */
function widthStats(columns: any[]): { declared: number; widthless: number } {
  let declared = 0
  let widthless = 0
  const walk = (cols: any[]) => {
    for (const col of cols) {
      if (!col || typeof col !== 'object') continue
      if (col.children?.length) {
        walk(col.children)
        continue
      }
      const width = columnWidth(col)
      if (width === undefined) widthless += 1
      else declared += width
    }
  }
  walk(columns)
  return { declared, widthless }
}

/**
 * 在 Ant Design Table 基础上根据当前页内容自动扩列：单行（nowrap）内容与
 * 非截断列的宽度取「声明宽度」与「内容实际所需宽度」的较大值，解决长请求 ID、
 * 长模型名等内容溢出到相邻列、造成排版重叠的问题。允许折行的内容
 * （如 `Space wrap` 标签组）维持声明宽度，由折行消化长度。
 * 横向滚动沿用表格底部原生滚动条，不再在表格上方额外渲染滚动条。
 */
export default function ScrollTable<T extends object = any>(props: TableProps<T>) {
  const tableRef = useRef<HTMLDivElement>(null)
  const lastInput = useRef<{ data: unknown; epoch: number; columns: string } | null>(null)
  const [fitWidths, setFitWidths] = useState<number[]>([])
  // antd 内部翻页/排序不会改变 props，用一个计数触发重新测量。
  const [measureEpoch, setMeasureEpoch] = useState(0)

  const sourceColumns = props.columns || []
  const columnSignature = sourceColumns.map((col: any, index: number) => (
    `${columnKey(col, index)}:${col?.ellipsis ? 1 : 0}:${col?.autoFit === false ? 0 : 1}`
  )).join('|')

  // 给每个叶子列挂一个稳定类名，测量时按列取到对应的 th/td。
  const styledColumns = useMemo(
    () => sourceColumns.map((col: any, index: number) => {
      if (!col || typeof col !== 'object' || col.children) return col
      const marker = `${AUTOFIT_CLASS}-${index}`
      return { ...col, className: col.className ? `${col.className} ${marker}` : marker }
    }),
    [sourceColumns],
  )

  useLayoutEffect(() => {
    const root = tableRef.current
    const box = getMeasurer()
    if (!root || !box) return

    // 列定义、数据或内部翻页都没变时跳过测量：页面其它状态变化只会
    // 产生新的 columns 数组引用，没必要重新量一遍全部单元格。
    const input = { data: props.dataSource, epoch: measureEpoch, columns: columnSignature }
    const last = lastInput.current
    if (last && last.data === input.data && last.epoch === input.epoch && last.columns === input.columns) return
    lastInput.current = input

    // 固定表头会拆成 header/body 两张表；展开行里还可能嵌套别的表格。
    // 用 closest 限定在同一个 ant-table-wrapper 内，两类情况都能覆盖。
    const wrapper = root.querySelector('.ant-table-wrapper')
    const inOwner = (el: Element) => !wrapper || el.closest('.ant-table-wrapper') === wrapper

    const next: number[] = []
    let measured = false

    sourceColumns.forEach((col: any, index: number) => {
      if (!col || typeof col !== 'object' || !autoFitEnabled(col) || col.children) {
        next[index] = 0
        return
      }
      const hint = columnWidth(col)
      const marker = `${AUTOFIT_CLASS}-${index}`
      let content = 0

      // 未声明宽度的列连表头一起量；已声明宽度的列允许表头换行，
      // 避免“请求 ID（oneapi-request-id）”这类长表头把列撑得过宽。
      if (hint === undefined) {
        const th = Array.from(root.querySelectorAll<HTMLElement>(`thead > tr > th.${marker}`)).find(inOwner)
        if (th) content = Math.max(content, measureElement(th, box))
      }

      const cells = Array.from(root.querySelectorAll<HTMLElement>(`tbody > tr > td.${marker}`)).filter(inOwner)
      let sampled = 0
      for (const cell of cells) {
        if (!cell.firstElementChild && !cell.textContent?.trim()) continue
        // 已声明宽度且内容允许折行时，保持设计宽度；折行不会产生重叠。
        if (hint === undefined || !hasWrappingSpace(cell)) {
          content = Math.max(content, measureElement(cell, box))
        }
        // 超过上限或抽样足够多后继续测量的意义不大，提前结束。
        if (content >= AUTOFIT_MAX_WIDTH || ++sampled >= AUTOFIT_SAMPLE_ROWS) break
      }

      if (!content) {
        next[index] = 0
        return
      }
      const floor = Math.max(hint ?? AUTOFIT_MIN_WIDTH, Number(col.minWidth) || 0)
      const ceiling = Math.max(
        Number(col.autoMaxWidth) || AUTOFIT_MAX_WIDTH,
        floor,
      )
      next[index] = Math.round(Math.min(Math.max(content, floor), ceiling))
      measured = true
    })

    if (!measured) return
    setFitWidths(prev => (
      prev.length === next.length && prev.every((w, i) => w === next[i])
        ? prev
        : next
    ))
  }, [sourceColumns, props.dataSource, measureEpoch, columnSignature])

  const columns = useMemo(
    () => styledColumns.map((col: any, index: number) => {
      if (!col || typeof col !== 'object' || !autoFitEnabled(col)) return col
      const fit = fitWidths[index]
      if (!fit) return col
      const hint = columnWidth(col)
      return { ...col, width: hint === undefined ? fit : Math.max(hint, fit) }
    }),
    [styledColumns, fitWidths],
  )

  // 自适应后的列宽可能超过原来手写的 scroll.x，需要同步放大，
  // 否则固定布局会压缩列宽，重新出现重叠。没有 scroll.x 的表格在
  // 测量完成后也补上总宽，让超宽内容由容器横向滚动承接；宽度小于
  // 容器时 rc-table 的 minWidth:100% 仍会让表格铺满面板。
  const { declared, widthless } = widthStats(columns)
  const mergedScroll = useMemo(() => {
    const base = props.scroll || {}
    const baseX = typeof base.x === 'number' ? base.x : undefined
    const expandWidth = props.expandable
      ? (typeof (props.expandable as any).expandColumnWidth === 'number' ? (props.expandable as any).expandColumnWidth : 48)
      : 0
    const selectionWidth = props.rowSelection
      ? (typeof (props.rowSelection as any).columnWidth === 'number' ? (props.rowSelection as any).columnWidth : 32)
      : 0
    const extra = expandWidth + selectionWidth
    if (baseX === undefined) {
      // 首次渲染还没测量，先不接管，避免列宽来回跳动。
      return fitWidths.length ? { ...base, x: declared + widthless * AUTOFIT_FALLBACK_WIDTH + extra } : props.scroll
    }
    // 声明宽度已经超出手写宽度时才放大；否则保留原值，让无宽度的
    // 截断列继续瓜分剩余空间。
    return declared + extra > baseX
      ? { ...base, x: declared + widthless * AUTOFIT_FALLBACK_WIDTH + extra }
      : base
  }, [props.scroll, props.expandable, props.rowSelection, fitWidths.length, declared, widthless])

  // 翻页、排序等由表格内部处理的变化不会更新 dataSource；在 onChange
  // 里递增计数，让上面的测量在 DOM 更新后重新执行。
  const handleChange = useMemo<TableProps<T>['onChange']>(() => (
    (pagination, filters, sorter, extra) => {
      props.onChange?.(pagination, filters, sorter, extra)
      setMeasureEpoch(v => v + 1)
    }
  ), [props.onChange])

  return (
    <div className="scroll-table" ref={tableRef}>
      <Table<T> {...props} columns={columns as any} scroll={mergedScroll} onChange={handleChange} />
    </div>
  )
}
