import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Loader2, Radar } from 'lucide-react'

import { Button } from '@jianmanager/ui/components/button'
import { Card } from '@jianmanager/ui/components/card'
import { NativeSelect } from '@jianmanager/ui/components/native-select'
import { cn } from '@jianmanager/ui'
import { probeResultUnknown } from '@/lib/instances/probe-deployment'
import type { ProbeUpdateCardData } from '@/components/views/instances/MetricsSegment'

type ProbeRuntime = Pick<ProbeUpdateCardData, 'connectionUnknown' | 'bridgeConnected' | 'metricsActive' | 'runningVersion'>

function probeStatusLabel(data: ProbeRuntime) {
  if (data.connectionUnknown) return 'probe.connectionUnknown'
  if (data.bridgeConnected) return 'probe.connected'
  return data.metricsActive ? 'probe.metricsActive' : 'probe.disconnected'
}

function RunningVersionRow({ version }: { version?: string }) {
  const { t } = useTranslation()
  return (
    <div className="flex items-start justify-between gap-3">
      <dt className="shrink-0 text-muted-foreground">{t('probe.runningVersion')}</dt>
      <dd className="min-w-0 break-all text-right font-mono text-foreground">
        {version || t('probe.unknownVersion')}
      </dd>
    </div>
  )
}

/** 代理上的插件桥可独立连接，但面板只向后端服下发探针。 */
export function ProxyProbeStatus({ data }: { data: ProbeRuntime }) {
  const { t } = useTranslation()
  return (
    <Card data-testid="probe-settings-card" className="min-w-0 space-y-3 p-4">
      <div className="flex items-center gap-2 text-sm font-semibold">
        <Radar className="size-4" aria-hidden="true" />
        {t(probeStatusLabel(data))}
      </div>
      <dl className="text-xs">
        <RunningVersionRow version={data.runningVersion} />
      </dl>
      <p className="text-xs text-muted-foreground">{t('probe.proxyReadOnly')}</p>
    </Card>
  )
}

/**
 * 探针设置分区的展示层（无取数）：与监控页共用同一份状态语义，但改为设置工作台卡片排版。
 * 数据与回调全部由应用侧 `ProbeSettingsSegment` 注入，避免设置页再次出现一层同名 Panel 标题。
 */
export function ProbeSettingsCard({
  instanceId,
  data,
  onUpdate,
  onVersionChange,
  notify,
}: {
  instanceId: number
  data: ProbeUpdateCardData
  onUpdate: (restart: boolean) => Promise<{ restarted: boolean }>
  onVersionChange: (versionId: number) => Promise<void>
  notify: (kind: 'success' | 'error', message: string) => void
}) {
  const { t } = useTranslation()
  const [noticeVisible, setNoticeVisible] = useState(false)
  const probeRunning = !data.connectionUnknown && (data.bridgeConnected || data.metricsActive)
  const statusLabel = t(probeStatusLabel(data))

  const showNotice = () => {
    setNoticeVisible(true)
    window.setTimeout(() => setNoticeVisible(false), 2400)
  }

  const doUpdate = async (restart: boolean) => {
    try {
      const r = await onUpdate(restart)
      notify('success', r.restarted ? t('probe.updatedRestarted') : t('probe.updatedPending'))
      showNotice()
    } catch (e) {
      if (probeResultUnknown(e)) {
        notify('error', t('probe.updateUnknown'))
        return
      }
      const msg = (e as { response?: { data?: { message?: string } } })?.response?.data?.message
      notify('error', msg ? `${t('probe.updateFailed')}：${msg}` : t('probe.updateFailed'))
    }
  }
  const changeVersion = async (value: string) => {
    try {
      await onVersionChange(Number(value))
      notify('success', t('probe.versionChanged'))
      showNotice()
    } catch (e) {
      if (probeResultUnknown(e)) {
        notify('error', t('probe.updateUnknown'))
        return
      }
      const msg = (e as { response?: { data?: { message?: string } } })?.response?.data?.message
      notify('error', msg || t('probe.versionChangeFailed'))
    }
  }

  return (
    <div data-testid="probe-settings-card" className="min-w-0 space-y-3">
      {noticeVisible && (
        <div className="flex items-center gap-2 rounded-xl border border-status-success/25 bg-status-success/[0.06] px-3 py-2 text-xs text-status-success">
          <span className="size-1.5 rounded-full bg-status-success" />
          {t('probe.uiSavedNotice', { defaultValue: '探针设置已下发，下次重启生效' })}
        </div>
      )}

      <div
        className={cn(
          'flex flex-wrap items-center justify-between gap-3 rounded-2xl border px-4 py-3',
          probeRunning
            ? 'border-status-success/25 bg-status-success/[0.06]'
            : 'border-status-warning/30 bg-status-warning/[0.06]',
        )}
      >
        <div className="flex min-w-0 items-center gap-3">
          <span
            className={cn(
              'flex size-9 shrink-0 items-center justify-center rounded-full border',
              probeRunning
                ? 'border-status-success/30 bg-status-success/10 text-status-success'
                : 'border-status-warning/30 bg-status-warning/10 text-status-warning',
            )}
          >
            <Radar className="size-4" aria-hidden="true" />
          </span>
          <div className="min-w-0">
            <div className="truncate text-sm font-semibold tracking-[-.01em] text-foreground">{statusLabel}</div>
            <div className="mt-0.5 truncate text-[11px] text-muted-foreground">
              {t('probe.uiStatusHint', { defaultValue: '连接状态来自插件桥与指标采集通道' })}
            </div>
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button
            size="sm"
            variant="outline"
            className="gap-1"
            disabled={!data.versionId || data.updating}
            onClick={() => void doUpdate(false)}
          >
            {data.updating && <Loader2 className="size-3.5 animate-spin" />}
            {t('probe.update')}
          </Button>
          <Button
            size="sm"
            className="gap-1"
            disabled={!data.versionId || data.updating}
            onClick={() => void doUpdate(true)}
          >
            {data.updating && <Loader2 className="size-3.5 animate-spin" />}
            {t('probe.updateRestart')}
          </Button>
        </div>
      </div>

      <div className="grid min-w-0 grid-cols-1 gap-3 xl:grid-cols-[minmax(0,1fr)_minmax(0,.8fr)]">
        <Card className="min-w-0 p-3.5">
          <div className="text-xs font-semibold text-foreground">{t('probe.selectedVersion')}</div>
          <div className="mt-3 space-y-3 text-xs">
            <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
              <span className="min-w-0 break-all font-mono text-lg font-semibold tracking-[-.02em] text-foreground">
                {data.version || '—'}
              </span>
              {data.versionOrigin && (
                <span className="rounded-full border border-border/70 bg-muted/40 px-2 py-0.5 text-[10px] text-muted-foreground">
                  {t(`probe.origin.${data.versionOrigin}`)}
                </span>
              )}
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <label className="text-[11px] text-muted-foreground" htmlFor={`probe-version-${instanceId}`}>
                {t('probe.instanceVersion')}
              </label>
              <NativeSelect
                id={`probe-version-${instanceId}`}
                className="w-full min-w-0 max-w-full text-xs sm:w-auto"
                size="sm"
                value={String(data.selectionVersionId)}
                disabled={data.changing || data.selectableVersions.length === 0}
                onChange={(event) => void changeVersion(event.target.value)}
              >
                <option value="0">
                  {t('probe.inheritVersion', { version: data.resolvedVersion || data.version || '—' })}
                </option>
                {data.selectableVersions.map((version) => (
                  <option key={version.id} value={version.id}>{version.version}</option>
                ))}
              </NativeSelect>
            </div>
            <p className="text-[10px] text-muted-foreground">{t('probe.switchHint')}</p>
          </div>
        </Card>

        <Card className="min-w-0 p-3.5">
          <div className="text-xs font-semibold text-foreground">{t('probe.uiRuntimeTitle', { defaultValue: '运行信息' })}</div>
          <dl className="mt-3 space-y-2 text-[11px]">
            <RunningVersionRow version={data.runningVersion} />
            <div className="flex items-start justify-between gap-3">
              <dt className="text-muted-foreground">{t('probe.uiOrigin')}</dt>
              <dd className="min-w-0 truncate text-right text-foreground">
                {data.versionOrigin ? t(`probe.origin.${data.versionOrigin}`) : '—'}
              </dd>
            </div>
            <div className="flex items-start justify-between gap-3">
              <dt className="text-muted-foreground">{t('probe.lastPushed')}</dt>
              <dd className="min-w-0 truncate text-right text-foreground">
                {data.lastPushedAt ? new Date(data.lastPushedAt).toLocaleString() : '—'}
              </dd>
            </div>
          </dl>
        </Card>
      </div>

      {!data.versionId && (
        <div className="rounded-xl border border-status-warning/30 bg-status-warning/[0.08] px-3 py-2 text-xs text-status-warning">
          {data.versionError || t('probe.noVersion')}
        </div>
      )}
      {!data.connectionUnknown && !probeRunning && data.versionId > 0 && (
        <div className="rounded-xl border border-status-warning/30 bg-status-warning/[0.08] px-3 py-2 text-xs text-status-warning">
          {t('probe.installHint')}
        </div>
      )}
      {data.bridgeConnected && !data.metricsActive && (
        <div className="rounded-xl border border-status-warning/30 bg-status-warning/[0.08] px-3 py-2 text-xs text-status-warning">
          {t('probe.metricsGapHint')}
        </div>
      )}
    </div>
  )
}
