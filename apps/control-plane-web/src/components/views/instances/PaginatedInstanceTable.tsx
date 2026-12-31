import { Table, TableBody, TableCell, TableRow } from '@jianmanager/ui/components/table'
import { Fragment, type ReactNode } from 'react'

import type { InstanceInfo } from '@/api/instances'
import type { InstanceTreeRow } from '@/components/views/instances/VirtualizedInstanceTables'
import { computeVisibleColumns, fitInstanceColumns, type InstanceColumnKey, type InstanceColumnWidths } from '@/lib/instances/instance-view-prefs'
import { InstancePaginationBar } from '@/components/views/instances/InstancePaginationBar'

/** 
 * 标准分页表格（服务器页「列表视图」外壳）。
 *
 * 【为什么换掉虚拟滚动】原实现用自定义 div 容器 + 虚拟窗口模拟表格：
 * 结构上虽复用了 `TableRow/TableCell`，但外壳不是 `Table`，行高被钉成固定像素，
 * 滚动容器自带一套 padding 与占位逻辑。对「运营要在 1200 条里找人」这件事，
 * 标准分页表格（列头吸顶、每页 50 条、页码可跳）比一次滞千条更符合直觉，
 * 也与其他页（用户 / 备份）保持同一形态。
 *
 * 【保留了什么】行内容仍由 `renderRow` 注入（`InstanceRowView` 不变），
 * 表头仍由 `InstanceTableHeader` 注入，列设置/排序/多选的既有行为全部沿用。
 */
export function PaginatedInstanceTable({
  instances,
  compact = false,
  total,
  page,
  pageSize,
  isFetching,
  onPageChange,
  header,
  renderRow,
  emptyLabel,
  treeRows,
  renderGroupRow,
  visibleColumns,
  columnOrder,
  columnWidths,
  availableWidth,
}: {
  instances: InstanceInfo[]
  compact?: boolean
  /** 服务端总数（分页页数由它算）。 */
  total: number
  /** 当前页（1-based）。 */
  page: number
  pageSize: number
  isFetching: boolean
  onPageChange: (page: number) => void
  header: ReactNode
  renderRow: (inst: InstanceInfo) => ReactNode
  emptyLabel: string
  columnCount?: number
  /** 
   * 分组视图的行序列（组头 + 实例混排）。给了就按它渲染，否则直接铺 `instances`。
   * 两者只取其一：分组视图下 `instances` 只是树里的一部分，直接铺会丢掉组头与层级。
   */
  treeRows?: InstanceTreeRow[]
  /** 组头行渲染（由调用方注入，复用既有 `InstanceGroupHeaderContent`）。 */
  renderGroupRow?: (row: Extract<InstanceTreeRow, { kind: 'group' }>) => ReactNode
  /** 列顺序（表头拖拽换位结果）。与表头/行渲染共用同一份，缺省为默认顺序。 */
  columnOrder?: readonly InstanceColumnKey[]
  /** 用户拖拽过的列宽（缺省列走 DEFAULT_COLUMN_WIDTHS）。 */
  columnWidths?: InstanceColumnWidths
  availableWidth?: number
  /** 可见的可选列（决定 colgroup 的列数与宽度，必须与表头/行渲染同源）。 */
  visibleColumns?: ReadonlySet<string>
}) {
  /* 
    colgroup 的列顺序：与表头/行共用同一个计算函数（见 computeVisibleColumns 的注释）。
    此前这里自己写了一份 present 判断，新增 business 列时漏加，导致 colgroup 少一个 <col>、
    整表列宽错位——这类「三处各算一遍」的漂移已经从结构上消除。
  */
  const orderedColumnKeys = computeVisibleColumns(columnOrder, visibleColumns, compact)
  const { minWidth, widths } = compact
    ? { minWidth: undefined, widths: { select: 36, status: 70, actions: 88 } as InstanceColumnWidths }
    : fitInstanceColumns(orderedColumnKeys, columnWidths, availableWidth)

  return (
    <div className="flex min-w-0 flex-col gap-3">
      {/*
        data-testid 沿用虚拟表的 `instances-table-virtual`：它表达的是「实例主表滚动区」这一语义，
        与实现是虚拟滚动还是服务端分页无关。测试与 e2e 依赖该锚点定位表体，
        换成实现专属的名字会让既有断言全部失效（且并未带来更好的表达力）。

        `data-total-count` 同样必须保留（值为服务端总数）：虚拟表会写这个属性供
        虚拟化断言取数（见 VirtualizedInstanceTables），而本组件换成服务端分页后
        没写它 → `Number(attr ?? '0')` 恒为 0，于是「1200 条数据」的断言全部报
        `Expected >= 1000, Received: 0`。属性语义是「本视图对应的服务端总量」，
        与渲染方式无关，两种实现都必须给。
      */}
      <div
        className="jm-result-table min-w-0 overflow-x-auto rounded-lg border"
        data-testid="instances-table-virtual"
        data-total-count={total}
      >
        {/* 外层仅负责横向滚动，纵向交给页面，固定列宽保证表头、分组和数据行对齐。 */}
        <Table stickyHeader containerClassName="overflow-visible" style={{ minWidth }} data-compact={compact}
          className="table-fixed [&_td]:overflow-hidden [&_td]:text-ellipsis data-[compact=true]:[&_td]:px-1 data-[compact=true]:[&_th]:px-1">
          <colgroup>
            {orderedColumnKeys.map((key) => {
              const width = widths[key]
              return <col key={key} style={width ? { width } : undefined} />
            })}
          </colgroup>
          {/* header 由调用方注入，**它本身就是 <TableHeader>**（InstanceTableHeader 的返回值）。
              这里不能再包一层：thead 嵌套 thead 是非法 HTML，浏览器会静默丢弃表格结构，
              表现为「表格整个不渲染」而不是报错。 */}
          {header}
          <TableBody>
            {/*
              【空态优先于分组树】此前写成 `treeRows ? treeRows.map(...) : 空态`，而 `[]` 是 truthy：
              分组视图（含默认视图）下空结果/查询失败时只渲染空表体，用户看不到任何「无匹配」提示。
              现在先判空再分流，两种视图共用同一空态。
            */}
            {(treeRows ? treeRows.length === 0 && instances.length === 0 : instances.length === 0) ? (
              <TableRow>
                <TableCell colSpan={orderedColumnKeys.length} className="py-10 text-center text-sm text-muted-foreground">
                  {emptyLabel}
                </TableCell>
              </TableRow>
            ) : treeRows ? (
              treeRows.map((row) =>
                row.kind === 'group'
                  ? renderGroupRow?.(row)
                  : <Fragment key={row.key}>{renderRow(row.instance)}</Fragment>,
              )
            ) : (
              instances.map((inst) => <Fragment key={inst.id}>{renderRow(inst)}</Fragment>)
            )}
          </TableBody>
        </Table>
      </div>

      {/* 分页条：与卡片视图共用同一组件（见 InstancePaginationBar 的注释）。 */}
      <InstancePaginationBar
        loaded={instances.length}
        total={total}
        page={page}
        pageSize={pageSize}
        isFetching={isFetching}
        onPageChange={onPageChange}
      />
    </div>
  )
}
