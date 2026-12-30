import { useTranslation } from 'react-i18next'
import { Coffee, Pencil, Radar } from 'lucide-react'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@jianmanager/ui/components/sheet'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { Segments, Segment } from '@jianmanager/ui/components/layout'
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@jianmanager/ui/components/dialog'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import NodeJDKTab from '@/components/nodes/NodeJDKTab'
import NodeRuntimeSection from '@/components/views/nodes/NodeRuntimeSection'
import { useScanRuntimes, useRegisterRuntime } from '@/api/runtimes'
import { toast } from 'sonner'
import type { RuntimeInventoryRow } from '@/lib/nodes/runtime-inventory'
import { useState } from 'react'

export type RuntimeAddTab = 'jdk' | 'register' | 'scan'

export interface RuntimeAddDrawerProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  nodeId: number
  online: boolean
  tab: RuntimeAddTab
  onTab: (next: RuntimeAddTab) => void
  /** 正在编辑的运行时行（null=不编辑）。 */
  editing: RuntimeInventoryRow | null
  onCloseEdit: () => void
  onSaveEdit: (
    id: number,
    body: { vendor: string; majorVersion: number; version: string; arch: string; path: string },
  ) => Promise<boolean>
  /** 待删除行（null=不删除）。 */
  pendingDelete: RuntimeInventoryRow | null
  onCloseDelete: () => void
  onConfirmDelete: () => void
  deleting?: boolean
  saving?: boolean
}

export function RuntimeAddDrawer({
  open,
  onOpenChange,
  nodeId,
  online,
  tab,
  onTab,
  editing,
  onCloseEdit,
  onSaveEdit,
  pendingDelete,
  onCloseDelete,
  onConfirmDelete,
  deleting = false,
  saving = false,
}: RuntimeAddDrawerProps) {
  const { t } = useTranslation()
  const scan = useScanRuntimes(nodeId)
  const register = useRegisterRuntime(nodeId)

  const editingJDK = editing && editing.type === 'jdk' ? editing : null
  const deleteConfirmText = pendingDelete?.managed
    ? pendingDelete.type === 'jdk'
      ? `${pendingDelete.name} ${pendingDelete.majorVersion}`
      : pendingDelete.name
    : undefined

  /** JDK 段：直接把受控视图挂进来（下载 + 登记两件事都在它的内部分段里）。 */
  const jdkSection = (
    <NodeJDKTab
      nodeId={nodeId}
      initialTab={tab === 'register' ? 'register' : 'install'}
      // key 带上 tab：从「登记」切到「下载」时重新挂载，让 initialTab 生效。
      key={`jdk-${tab}`}
    />
  )

  return (
    <>
      <Sheet open={open} onOpenChange={onOpenChange}>
        <SheetContent side="right" className="flex w-full flex-col gap-0 p-0 sm:max-w-2xl">
          <SheetHeader className="border-b px-4 py-3">
            <SheetTitle className="flex items-center gap-2 text-base">
              <Coffee className="size-4" />
              {t('nodes.runtime.addRuntime', '新增运行时')}
            </SheetTitle>
            <SheetDescription className="text-xs">
              {t(
                'nodes.runtime.addRuntimeHint',
                '安装 JDK、登记已有 JDK 或扫描节点常见安装路径。',
              )}
            </SheetDescription>
          </SheetHeader>

          <div className="border-b px-4 py-2">
            <Segments aria-label={t('nodes.runtime.addTabs', '新增方式')}>
              <Segment active={tab === 'jdk'} onClick={() => onTab('jdk')} data-testid="runtime-add-jdk">
                <Coffee className="mr-1 inline size-3.5" aria-hidden />
                {t('nodes.runtime.add.jdk', '安装 JDK')}
              </Segment>
              <Segment active={tab === 'register'} onClick={() => onTab('register')} data-testid="runtime-add-register">
                {t('nodes.runtime.add.register', '登记已有 JDK')}
              </Segment>
              <Segment active={tab === 'scan'} onClick={() => onTab('scan')} data-testid="runtime-add-scan">
                <Radar className="mr-1 inline size-3.5" aria-hidden />
                {t('nodes.runtime.add.scan', '扫描发现')}
              </Segment>
            </Segments>
          </div>

          <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
            {!online && (
              <p role="alert" className="mb-2 rounded-md border border-status-warning/40 bg-status-warning/10 px-2.5 py-1.5 text-[11px] text-status-warning">
                {t('nodes.runtime.offlineHint', '节点离线：安装与扫描需要节点在线才能执行。')}
              </p>
            )}

            {tab !== 'scan' ? jdkSection : (
              <NodeRuntimeSection
                onScan={async () => {
                  try {
                    return await scan.mutateAsync(['jdk'])
                  } catch (err) {
                    toast.error(
                      (err as { response?: { data?: { message?: string } } })?.response?.data?.message ||
                        t('nodes.runtimeLib.scanFailed', '扫描失败'),
                    )
                    return null
                  }
                }}
                onRegister={async (picked) => {
                  let ok = 0
                  for (const c of picked) {
                    try {
                      await register.mutateAsync({
                        type: 'jdk',
                        vendor: c.vendor,
                        majorVersion: c.majorVersion,
                        version: c.version,
                        arch: c.arch,
                        path: c.path,
                      })
                      ok++
                    } catch (err) {
                      toast.error(
                        `${c.path}: ${(err as { response?: { data?: { message?: string } } })?.response?.data?.message || t('nodes.runtimeLib.registerFailed', '入库失败')}`,
                      )
                    }
                  }
                  if (ok > 0) toast.success(t('nodes.runtimeLib.registerSuccess', { count: ok, defaultValue: '已入库 {{count}} 条运行时' }))
                  return ok
                }}
              />
            )}
          </div>
        </SheetContent>
      </Sheet>

      {/* 编辑登记信息：只在 JDK 行出现（其它类型没有厂商/架构这些可编辑字段）。 */}
      <Dialog
        open={editingJDK !== null}
        onOpenChange={(o) => {
          if (!o) onCloseEdit()
        }}
      >
        <DialogContent className="max-h-[90dvh] max-w-md overflow-y-auto">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2">
              <Pencil className="size-4" />
              {t('nodes.jdkEdit', '编辑 JDK 登记信息')}
            </DialogTitle>
          </DialogHeader>
          {editingJDK && (
            <JDKEditDialogBody
              key={editingJDK.id}
              editing={editingJDK}
              saving={saving}
              onClose={onCloseEdit}
              onSave={onSaveEdit}
            />
          )}
        </DialogContent>
      </Dialog>

      {/* 删除确认：托管项会连同文件一起删，所以要逐字输入名称。 */}
      <DangerConfirm
        open={pendingDelete !== null}
        title={
          pendingDelete?.managed
            ? t('nodes.runtimeLib.deleteManagedTitle', '删除托管运行时及其文件?')
            : t('nodes.runtimeLib.deleteRecordTitle', '删除运行时登记记录?')
        }
        description={
          pendingDelete?.managed
            ? t('nodes.runtimeLib.deleteManagedDesc', '这是平台一键安装的托管运行时，删除将同时清除节点上的整个安装目录，不可恢复。')
            : t('nodes.runtimeLib.deleteRecordDesc', '外部登记的运行时仅删除平台记录，不影响磁盘上的文件。')
        }
        confirmLabel={t('common.delete', '删除')}
        confirmText={deleteConfirmText}
        pending={deleting}
        onConfirm={onConfirmDelete}
        onCancel={onCloseDelete}
      />
    </>
  )
}

/** 独立挂载的 JDK 编辑表单体：通过 key={editing.id} 保证每次打开/切换 JDK 草稿自动重置。 */
function JDKEditDialogBody({
  editing,
  saving,
  onClose,
  onSave,
}: {
  editing: RuntimeInventoryRow
  saving: boolean
  onClose: () => void
  onSave: RuntimeAddDrawerProps['onSaveEdit']
}) {
  const { t } = useTranslation()
  const [draft, setDraft] = useState({
    vendor: editing.name,
    majorVersion: String(editing.majorVersion),
    version: editing.version,
    arch: editing.arch,
    path: editing.path,
  })
  const valid = Object.values(draft).every(value => value.trim()) &&
    /^[1-9]\d*$/.test(draft.majorVersion) && Number(draft.majorVersion) <= 2147483647

  return (
    <>
      <div className="space-y-2">
        {(
          [
            ['vendor', t('nodes.jdkVendor', '厂商')],
            ['majorVersion', t('nodes.jdkMajor', '大版本')],
            ['version', t('artifactCache.jdkVersionPick', '具体版本')],
            ['arch', t('nodes.jdkArch', '架构')],
            ['path', t('nodes.jdkPath', '路径')],
          ] as const
        ).map(([key, label]) => (
          <label key={key} className="block space-y-1">
            <span className="text-xs font-medium">{label}</span>
            <Input
              value={draft[key]}
              disabled={saving || (editing.managed && key === 'path')}
              aria-invalid={!draft[key].trim() || (key === 'majorVersion' && !/^[1-9]\d*$/.test(draft.majorVersion))}
              onChange={(e) => setDraft((prev) => ({ ...prev, [key]: e.target.value }))}
              className="h-8"
            />
          </label>
        ))}
      </div>
      <DialogFooter>
        <Button variant="outline" disabled={saving} onClick={onClose}>
          {t('common.cancel', '取消')}
        </Button>
        <Button
          disabled={saving || !valid}
          onClick={() => {
            void onSave(editing.id, {
              vendor: draft.vendor.trim(),
              majorVersion: Number(draft.majorVersion),
              version: draft.version.trim(),
              arch: draft.arch.trim(),
              path: draft.path.trim(),
            })
          }}
        >
          {t('common.save', '保存')}
        </Button>
      </DialogFooter>
    </>
  )
}

export default RuntimeAddDrawer
