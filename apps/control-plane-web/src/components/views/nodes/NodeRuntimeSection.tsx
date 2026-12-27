import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Coffee, Radar } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Badge } from '@jianmanager/ui/components/badge'
import { Checkbox } from '@jianmanager/ui/components/checkbox'
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@jianmanager/ui/components/dialog'
import { scrollableDialogContentClass, ScrollableDialogBody } from '@jianmanager/ui/components/scrollable-dialog'
import { cn } from '@jianmanager/ui'
import { Spinner } from '@jianmanager/ui/components/spinner'

/** 扫描发现的候选 JDK。 */
export interface RuntimeCandidateView {
  type: string
  vendor: string
  majorVersion: number
  version: string
  arch: string
  path: string
  /** 已在库中：候选禁勾并标注。 */
  alreadyRegistered?: boolean
}

export interface NodeRuntimeSectionProps {
  /** 扫描发现候选。成功回传列表；失败回 null（视图据此关闭模态）。 */
  onScan: () => Promise<RuntimeCandidateView[] | null>
  /** 登记选中的候选（逐条 POST）。回传成功条数，供视图决定提示与是否关闭模态。 */
  onRegister: (picked: RuntimeCandidateView[]) => Promise<number>
}

export default function NodeRuntimeSection({
  onScan,
  onRegister,
}: NodeRuntimeSectionProps) {
  const { t } = useTranslation()

  const [scanOpen, setScanOpen] = useState(false)
  const [scanning, setScanning] = useState(false)
  const [candidates, setCandidates] = useState<RuntimeCandidateView[] | null>(null)
  const [checked, setChecked] = useState<Record<string, boolean>>({})
  const [registering, setRegistering] = useState(false)

  const selectedCount = useMemo(() => Object.values(checked).filter(Boolean).length, [checked])

  // 打开模态即扫描（重扫也走这里）：候选与勾选态清零重建。
  const runScan = async () => {
    setCandidates(null)
    setChecked({})
    setScanning(true)
    const list = await onScan()
    setScanning(false)
    if (list) setCandidates(list.filter((c) => c.type === 'jdk'))
    else setScanOpen(false)
  }

  const openScan = () => {
    setScanOpen(true)
    void runScan()
  }

  // 扫描与登记只处理 JDK，旧节点返回的其他类型不展示。
  const onRegisterSelected = async () => {
    const picked = (candidates ?? []).filter((c) => checked[c.path])
    if (picked.length === 0) return
    setRegistering(true)
    const okCount = await onRegister(picked)
    setRegistering(false)
    if (okCount > 0) setScanOpen(false)
  }

  return (
    <div className="space-y-3">
      {/*
        标题由外层 Panel 提供，这里只留说明 + 操作。
        原先还有 `border-t pt-4`：那是「接在 JDK 列表后面」时的分隔线，
        现在它自成一块面板，这条线会变成顶部一道多余的横线。
      */}
      <div className="flex items-center justify-between gap-2">
        <p className="text-xs text-muted-foreground">{t('nodes.runtimeLib.subtitle')}</p>
        <div className="flex items-center gap-2">
          <Button variant="outline" size="sm" onClick={openScan}>
            <Radar className="size-4" />
            {t('nodes.runtimeLib.scan')}
          </Button>
        </div>
      </div>

      {/* 扫描发现模态：scrollable-dialog 壳（头/脚固定、候选超高内部滚动） */}
      <Dialog open={scanOpen} onOpenChange={setScanOpen}>
        <DialogContent className={cn(scrollableDialogContentClass, 'sm:max-w-xl')}>
          <DialogHeader>
            <DialogTitle>{t('nodes.runtimeLib.scanTitle')}</DialogTitle>
          </DialogHeader>
          <ScrollableDialogBody className="space-y-2">
            {scanning ? (
              <p className="flex items-center gap-2 py-6 text-sm text-muted-foreground">
                <Spinner />
                {t('nodes.runtimeLib.scanning')}
              </p>
            ) : !candidates || candidates.length === 0 ? (
              <p className="py-6 text-center text-sm text-muted-foreground">{t('nodes.runtimeLib.scanEmpty')}</p>
            ) : (
              candidates.map((c) => (
                <label
                  key={`${c.type}-${c.path}`}
                  className={cn(
                    'flex items-center gap-3 rounded-md border px-3 py-2',
                    c.alreadyRegistered ? 'opacity-60' : 'cursor-pointer hover:bg-muted/40',
                  )}
                >
                  <Checkbox
                    checked={!!checked[c.path]}
                    disabled={c.alreadyRegistered}
                    onCheckedChange={(v) => setChecked((prev) => ({ ...prev, [c.path]: v === true }))}
                    aria-label={c.path}
                  />
                  <Coffee className="size-4 shrink-0 text-muted-foreground" />
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2">
                      <Badge variant="secondary" className="bg-accent font-medium text-primary">
                        JDK
                      </Badge>
                      <span className="text-sm font-medium">
                        {c.vendor} {c.majorVersion}
                      </span>
                      <span className="text-xs text-muted-foreground">
                        {[c.version, c.arch].filter(Boolean).join(' · ')}
                      </span>
                    </div>
                    <p className="truncate font-mono text-xs text-muted-foreground" title={c.path}>
                      {c.path}
                    </p>
                  </div>
                  {c.alreadyRegistered && (
                    <span className="whitespace-nowrap rounded-full border px-2 py-0.5 text-xs text-muted-foreground">
                      {t('nodes.runtimeLib.alreadyRegistered')}
                    </span>
                  )}
                </label>
              ))
            )}
          </ScrollableDialogBody>
          <DialogFooter>
            <Button variant="outline" onClick={() => setScanOpen(false)}>
              {t('common.cancel')}
            </Button>
            <Button onClick={() => void onRegisterSelected()} disabled={selectedCount === 0 || registering}>
              {registering && <Spinner />}
              {t('nodes.runtimeLib.register', { count: selectedCount })}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  )
}
