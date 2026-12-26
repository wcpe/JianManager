import { Check, RotateCcw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import {
  INSTANCE_METRIC_KEYS,
  resetInstanceMetricPreferences,
  setInstanceMetricStyle,
  toggleInstanceMetric,
  type InstanceMetricKey,
  type InstanceMetricPreferences,
  type InstanceMetricStyle,
} from '@/lib/instances/instance-metric-prefs'

interface InstanceMetricSettingsPanelProps {
  value: InstanceMetricPreferences
  onChange: (next: InstanceMetricPreferences) => void
  idPrefix?: string
  className?: string
}

const STYLE_OPTIONS: { value: InstanceMetricStyle; labelKey: string; fallback: string }[] = [
  { value: 'labels', labelKey: 'instanceMetricSettings.styleLabels', fallback: '标签' },
  { value: 'curve', labelKey: 'instanceMetricSettings.styleCurve', fallback: '曲线' },
  { value: 'capsule', labelKey: 'instanceMetricSettings.styleCapsule', fallback: '胶囊' },
  { value: 'large', labelKey: 'instanceMetricSettings.styleLarge', fallback: '大数字' },
]

const METRIC_GROUPS: { key: string; labelKey: string; fallback: string; metrics: { key: InstanceMetricKey; labelKey: string; fallback: string }[] }[] = [
  {
    key: 'game',
    labelKey: 'instanceMetricSettings.groupGame',
    fallback: '游戏',
    metrics: [
      { key: 'tps', labelKey: 'instanceMetricSettings.readingTps', fallback: 'TPS' },
      { key: 'mspt', labelKey: 'instanceMetricSettings.readingMspt', fallback: 'MSPT' },
      { key: 'online', labelKey: 'instanceMetricSettings.readingOnline', fallback: '在线玩家' },
    ],
  },
  {
    key: 'cpu',
    labelKey: 'instanceMetricSettings.groupCpu',
    fallback: 'CPU',
    metrics: [{ key: 'cpu', labelKey: 'instanceMetricSettings.readingCpu', fallback: '利用率' }],
  },
  {
    key: 'memory',
    labelKey: 'instanceMetricSettings.groupMemory',
    fallback: '内存',
    metrics: [{ key: 'memory', labelKey: 'instanceMetricSettings.readingMemory', fallback: '占比' }],
  },
  {
    key: 'network',
    labelKey: 'instanceMetricSettings.groupNetwork',
    fallback: '网络',
    metrics: [
      { key: 'netRx', labelKey: 'instanceMetricSettings.readingNetRx', fallback: '下行' },
      { key: 'netTx', labelKey: 'instanceMetricSettings.readingNetTx', fallback: '上行' },
    ],
  },
]

function StylePreview({ style }: { style: InstanceMetricStyle }) {
  if (style === 'labels') {
    return (
      <div className="flex flex-col gap-1 text-[10px]">
        <div className="flex justify-between gap-2"><span className="text-sky-500">CPU</span><b>13%</b></div>
        <div className="flex justify-between gap-2"><span className="text-violet-500">内存</span><b className="text-amber-600">83%</b></div>
      </div>
    )
  }
  if (style === 'capsule') {
    return (
      <div className="flex items-center gap-1.5 text-[10px]">
        <span className="inline-flex items-center gap-1 rounded-full bg-muted px-2 py-1"><i className="size-1.5 rounded-full bg-sky-500" />CPU 13%</span>
        <span className="inline-flex items-center gap-1 rounded-full bg-muted px-2 py-1"><i className="size-1.5 rounded-full bg-violet-500" />内存 83%</span>
      </div>
    )
  }
  if (style === 'large') {
    return (
      <div className="flex items-end gap-3 text-[10px]">
        <div><div className="text-sky-500">CPU</div><b className="text-base">13%</b></div>
        <div><div className="text-violet-500">内存</div><b className="text-base text-amber-600">83%</b></div>
      </div>
    )
  }
  return (
    <div className="grid grid-cols-2 gap-1.5 text-[10px]">
      <div className="rounded bg-muted/50 px-1.5 py-1">
        <div className="flex justify-between"><span className="text-muted-foreground">CPU</span><b>13%</b></div>
        <svg viewBox="0 0 80 14" className="mt-1 h-3 w-full" preserveAspectRatio="none"><polyline points="0,10 10,9 20,11 30,8 40,10 50,7 60,9 70,8 80,9" fill="none" stroke="var(--chart-1)" strokeWidth="1.5" /></svg>
      </div>
      <div className="rounded bg-muted/50 px-1.5 py-1">
        <div className="flex justify-between"><span className="text-muted-foreground">内存</span><b className="text-amber-600">83%</b></div>
        <svg viewBox="0 0 80 14" className="mt-1 h-3 w-full" preserveAspectRatio="none"><polyline points="0,7 10,7 20,6 30,7 40,5 50,7 60,6 70,5 80,6" fill="none" stroke="#c4872e" strokeWidth="1.5" /></svg>
      </div>
    </div>
  )
}

/** 实例指标卡样式与读数开关；顶部右键和系统设置共用同一套受控预览。 */
export function InstanceMetricSettingsPanel({
  value,
  onChange,
  idPrefix = 'instance-metric',
  className,
}: InstanceMetricSettingsPanelProps) {
  const { t } = useTranslation()
  return (
    <div data-testid="instance-metric-settings-panel" className={cn('space-y-4', className)}>
      <section>
        <p className="mb-2 text-xs font-medium text-muted-foreground">{t('instanceMetricSettings.style', '样式')}</p>
        <div role="radiogroup" aria-label={t('instanceMetricSettings.style', '样式')} className="grid grid-cols-2 gap-2">
          {STYLE_OPTIONS.map((option) => {
            const selected = value.style === option.value
            return (
              <button
                key={option.value}
                type="button"
                role="radio"
                aria-checked={selected}
                data-testid={`${idPrefix}-style-${option.value}`}
                onClick={() => onChange(setInstanceMetricStyle(value, option.value))}
                className={cn(
                  'rounded-lg border bg-card p-2 text-left transition-colors',
                  selected ? 'border-primary ring-2 ring-primary/25' : 'border-border hover:border-primary/40',
                )}
              >
                <div className="mb-2 rounded-md bg-muted/35 p-2">
                  <StylePreview style={option.value} />
                </div>
                <span className="flex items-center gap-1.5 text-xs font-medium">
                  <span className={cn('grid size-3.5 place-items-center rounded-full border', selected ? 'border-primary bg-primary text-primary-foreground' : 'border-muted-foreground/50')}>
                    {selected && <Check className="size-2.5" />}
                  </span>
                  {t(option.labelKey, option.fallback)}
                </span>
              </button>
            )
          })}
        </div>
      </section>

      <section>
        <div className="mb-2 flex items-center justify-between">
          <p className="text-xs font-medium text-muted-foreground">{t('instanceMetricSettings.readings', '状态栏显示的读数')}</p>
          <span className="text-[11px] text-muted-foreground">{t('instanceMetricSettings.onlyAvailable', '仅列出当前可采集的指标')}</span>
        </div>
        <div className="space-y-2.5">
          {METRIC_GROUPS.map((group) => (
            <div key={group.key} className="grid grid-cols-[64px_minmax(0,1fr)] items-start gap-2">
              <span className="pt-1 text-xs font-medium">{t(group.labelKey, group.fallback)}</span>
              <div className="flex flex-wrap gap-1.5">
                {group.metrics.map((metric) => {
                  const checked = value.visible[metric.key]
                  return (
                    <button
                      key={metric.key}
                      type="button"
                      role="checkbox"
                      aria-checked={checked}
                      data-testid={`${idPrefix}-reading-${metric.key}`}
                      onClick={() => onChange(toggleInstanceMetric(value, metric.key))}
                      className={cn(
                        'inline-flex items-center gap-1.5 rounded-md border px-2 py-1 text-[11px] transition-colors',
                        checked ? 'border-primary/45 bg-primary/10 text-primary' : 'border-border text-muted-foreground hover:bg-muted/50',
                      )}
                    >
                      <span className={cn('grid size-3.5 place-items-center rounded border', checked ? 'border-primary bg-primary text-primary-foreground' : 'border-muted-foreground/50')}>
                        {checked && <Check className="size-2.5" />}
                      </span>
                      {t(metric.labelKey, metric.fallback)}
                    </button>
                  )
                })}
              </div>
            </div>
          ))}
        </div>
        <p className="mt-3 text-[11px] leading-relaxed text-muted-foreground">
          {t('instanceMetricSettings.unavailableNote', '当前没有温度、频率、功耗、GPU、磁盘 SMART 等数据源，因此未提供这些开关。')}
        </p>
      </section>

      <div className="flex items-center justify-between border-t pt-3">
        <span className="text-[11px] text-muted-foreground">{t('instanceMetricSettings.localOnly', '偏好仅保存在当前浏览器，并按用户隔离')}</span>
        <Button type="button" size="xs" variant="outline" onClick={() => onChange(resetInstanceMetricPreferences())}>
          <RotateCcw className="size-3" />
          {t('instanceMetricSettings.reset', '恢复默认')}
        </Button>
      </div>
      <span className="sr-only">{INSTANCE_METRIC_KEYS.length}</span>
    </div>
  )
}
