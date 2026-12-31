import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ArrowDown, ArrowUp, FolderInput, FolderMinus } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@jianmanager/ui/components/dialog'
import { buildGroupTree, flattenVisibleGroups, subtreeGroupIds } from '@/lib/instances/instance-group-tree'
import type { InstanceGroupNode } from '@/lib/instances/instance-group'
import { groupPosition, shiftGroup, type GroupPosition } from '@/lib/instances/group-position'

function Destination({ groups, exclude, value, onChange }: {
  groups: InstanceGroupNode[]
  exclude?: number
  value: number | null
  onChange: (id: number | null) => void
}) {
  const { t } = useTranslation()
  const options = useMemo(() => {
    const blocked = new Set(exclude ? subtreeGroupIds(groups, exclude) : [])
    return flattenVisibleGroups(buildGroupTree(groups), {}).filter((row) => !blocked.has(row.id))
  }, [groups, exclude])
  const label = t(exclude ? 'instanceGroups.moveTo' : 'instanceGroups.pickTargetGroup')
  return (
    <select
      className="h-9 w-full min-w-0 rounded-md border bg-background px-2 text-sm"
      aria-label={label} value={value ?? ''} onChange={(event) => onChange(Number(event.target.value) || null)}
    >
      <option value="">{exclude ? t('instanceGroups.root') : label}</option>
      {options.map((row) => (
        <option key={row.id} value={row.id}>{'　'.repeat(row.depth)}{row.name}</option>
      ))}
    </select>
  )
}

export function GroupMoveDialog({ group, groups, onClose, onMove, busy }: {
  group: InstanceGroupNode
  groups: InstanceGroupNode[]
  onClose: () => void
  onMove: (position: GroupPosition) => Promise<void>
  busy: boolean
}) {
  const { t } = useTranslation()
  const [parent, setParent] = useState(group.parentId)
  const up = shiftGroup(groups, group.id, -1)
  const down = shiftGroup(groups, group.id, 1)
  const next = groupPosition(groups, group.id, parent, 'inside')
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="sm:max-w-sm">
        <DialogHeader><DialogTitle className="break-words">{t('instanceGroups.moveTitle', { name: group.name })}</DialogTitle></DialogHeader>
        <div className="grid grid-cols-2 gap-2">
          <Button variant="outline" disabled={busy || !up} onClick={() => up && void onMove(up)}>
            <ArrowUp className="size-4" /> {t('instanceGroups.moveUp')}
          </Button>
          <Button variant="outline" disabled={busy || !down} onClick={() => down && void onMove(down)}>
            <ArrowDown className="size-4" /> {t('instanceGroups.moveDown')}
          </Button>
        </div>
        <label className="space-y-1 text-sm">
          <span>{t('instanceGroups.moveTo')}</span>
          <Destination groups={groups} exclude={group.id} value={parent} onChange={setParent} />
        </label>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>{t('common.cancel')}</Button>
          <Button disabled={!next || busy} onClick={() => next && void onMove(next)}>{t('common.confirm')}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

export function GroupSelectionActions({ groups, groupId, ids, onAdd, onRemove, busy }: {
  groups: InstanceGroupNode[]
  groupId: number | null
  ids: number[]
  onAdd: (groupId: number, ids: number[]) => void
  onRemove: (groupId: number, ids: number[]) => void
  busy: boolean
}) {
  const { t } = useTranslation()
  const [target, setTarget] = useState<number | null>(null)
  const current = groups.find((g) => g.id === groupId)
  const direct = new Set(current?.memberInstanceIds)
  const removable = ids.filter((id) => direct.has(id))
  const destination = groups.find((g) => g.id === target)
  return (
    <div className="shrink-0 space-y-2 border-t pt-2">
      <p className="text-xs text-muted-foreground">{t('instanceGroups.selectedCount', { count: ids.length })}</p>
      <Destination groups={groups} value={destination?.id ?? null} onChange={setTarget} />
      <Button className="w-full" size="sm" disabled={!destination || busy} onClick={() => destination && onAdd(destination.id, ids)}>
        <FolderInput className="size-4" />{t('instanceGroups.addGroup')}
      </Button>
      {current && (
        <Button className="w-full" variant="outline" size="sm" disabled={!removable.length || busy}
          title={t('instanceGroups.removeFromCurrentHint')} onClick={() => onRemove(current.id, removable)}>
          <FolderMinus className="size-4" />{t('instanceGroups.removeFromCurrent')} ({removable.length})
        </Button>
      )}
    </div>
  )
}
