import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { RotateCcw, WandSparkles } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Input } from '@jianmanager/ui/components/input'
import { Switch } from '@jianmanager/ui/components/switch'
import { Textarea } from '@jianmanager/ui/components/textarea'
import { cn } from '@jianmanager/ui'
import { deriveLaunchCommand, type LaunchSpec, validateLaunchSpec } from './startup-config'

export interface StartupConfigEditorProps {
  itemKey: string
  /** 覆盖字段可访问名称，保持宿主行的既有文案与测试契约。 */
  label?: string
  value: string
  onChange: (value: string) => void
  onValidationChange?: (valid: boolean) => void
}

function linesToArgs(value: string): string[] {
  return value.split('\n').map((line) => line.trim()).filter(Boolean)
}

function argsToLines(value?: string[]): string {
  return (value ?? []).join('\n')
}

function updateSpec(raw: string, patch: Partial<LaunchSpec>): string {
  const validation = validateLaunchSpec(raw)
  if (!validation.spec) return raw
  return JSON.stringify({ ...validation.spec, ...patch }, null, 2)
}

function CommandEditor({ value, onChange, label }: Omit<StartupConfigEditorProps, 'itemKey' | 'onValidationChange'>) {
  const { t } = useTranslation()
  return (
    <div className="space-y-1.5">
      <Textarea
        aria-label={label || t('configSurface.startupCommandLabel')}
        className="min-h-20 resize-y py-1.5 font-mono text-xs"
        value={value}
        onChange={(event) => onChange(event.target.value)}
        data-testid="startup-command-editor"
      />
      <p className="text-[11px] text-muted-foreground">{t('configSurface.startupCommandHint')}</p>
    </div>
  )
}

function LaunchSpecEditor({ value, onChange, onValidationChange }: Omit<StartupConfigEditorProps, 'itemKey'>) {
  const { t } = useTranslation()
  const [initialValue] = useState(value)
  const [mode, setMode] = useState<'structured' | 'json'>('structured')
  const validation = useMemo(() => validateLaunchSpec(value), [value])

  useEffect(() => {
    onValidationChange?.(validation.valid)
  }, [onValidationChange, validation.valid])

  const format = () => {
    if (!validation.spec) return
    onChange(JSON.stringify(validation.spec, null, 2))
  }
  const restore = () => onChange(initialValue)
  const structured = validation.spec

  return (
    <div className="space-y-2" data-testid="startup-launch-spec-editor">
      <div className="flex flex-wrap items-center gap-1.5">
        <Button
          type="button"
          size="sm"
          variant={mode === 'structured' ? 'secondary' : 'outline'}
          className="h-7 px-2 text-[11px]"
          onClick={() => setMode('structured')}
          data-testid="startup-launch-spec-structured"
        >
          {t('configSurface.startupStructuredMode')}
        </Button>
        <Button
          type="button"
          size="sm"
          variant={mode === 'json' ? 'secondary' : 'outline'}
          className="h-7 px-2 text-[11px]"
          onClick={() => setMode('json')}
          data-testid="startup-launch-spec-json-mode"
        >
          {t('configSurface.startupJsonMode')}
        </Button>
        <Button type="button" size="sm" variant="outline" className="h-7 px-2 text-[11px]" onClick={format} disabled={!validation.valid || !structured}>
          <WandSparkles className="mr-1 size-3" />
          {t('configSurface.startupFormatJson')}
        </Button>
        <Button type="button" size="sm" variant="ghost" className="h-7 px-2 text-[11px]" onClick={restore} disabled={value === initialValue}>
          <RotateCcw className="mr-1 size-3" />
          {t('configSurface.startupRestoreJson')}
        </Button>
      </div>

      {mode === 'structured' && structured ? (
        <div className="grid min-w-0 gap-2 rounded-md border border-border/60 bg-muted/15 p-2 sm:grid-cols-2">
          <label className="min-w-0 space-y-1 text-[11px] text-muted-foreground">
            <span>{t('configSurface.startupCoreJar')}</span>
            <Input
              aria-label={t('configSurface.startupCoreJar')}
              className="h-8 font-mono text-xs"
              value={structured.coreJar ?? ''}
              onChange={(event) => onChange(updateSpec(value, { coreJar: event.target.value }))}
            />
          </label>
          <label className="min-w-0 space-y-1 text-[11px] text-muted-foreground">
            <span>{t('configSurface.startupMemoryMb')}</span>
            <Input
              aria-label={t('configSurface.startupMemoryMb')}
              type="number"
              inputMode="numeric"
              className="h-8 font-mono text-xs"
              value={structured.memoryMb ?? ''}
              onChange={(event) => onChange(updateSpec(value, { memoryMb: event.target.value === '' ? 0 : Number(event.target.value) }))}
            />
          </label>
          <label className="min-w-0 space-y-1 text-[11px] text-muted-foreground sm:col-span-2">
            <span>{t('configSurface.startupJvmArgs')}</span>
            <Textarea
              aria-label={t('configSurface.startupJvmArgs')}
              className="min-h-16 font-mono text-xs"
              value={argsToLines(structured.jvmArgs)}
              onChange={(event) => onChange(updateSpec(value, { jvmArgs: linesToArgs(event.target.value) }))}
            />
          </label>
          <label className="min-w-0 space-y-1 text-[11px] text-muted-foreground sm:col-span-2">
            <span>{t('configSurface.startupExtraArgs')}</span>
            <Textarea
              aria-label={t('configSurface.startupExtraArgs')}
              className="min-h-16 font-mono text-xs"
              value={argsToLines(structured.extraArgs)}
              onChange={(event) => onChange(updateSpec(value, { extraArgs: linesToArgs(event.target.value) }))}
            />
          </label>
          <label className="flex items-center gap-2 text-xs text-muted-foreground sm:col-span-2">
            <Switch
              size="sm"
              checked={structured.omitNogui === true}
              aria-label={t('configSurface.startupOmitNogui')}
              onCheckedChange={(checked) => onChange(updateSpec(value, { omitNogui: checked }))}
            />
            {t('configSurface.startupOmitNogui')}
          </label>
        </div>
      ) : (
        <Textarea
          aria-label={t('configSurface.startupLaunchSpecLabel')}
          className={cn('min-h-36 resize-y py-1.5 font-mono text-xs', !validation.valid && 'border-status-danger')}
          value={value}
          onChange={(event) => onChange(event.target.value)}
          data-testid="startup-launch-spec-json"
          aria-invalid={!validation.valid}
        />
      )}

      {!validation.valid && <p className="text-[11px] font-medium text-status-danger" role="alert">{t(validation.error ?? 'configSurface.startupLaunchSpecJsonError')}</p>}
      <div className="rounded-md border border-border/60 bg-muted/15 px-2.5 py-2">
        <p className="text-[11px] font-medium text-muted-foreground">{t('configSurface.startupFinalCommand')}</p>
        <code className="mt-1 block break-all font-mono text-[11px] text-foreground" data-testid="startup-final-command">
          {validation.spec ? deriveLaunchCommand(validation.spec) : t('configSurface.startupFinalCommandUnavailable')}
        </code>
      </div>
    </div>
  )
}

export function StartupConfigEditor({ itemKey, ...props }: StartupConfigEditorProps) {
  if (itemKey === 'startup.launchSpec') return <LaunchSpecEditor {...props} />
  return <CommandEditor {...props} />
}
