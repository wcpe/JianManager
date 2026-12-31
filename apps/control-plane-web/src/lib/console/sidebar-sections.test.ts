/**
 * @file sidebar-sections 单测：分段、文件树与「虚拟化扁平行模型」。
 *
 * 重点覆盖虚拟化的两条硬约束（护栏要求）：
 * 1. 行高常量必须与真实渲染高度一一对应（否则窗口位置逐行漂移）；
 * 2. 铺平后的行序列必须与 `sections` / `treeLines` **逐项等价**（顺序、数量、层级缩进），
 *    否则虚拟化会把某一段静默吞掉。
 */
import { describe, expect, it } from 'vitest'

import {
  DEFAULT_GROUP_MODE,
  FOLDER_PIN_HEAD_HEIGHT,
  FREE_FOLDER_HEIGHT,
  GROUP_HEAD_HEIGHT,
  SERVER_ROW_HEIGHT,
  buildFreeLayoutLines,
  buildGroupTreeLines,
  buildSections,
  buildUngroupedLines,
  canMergeGroupInto,
  canReparentGroup,
  comparatorOf,
  firstNetworkByInstance,
  flattenSidebarLines,
  freeFolderBranchKey,
  isGroupInSubtree,
  mergeTargetGroups,
  rowId,
  sectionBranchKey,
  type PanelRow,
} from './sidebar-sections'
import { emptySidebarFreeLayout, type SidebarFreeLayout } from './free-layout'
import type { InstanceInfo } from '@/lib/instances/instance-types'
import type { InstanceGroupNode } from '@/lib/instances/instance-group'

/** 造一台最小可用实例（只填本模块读到的字段）。 */
function makeInstance(id: number, name: string, nodeId = 1): InstanceInfo {
  return {
    id,
    uuid: `u-${id}`,
    nodeId,
    name,
    type: 'minecraft_java',
    role: 'backend',
    processType: 'direct',
    status: 'RUNNING',
    startCommand: 'java -jar server.jar',
    workDir: `/srv/${name}`,
    serverPort: 25565,
    autoStart: false,
    autoRestart: true,
    tags: null,
    createdAt: '2024-01-01T00:00:00Z',
  } as InstanceInfo
}

const row = (inst: InstanceInfo): PanelRow => ({ kind: 'instance', inst })

function makeGroup(id: number, name: string, parentId: number | null, members: number[]): InstanceGroupNode {
  return {
    id,
    name,
    parentId,
    sort: id,
    memberInstanceIds: members,
    instanceCount: members.length,
  } as InstanceGroupNode
}

describe('侧栏虚拟化行高常量', () => {
  it('服务器行 56px、组头和自由文件夹头 32px、文件夹置顶分隔线 10px', () => {
    // 这些数字直接决定 `useVirtualRows` 的窗口计算：改动 CSS 行高时必须同步改这里，
    // 否则千行列表滚到底部会看到空白带（漂移累积）。
    // 56 = 名称行 14px + 信息行 12px + 指标行 12px + 上下内边距（实例卡片加高显示更多信息）。
    expect(SERVER_ROW_HEIGHT).toBe(56)
    expect(GROUP_HEAD_HEIGHT).toBe(32)
    expect(FOLDER_PIN_HEAD_HEIGHT).toBe(10)
    expect(FREE_FOLDER_HEIGHT).toBe(32)
  })
})

describe('flattenSidebarLines', () => {
  const instances = [makeInstance(1, 'alpha'), makeInstance(2, 'beta', 2), makeInstance(3, 'gamma')]
  const rows = instances.map(row)
  const labels = { ungrouped: '未分组', pinned: '置顶' }
  const nodes = new Map([[1, 'node-main'], [2, 'node-east']])
  const nodeOrder = new Map([[1, 0], [2, 1]])

  it('全部实例不分段，名称按数字自然排序，同名按编号决定顺序，不改动输入', () => {
    const input = [
      row(makeInstance(1, 'game-10', 2)),
      row(makeInstance(3, 'game-2')),
      row(makeInstance(2, 'game-2')),
    ]
    expect(DEFAULT_GROUP_MODE).toBe('node')
    const sections = buildSections({
      rows: input, mode: 'all', nodeLabelOf: nodes, nodeOrder, networkOf: new Map(), labels,
    })
    expect(sections).toMatchObject([{ key: 'all', label: '' }])
    const lines = flattenSidebarLines({
      mode: 'all', sections, treeLines: [], collapsedSections: { 'section:all': true },
    })
    expect(lines.map((line) => line.kind === 'server' && rowId(line.row))).toEqual([2, 3, 1])
    expect(input.map(rowId)).toEqual([1, 3, 2])
    for (const sort of ['created', 'status'] as const) {
      expect([...input].sort(comparatorOf(sort)).map(rowId)).toEqual([2, 3, 1])
    }
  })

  it('端口按数值升序，同端口按自然名称，未配置端口和收藏快照排最后', () => {
    const input: PanelRow[] = [
      row({ ...makeInstance(1, 'game-10'), serverPort: 25565 }),
      row({ ...makeInstance(2, 'game-2'), serverPort: 25565 }),
      row({ ...makeInstance(3, 'game-20'), serverPort: 8080 }),
      row({ ...makeInstance(4, 'game-1'), serverPort: 0 }),
      { kind: 'snapshot', snap: { id: 5, uuid: 'u-5', name: 'game-0', status: 'RUNNING', nodeId: 1 } },
    ]
    const sections = buildSections({
      rows: input, mode: 'node', sort: 'port', nodeLabelOf: nodes, nodeOrder, networkOf: new Map(), labels,
    })
    expect(sections[0]?.rows.map(rowId)).toEqual([3, 2, 1, 5, 4])
  })

  it('分段模式：每段先出组头再出该段的服务器行（不丢行、顺序一致）', () => {
    const sections = buildSections({
      rows,
      mode: 'node',
      nodeLabelOf: nodes,
      nodeOrder,
      networkOf: new Map(),
      labels,
    })
    const lines = flattenSidebarLines({ mode: 'node', sections, treeLines: [] })

    // 铺平后服务器的总数必须等于原始行数——少一台就说明虚拟化把某段吞了。
    expect(lines.filter((line) => line.kind === 'server')).toHaveLength(rows.length)
    // 组头数与段数一致，且每个组头都紧接在本段第一行之前。
    expect(lines.filter((line) => line.kind === 'section-head')).toHaveLength(sections.length)
    let cursor = 0
    for (const section of sections) {
      if (section.label !== '') {
        const head = lines[cursor]
        expect(head.kind).toBe('section-head')
        expect(head.kind === 'section-head' && head.label).toBe(section.label)
        expect(head.kind === 'section-head' && head.count).toBe(section.rows.length)
        cursor += 1
      }
      for (const expected of section.rows) {
        const line = lines[cursor]
        expect(line.kind).toBe('server')
        // 分段模式下缩进一律为 0：层级只由组头表达，行本身不再叠加缩进。
        expect(line.kind === 'server' && line.row).toBe(expected)
        expect(line.kind === 'server' && line.indent).toBe(0)
        cursor += 1
      }
    }
    expect(cursor).toBe(lines.length)
  })

  it('同名节点分别折叠，节点更名和实例顺序变化均不转移折叠状态', () => {
    const build = (names: Map<number, string>, input = rows) => buildSections({
      rows: input,
      mode: 'node',
      nodeLabelOf: names,
      nodeOrder,
      networkOf: new Map(),
      labels,
    })
    const sections = build(new Map([[1, '同名'], [2, '同名']]), [rows[1]!, rows[0]!, rows[2]!])
    expect(sections.map((section) => section.rows.map(rowId))).toEqual([[1, 3], [2]])
    expect(new Set(sections.map((section) => section.label)).size).toBe(2)
    const collapsedSections = { [sectionBranchKey(sections[0]!.key)]: true }
    const renamed = build(new Map([[1, '新名称'], [2, '同名']]))
    expect(renamed.map((section) => section.label)).toEqual(['新名称', '同名'])
    const lines = flattenSidebarLines({ mode: 'node', sections: renamed, treeLines: [], collapsedSections })
    expect(lines.flatMap((line) => line.kind === 'server' ? [rowId(line.row)] : [])).toEqual([2])
  })

  it('群组更名后延续首个成员关系的折叠状态，同名群组与未分组分别计数', () => {
    const build = (name: string) => buildSections({
      rows,
      mode: 'network',
      nodeLabelOf: nodes,
      nodeOrder,
      networkOf: firstNetworkByInstance([
        { id: 8, name, memberInstanceIds: [1] },
        { id: 9, name: '未分组', memberInstanceIds: [1, 2] },
      ]),
      labels,
    })
    const sections = build('未分组')
    expect(sections.map((section) => section.rows.map(rowId))).toEqual([[1], [2], [3]])
    expect(new Set(sections.map((section) => section.label)).size).toBe(3)
    const collapsedSections = { [sectionBranchKey(sections[0]!.key)]: true }
    const lines = flattenSidebarLines({ mode: 'network', sections: build('改名'), treeLines: [], collapsedSections })
    expect(lines.flatMap((line) => line.kind === 'server' ? [rowId(line.row)] : [])).toEqual([2, 3])
  })

  it('真实标签与未分组同名时分开显示，切换语言只改变未分组标题', () => {
    const tagged = { ...makeInstance(4, 'tagged'), tags: '["未分组"]' }
    const build = (ungrouped: string) => buildSections({
      rows: [row(makeInstance(1, 'alpha')), row(tagged)],
      mode: 'tag',
      nodeLabelOf: nodes,
      nodeOrder,
      networkOf: new Map(),
      labels: { ungrouped },
    })
    const zh = build('未分组')
    const en = build('Ungrouped')
    expect(zh.map((section) => section.rows.map(rowId))).toEqual([[4], [1]])
    expect(zh[0]!.label).not.toBe(zh[1]!.label)
    const collapsedSections = { [sectionBranchKey(zh[1]!.key)]: true }
    const lines = flattenSidebarLines({ mode: 'tag', sections: en, treeLines: [], collapsedSections })
    expect(lines.flatMap((line) => line.kind === 'server' ? [rowId(line.row)] : [])).toEqual([4])
  })

  it('分段可折叠：只保留段头并把折叠态写入行模型', () => {
    const sections = buildSections({
      rows,
      mode: 'node',
      nodeLabelOf: nodes,
      nodeOrder,
      networkOf: new Map(),
      labels,
    })
    const collapsedKey = sectionBranchKey(sections[0]!.key)
    const lines = flattenSidebarLines({
      mode: 'node',
      sections,
      treeLines: [],
      collapsedSections: { [collapsedKey]: true },
    })

    const first = lines[0]
    expect(first?.kind).toBe('section-head')
    expect(first?.kind === 'section-head' && first.collapsed).toBe(true)
    expect(lines.filter((line) => line.kind === 'server')).toHaveLength(rows.length - sections[0]!.rows.length)
  })

  it('排序与分组正交：同一分组下按创建时间排序，段头不变、段内顺序改变', () => {
    // 「按创建时间排序」不再是分组维度（不再是单段无组头），而是段内比较器。
    const sections = buildSections({
      rows,
      mode: 'node',
      nodeLabelOf: nodes,
      nodeOrder,
      networkOf: new Map(),
      labels,
      sort: 'created',
    })
    // 分组结果与默认排序时相同（两台在 node-main、一台在 node-east）。
    expect(sections).toHaveLength(2)
    const mainSection = sections.find((section) => section.label === 'node-main')
    expect(mainSection).toBeDefined()
    // beta/alpha/gamma 的 createdAt 全同（造数据所致），比较器退化为名称序 —— 断言它确实是**排过序**的。
    const names = mainSection!.rows.map((row) => (row.kind === 'instance' ? row.inst.name : ''))
    expect(names).toEqual([...names].sort((a, b) => a.localeCompare(b)))
  })

  it('排序：按状态把异常排在前面（运维扫侧栏先看出问题的）', () => {
    const mixed = [
      row({ ...makeInstance(1, 'alpha'), status: 'STOPPED' }),
      row({ ...makeInstance(2, 'beta'), status: 'RUNNING' }),
      row({ ...makeInstance(3, 'gamma'), status: 'CRASHED' }),
    ]
    const sections = buildSections({
      rows: mixed,
      mode: 'node',
      nodeLabelOf: nodes,
      nodeOrder,
      networkOf: new Map(),
      labels,
      sort: 'status',
    })
    const mainSection = sections.find((section) => section.label === 'node-main')
    const order = mainSection!.rows.map((r) => (r.kind === 'instance' ? r.inst.status : ''))
    expect(order[0]).toBe('CRASHED')
    expect(order[order.length - 1]).toBe('STOPPED')
  })

  it('文件树模式：组头带层级与子树计数，实例行缩进随层级递进', () => {
    const groupTree = [
      makeGroup(1, '华东', null, [1]),
      makeGroup(2, '小区A', 1, [2]),
      makeGroup(3, '空组', null, []),
    ]
    const treeLines = buildGroupTreeLines({ rows, groupTree })
    const lines = flattenSidebarLines({ mode: 'groupTree', sections: [], treeLines })

    // 与树逐项对齐：数量、键、内容全部一致（虚拟化不得改变树序）。
    expect(lines).toHaveLength(treeLines.length)
    treeLines.forEach((expected, index) => {
      const line = lines[index]
      expect(line?.key).toBe(expected.key)
      if (expected.kind === 'group') {
        expect(line?.kind).toBe('group-branch')
        expect(line?.kind === 'group-branch' && line.label).toBe(expected.node.name)
        expect(line?.kind === 'group-branch' && line.depth).toBe(expected.depth)
        expect(line?.kind === 'group-branch' && line.count).toBe(expected.count)
      } else {
        expect(line?.kind).toBe('server')
        expect(line?.kind === 'server' && line.row).toBe(expected.row)
        // 根组下的实例缩进 1，子组下的缩进 2：层级阶梯读得出来。
        expect(line?.kind === 'server' && line.indent).toBe(expected.node.parentId === null ? 1 : 2)
      }
    })

    // 空组也可见（新组的组织骨架不能消失），计数为 0。
    const empty = lines.find((line) => line.kind === 'group-branch' && line.label === '空组')
    expect(empty).toBeDefined()
    expect(empty?.kind === 'group-branch' && empty.count).toBe(0)
    expect(empty?.kind === 'group-branch' && empty.hasChildren).toBe(false)
  })

  it('文件树模式：祖先与子组重复标记同一实例时只渲染最深层一份', () => {
    const groupTree = [
      makeGroup(10, '集群', null, [1, 2]),
      makeGroup(11, '大区', 10, [1]),
      makeGroup(12, '小区', 11, [1]),
    ]
    const treeLines = buildGroupTreeLines({ rows, groupTree })
    const instanceLines = treeLines.filter((line) => line.kind === 'instance')
    expect(instanceLines.map((line) => rowId(line.row))).toEqual([2, 1])
    expect(instanceLines.find((line) => rowId(line.row) === 1)?.node.id).toBe(12)
  })

  it('分组内只排序普通成员，置顶和组头顺序不变，只有成员的组也能折叠', () => {
    const input = [
      row({ ...makeInstance(1, 'game-10'), serverPort: 25564 }),
      row(makeInstance(2, 'game-2')),
      row(makeInstance(3, 'game-3')),
      row(makeInstance(4, 'game-4')),
    ]
    const args = {
      rows: input,
      groupTree: [makeGroup(1, '乙', null, [2, 1, 3, 4]), makeGroup(2, '甲', null, [])],
      folderPins: { '1': [4, 3] },
    }
    const tree = buildGroupTreeLines(args)
    expect(tree.map((line) => line.key)).toEqual(['g:1', 'gpi:1:4', 'gpi:1:3', 'gph:1', 'gi:1:2', 'gi:1:1', 'g:2'])
    expect(tree[0]).toMatchObject({ hasChildren: true, count: 4 })
    expect(buildGroupTreeLines({ ...args, sort: 'port' }).map((line) => line.key))
      .toEqual(['g:1', 'gpi:1:4', 'gpi:1:3', 'gph:1', 'gi:1:1', 'gi:1:2', 'g:2'])
    expect(buildGroupTreeLines({ ...args, collapsedGroups: { 'igroup:1': true }, hideEmpty: true }))
      .toMatchObject([{ key: 'g:1', count: 4, collapsed: true }])
  })

  it('多组成员进入指定目录后只在该子树内去重，保留其他目录的置顶关系', () => {
    const groupTree = [
      makeGroup(1, '甲', null, [1]),
      makeGroup(2, '乙', null, [1]),
      makeGroup(3, '乙的子目录', 2, [1]),
    ]
    const args = { rows, groupTree, folderPins: { '1': [1] } }
    expect(buildGroupTreeLines({ ...args, focusId: 2 }).map(line => line.key)).toEqual(['g:3', 'gi:3:1'])
    expect(buildGroupTreeLines(args).filter(line => line.kind === 'instance').map(line => line.key))
      .toEqual(['gpi:1:1'])
  })

  it('聚焦组忽略祖先和自身折叠，直接成员不缩进，子组从根深度重新计算', () => {
    const groupTree = [
      makeGroup(1, '根', null, []),
      makeGroup(2, '目标', 1, [1, 2]),
      makeGroup(3, '下级', 2, []),
      makeGroup(4, '末级', 3, [3]),
      makeGroup(5, '无关', null, []),
    ]
    const args = { rows, groupTree, focusId: 2, folderPins: { '2': [2] }, hideEmpty: true }
    const collapsedGroups = { 'igroup:1': true, 'igroup:2': true, 'igroup:3': true }
    const treeLines = buildGroupTreeLines({ ...args, collapsedGroups })
    expect(treeLines.map((line) => [line.key, line.depth])).toEqual([
      ['gpi:2:2', -1], ['gph:2', -1], ['gi:2:1', -1], ['g:3', 0],
    ])
    const flat = flattenSidebarLines({ mode: 'groupTree', sections: [], treeLines })
    expect(flat).toMatchObject([
      { groupId: 2, indent: 0, pinScope: 'folder' },
      { kind: 'folder-pin-head', depth: -1 },
      { groupId: 2, indent: 0 },
      { kind: 'group-branch', depth: 0, collapsed: true, count: 1 },
    ])
    expect(buildGroupTreeLines(args).slice(-2).map((line) => [line.key, line.depth]))
      .toEqual([['g:4', 1], ['gi:4:3', 1]])
    expect(buildGroupTreeLines({ ...args, focusId: 99 })).toEqual(buildGroupTreeLines({ ...args, focusId: null }))
  })

  it('未分组独立排序折叠，折叠组的成员不回流，孤立环中的实例仍可见', () => {
    const groupTree = [
      makeGroup(1, '父', null, []),
      makeGroup(2, '子', 1, [1]),
      makeGroup(3, '环', 3, [2]),
    ]
    const input = [rows[0]!, rows[1]!, row({ ...instances[2]!, serverPort: 8080 })]
    const args = { rows: input, groupTree, sort: 'port' as const, label: labels.ungrouped }
    const visible = buildUngroupedLines({ ...args, collapsedGroups: { 'igroup:1': true } })
    expect(visible).toMatchObject([
      { kind: 'section-head', branchKey: 'section:ungrouped:groupTree', label: '未分组', count: 2 },
      { kind: 'server', row: input[2], indent: 0 },
      { kind: 'server', row: input[1], indent: 0 },
    ])
    const collapsedGroups = { 'section:ungrouped:groupTree': true }
    expect(buildUngroupedLines({ ...args, label: 'Ungrouped', collapsedGroups }))
      .toMatchObject([{ kind: 'section-head', label: 'Ungrouped', count: 2, collapsed: true }])
    expect(buildUngroupedLines({ ...args, rows: [rows[0]!] })).toEqual([])
    expect(buildUngroupedLines({ ...args, groupTree: [] })[0]).toMatchObject({ count: 3 })
  })

  it('文件树的重复成员只显示一次，置顶与普通行共用相同的归属和计数', () => {
    const lines = buildGroupTreeLines({
      rows,
      groupTree: [makeGroup(10, '根', null, [1, 2]), makeGroup(11, '分区', 10, [2, 1, 2, 1])],
      folderPins: { '11': [2, 2] },
    })
    expect(lines.filter((line) => line.kind === 'instance').map((line) => rowId(line.row))).toEqual([2, 1])
    expect(lines.filter((line) => line.kind === 'group').map((line) => line.count)).toEqual([2, 2])
  })

  it('不可达的循环分组不抢占正常节点里的实例，孤立的分组按根节点展示', () => {
    const groupTree = [
      makeGroup(1, '正常', null, [1]),
      makeGroup(2, '循环', 3, [1]),
      makeGroup(3, '循环子组', 2, []),
      makeGroup(4, '孤立', 99, [2]),
    ]
    const tree = buildGroupTreeLines({ rows, groupTree })
    expect(tree.filter((line) => line.kind === 'instance').map((line) => rowId(line.row))).toEqual([1, 2])
  })

  it('文件树模式：同层多组归属按稳定顺序落一组，组计数与可见实例一致', () => {
    const groupTree = [
      makeGroup(20, '根', null, [1, 2]),
      makeGroup(21, '甲', 20, [1]),
      makeGroup(22, '乙', 20, [1, 2]),
    ]
    const treeLines = buildGroupTreeLines({ rows, groupTree })
    const instanceLines = treeLines.filter((line) => line.kind === 'instance')
    expect(instanceLines.map((line) => rowId(line.row))).toEqual([1, 2])
    expect(instanceLines.map((line) => line.node.id)).toEqual([21, 22])
    expect(treeLines.find((line) => line.kind === 'group' && line.node.id === 21)?.count).toBe(1)
    expect(treeLines.find((line) => line.kind === 'group' && line.node.id === 22)?.count).toBe(1)
    expect(treeLines.find((line) => line.kind === 'group' && line.node.id === 20)?.count).toBe(2)
  })

  it('显式置顶优先于默认归属，取消后回到最深分组，非成员的旧置顶不生效', () => {
    const groupTree = [
      makeGroup(10, '根', null, [1]),
      makeGroup(11, '分区', 10, [1, 2]),
      makeGroup(12, '其他', null, []),
    ]
    const pinned = buildGroupTreeLines({ rows, groupTree, folderPins: { '10': [1], '12': [2] } })
    expect(pinned.filter((line) => line.kind === 'instance').map((line) => [
      rowId(line.row), line.node.id, line.pinScope,
    ])).toEqual([[1, 10, 'folder'], [2, 11, undefined]])
    expect(pinned.filter((line) => line.kind === 'group').map((line) => line.count)).toEqual([2, 1, 0])

    const normal = buildGroupTreeLines({ rows, groupTree })
    expect(normal.filter((line) => line.kind === 'instance').map((line) => line.node.id)).toEqual([11, 11])
  })

  it('多份旧置顶按深度和接口顺序只显示一次，折叠目标组不会把成员移回其他组', () => {
    const groupTree = [
      makeGroup(10, '根', null, [1]),
      makeGroup(12, '首组', 10, [1]),
      makeGroup(11, '次组', 10, [1]),
    ]
    const folderPins = { '10': [1], '11': [1], '12': [1] }
    const shown = buildGroupTreeLines({ rows, groupTree, folderPins })
    expect(shown.filter((line) => line.kind === 'instance').map((line) => line.node.id)).toEqual([12])

    const folded = buildGroupTreeLines({ rows, groupTree, folderPins, collapsedGroups: { 'igroup:12': true } })
    expect(folded.filter((line) => line.kind === 'instance')).toHaveLength(0)
    expect(folded.filter((line) => line.kind === 'group').map((line) => [line.node.id, line.count]))
      .toEqual([[10, 1], [11, 0], [12, 1]])
  })

  it('文件树：置顶成员在分隔线上方、普通成员在下方；顺序保留置顶偏好', () => {
    const groupTree = [
      makeGroup(1, '华东', null, [1, 2]),
      makeGroup(2, '小区A', 1, [3]),
    ]
    const treeLines = buildGroupTreeLines({ rows, groupTree, folderPins: { '1': [2, 1] } })
    expect(treeLines.map((line) => line.key)).toEqual(['g:1', 'gpi:1:2', 'gpi:1:1', 'gph:1', 'g:2', 'gi:2:3'])
    const head = treeLines.find((line) => line.kind === 'folder-pin-head')
    expect(head?.kind === 'folder-pin-head' && head.count).toBe(2)
    expect(head?.kind === 'folder-pin-head' && head.empty).toBe(false)
    const pinned = treeLines.filter((line) => line.kind === 'instance' && line.pinScope === 'folder')
    expect(pinned.map((line) => (line.kind === 'instance' ? rowId(line.row) : 0))).toEqual([2, 1])
    const normal = treeLines.find((line) => line.key === 'gi:2:3')
    expect(normal?.kind === 'instance' && normal.pinScope).toBeUndefined()

    const flat = flattenSidebarLines({ mode: 'groupTree', sections: [], treeLines })
    expect(flat.map((line) => line.kind)).toEqual([
      'group-branch',
      'server',
      'server',
      'folder-pin-head',
      'group-branch',
      'server',
    ])
    const flatHead = flat[3]
    expect(flatHead?.kind === 'folder-pin-head' && flatHead.count).toBe(2)
    const flatPinned = flat[1]
    expect(flatPinned?.kind === 'server' && flatPinned.pinScope).toBe('folder')
    expect(flatPinned?.kind === 'server' && flatPinned.groupId).toBe(1)
    expect(flatPinned?.kind === 'server' && flatPinned.indent).toBe(1)
  })

  it('文件树：空置顶文件夹在拖动实例时出现紧凑落点行，不拖动时不占行', () => {
    const groupTree = [makeGroup(1, '空组', null, [])]
    const idle = buildGroupTreeLines({ rows, groupTree })
    expect(idle.map((line) => line.key)).toEqual(['g:1'])

    const dragging = buildGroupTreeLines({ rows, groupTree, draggingInstanceId: 1 })
    expect(dragging.map((line) => line.key)).toEqual(['g:1', 'gph:1'])
    const head = dragging.find((line) => line.kind === 'folder-pin-head')
    expect(head?.kind === 'folder-pin-head' && head.empty).toBe(true)
    expect(head?.kind === 'folder-pin-head' && head.count).toBe(0)

    const collapsed = buildGroupTreeLines({
      rows,
      groupTree,
      draggingInstanceId: 1,
      collapsedGroups: { 'igroup:1': true },
    })
    expect(collapsed.map((line) => line.key)).toEqual(['g:1'])
  })

  it('文件树为空时铺平结果为空（不产生占位行）', () => {
    expect(flattenSidebarLines({ mode: 'groupTree', sections: [], treeLines: [] })).toEqual([])
  })

  it('分组树折叠：折叠的组只保留组头，其成员与子组不输出', () => {
    const groupTree = [
      makeGroup(1, '华东', null, [1]),
      makeGroup(2, '小区A', 1, [2]),
      makeGroup(3, '空组', null, []),
    ]
    const expanded = buildGroupTreeLines({ rows, groupTree })
    expect(expanded.map((line) => line.key)).toEqual(['g:1', 'gi:1:1', 'g:2', 'gi:2:2', 'g:3'])
    const root = expanded.find((line) => line.key === 'g:1')
    expect(root?.kind === 'group' && root.hasChildren).toBe(true)
    expect(root?.kind === 'group' && root.collapsed).toBe(false)

    const collapsed = buildGroupTreeLines({ rows, groupTree, collapsedGroups: { 'igroup:1': true } })
    expect(collapsed.map((line) => line.key)).toEqual(['g:1', 'g:3'])
    const rootCollapsed = collapsed.find((line) => line.key === 'g:1')
    expect(rootCollapsed?.kind === 'group' && rootCollapsed.collapsed).toBe(true)
    expect(rootCollapsed?.kind === 'group' && rootCollapsed.count).toBe(2)
  })
})

describe('自由模式行构建', () => {
  const instances = [makeInstance(1, 'alpha'), makeInstance(2, 'beta'), makeInstance(3, 'gamma')]
  const rows = instances.map(row)

  it('按布局顺序输出根实例/文件夹头/文件夹成员，并保留未加载条目', () => {
    const layout: SidebarFreeLayout = {
      version: 1,
      root: [
        { type: 'instance', instanceId: 1 },
        { type: 'folder', id: 'f1', name: '我的文件夹', items: [2, 99], pinned: [] },
      ],
    }
    const lines = buildFreeLayoutLines({ rows, layout })
    // 3 尚未纳入布局 → 动态追加到根末尾；99 未加载 → 保留在布局但不输出行。
    expect(lines.map((line) => line.kind)).toEqual(['server', 'free-folder', 'server', 'server'])
    expect(lines[0]?.kind === 'server' && rowId(lines[0].row)).toBe(1)
    const head = lines[1]
    expect(head?.kind === 'free-folder' && head.folder.id).toBe('f1')
    expect(head?.kind === 'free-folder' && head.count).toBe(1)
    const member = lines[2]
    expect(member?.kind === 'server' && rowId(member.row)).toBe(2)
    expect(member?.kind === 'server' && member.folderId).toBe('f1')
    expect(member?.kind === 'server' && member.indent).toBe(1)
    expect(lines[3]?.kind === 'server' && rowId(lines[3].row)).toBe(3)

    // 铺平入口在 free 模式下直接返回 freeLines。
    expect(flattenSidebarLines({ mode: 'free', sections: [], treeLines: [], freeLines: lines })).toBe(lines)
  })

  it('自由模式文件夹内置顶：置顶成员在分隔线上方、普通成员在下方', () => {
    const layout: SidebarFreeLayout = {
      version: 1,
      root: [
        { type: 'folder', id: 'f1', name: '甲', items: [1, 2], pinned: [2] },
        { type: 'folder', id: 'f2', name: '乙', items: [3], pinned: [] },
      ],
    }
    const lines = buildFreeLayoutLines({ rows, layout })
    expect(lines.map((line) => line.key)).toEqual([
      'free:folder:f1',
      'free:fpi:f1:2',
      'free:fph:f1',
      'free:fi:f1:1',
      'free:folder:f2',
      'free:fi:f2:3',
    ])
    const pinRow = lines[1]
    expect(pinRow?.kind === 'server' && pinRow.pinScope).toBe('folder')
    expect(pinRow?.kind === 'server' && pinRow.folderId).toBe('f1')
    const head = lines[2]
    expect(head?.kind === 'free-folder-pin-head' && head.count).toBe(1)
    expect(head?.kind === 'free-folder-pin-head' && head.empty).toBe(false)

    // 无置顶成员但正在拖动实例：空文件夹也输出紧凑落点头；不拖动不占行。
    const dragging = buildFreeLayoutLines({ rows, layout, draggingInstanceId: 1 })
    expect(dragging.map((line) => line.key)).toContain('free:fph:f2')
    expect(
      dragging.find((line) => line.kind === 'free-folder-pin-head' && line.folder.id === 'f2'),
    ).toMatchObject({ count: 0, empty: true })
  })

  it('折叠文件夹只保留文件夹头；可见未纳入布局的实例追加到根末尾', () => {
    const layout: SidebarFreeLayout = {
      version: 1,
      root: [{ type: 'folder', id: 'f1', name: '甲', items: [1], pinned: [] }],
    }
    const collapsed = buildFreeLayoutLines({
      rows,
      layout,
      collapsedGroups: { [freeFolderBranchKey('f1')]: true },
    })
    expect(collapsed.map((line) => line.key)).toEqual([
      'free:folder:f1',
      'free:u:2',
      'free:u:3',
    ])
  })

  it('文件夹级置顶（folderPinned=true）优先显示在最前，保持其余顺序', () => {
    const layout: SidebarFreeLayout = {
      version: 1,
      root: [
        { type: 'folder', id: 'f1', name: '甲', items: [1], pinned: [] },
        { type: 'folder', id: 'f2', name: '乙', items: [2], pinned: [], folderPinned: true },
      ],
    }
    const lines = buildFreeLayoutLines({ rows, layout })
    expect(lines.map((line) => line.key)).toEqual([
      'free:folder:f2',
      'free:fi:f2:2',
      'free:folder:f1',
      'free:fi:f1:1',
      'free:u:3',
    ])
  })

  it('空布局下全部可见实例按当前顺序展示', () => {
    const lines = buildFreeLayoutLines({ rows, layout: emptySidebarFreeLayout() })
    expect(lines.map((line) => line.kind)).toEqual(['server', 'server', 'server'])
    expect(lines.map((line) => (line.kind === 'server' ? rowId(line.row) : 0))).toEqual([1, 2, 3])
  })
})

describe('分组拖拽防环与合并候选', () => {
  const groupTree = [
    makeGroup(1, '华东', null, []),
    makeGroup(2, '小区A', 1, []),
    makeGroup(3, '子区A1', 2, []),
    makeGroup(4, '华南', null, []),
  ]

  it('isGroupInSubtree：自身与后代命中，兄弟与祖先不命中', () => {
    expect(isGroupInSubtree(groupTree, 1, 1)).toBe(true)
    expect(isGroupInSubtree(groupTree, 1, 3)).toBe(true)
    expect(isGroupInSubtree(groupTree, 1, 4)).toBe(false)
    expect(isGroupInSubtree(groupTree, 3, 1)).toBe(false)
  })

  it('canReparentGroup：禁止移入自身/后代，允许移入其它组或移到根', () => {
    expect(canReparentGroup(groupTree, 1, 1)).toBe(false)
    expect(canReparentGroup(groupTree, 1, 2)).toBe(false)
    expect(canReparentGroup(groupTree, 1, 3)).toBe(false)
    expect(canReparentGroup(groupTree, 1, 4)).toBe(true)
    expect(canReparentGroup(groupTree, 1, null)).toBe(true)
    expect(canReparentGroup(groupTree, 999, 4)).toBe(false)
  })

  it('canMergeGroupInto / mergeTargetGroups：排除源自身及其子树', () => {
    expect(canMergeGroupInto(groupTree, 1, 1)).toBe(false)
    expect(canMergeGroupInto(groupTree, 1, 2)).toBe(false)
    expect(canMergeGroupInto(groupTree, 1, 4)).toBe(true)
    expect(canMergeGroupInto(groupTree, 2, 4)).toBe(true)
    expect(mergeTargetGroups(groupTree, 1).map((g) => g.id)).toEqual([4])
    expect(mergeTargetGroups(groupTree, 4).map((g) => g.id).sort((a, b) => a - b)).toEqual([1, 2, 3])
  })
})

it('计算合并候选只扫描一次分组关系，包含多级子树与环时也能终止', () => {
  let reads = 0
  const groups = Array.from({ length: 300 }, (_, i) => {
    const parent = i === 0 ? 3 : i < 3 ? i : null
    return {
      ...makeGroup(i + 1, String(i), parent, []),
      get parentId() {
        reads++
        return parent
      },
    }
  })
  const targets = mergeTargetGroups(groups, 1)
  expect(targets).toHaveLength(groups.length - 3)
  expect(targets.every((node) => node.id > 3)).toBe(true)
  expect(reads).toBeLessThanOrEqual(groups.length * 4)
  expect(mergeTargetGroups(groups, 500)).toEqual([])
})
