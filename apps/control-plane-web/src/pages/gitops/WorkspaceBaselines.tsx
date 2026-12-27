import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { KeyRound, Layers, Plus } from 'lucide-react'
import { Button } from '@jianmanager/ui/components/button'
import { Label } from '@jianmanager/ui/components/label'
import { Panel } from '@jianmanager/ui/components/panel'
import { StatusBadge } from '@jianmanager/ui/components/status-badge'
import { Textarea } from '@jianmanager/ui/components/textarea'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import {
  useEffectiveConfig, useGitOpsBaselines, useOverride, useSaveBaseline, useSecretPreflight, useWorkspaceBusy,
  validConfigPath, validConfigText, type EffectiveConfigItem, type GitOpsBaseline,
} from '@/api/gitOpsWorkspace'
import { Field, ManagedText, TextPreview, WorkspaceDialog, WorkspaceError } from './WorkspaceUI'

const validId = (value: string) => /^[1-9]\d*$/.test(value) && Number(value) <= 0xffffffff
const validSegment = (value: string) => !!value && !value.startsWith('.') && !/[\\/]/.test(value) && value === value.trim()

/** 名称、类型与路径标识原有基线，修改内容时不允许移走其关联的实例覆盖。 */
interface EditBaselineProps { initial: GitOpsBaseline | null; onClose: () => void; onSaved: (id: number) => void }

function EditBaseline({ initial, onClose, onSaved }: EditBaselineProps) {
  const { t } = useTranslation()
  const [environment, setEnvironment] = useState(initial?.environment ?? '')
  const [type, setType] = useState(initial?.type ?? '')
  const [path, setPath] = useState(initial?.path ?? '')
  const [content, setContent] = useState(initial?.content ?? '')
  const save = useSaveBaseline()
  const locked = !!initial || save.isPending
  const valid = validSegment(environment) && validSegment(type) && validConfigPath(path) && validConfigText(content)
  return <WorkspaceDialog wide onClose={onClose} title={t(initial ? 'gitOps.editBaseline' : 'gitOps.newBaseline')}
    description={t('gitOps.baselineHint')} error={save.error} pending={save.isPending} submit={{
      label: t('gitOps.saveBaseline'), disabled: !valid || initial?.content === content,
      onClick: () => save.mutate({ id: initial?.id ?? 0, environment, type, path, content, revision: initial?.revision ?? 0 },
        { onSuccess: result => onSaved(result.id) }),
    }}>
    <div className="grid gap-3 sm:grid-cols-2">
      <Field label={t('gitOps.environment')} value={environment} onChange={setEnvironment} placeholder="staging" disabled={locked} />
      <Field label={t('gitOps.type')} value={type} onChange={setType} placeholder="lobby" disabled={locked} />
    </div>
    <Field label={t('gitOps.path')} value={path} onChange={setPath} placeholder="server.properties" disabled={locked} />
    {path && !validConfigPath(path) && <p className="text-xs text-danger-ink">{t('gitOps.errors.INVALID_PATH')}</p>}
    <ManagedText label={t('gitOps.content')} value={content} onChange={setContent} disabled={save.isPending} />
  </WorkspaceDialog>
}

/** 有效值可能含掩码，不把掩码当作原文写回；替换时要求重新提供完整内容。 */
interface OverrideProps { item: EffectiveConfigItem; instanceId: number; onClose: () => void }

function EditOverride({ item, instanceId, onClose }: OverrideProps) {
  const { t } = useTranslation()
  const [content, setContent] = useState('')
  const edit = useOverride(item.baselineId, instanceId)
  return <WorkspaceDialog wide title={t(item.overrideRevision ? 'gitOps.replaceOverride' : 'gitOps.addOverride')}
    description={t('gitOps.overrideHint', { id: instanceId, path: item.path })} error={edit.error} pending={edit.isPending}
    onClose={onClose} submit={{ label: t('gitOps.saveOverride'), disabled: !content || !validConfigText(content),
      onClick: () => edit.mutate({ path: item.path, content, revision: item.overrideRevision }, { onSuccess: onClose }) }}>
    <TextPreview text={item.valueMasked} />
    <ManagedText label={t('gitOps.content')} value={content} onChange={setContent} disabled={edit.isPending} />
  </WorkspaceDialog>
}

/** 所列影响范围仅来自控制面，未指定实例时不推断整个集群。 */
interface PreviewProps { baseline: GitOpsBaseline; instanceId?: number; override: boolean }

function EffectivePreview({ baseline, instanceId, override }: PreviewProps) {
  const { t } = useTranslation()
  const { environment, type, path } = baseline
  const preview = useEffectiveConfig({ environment, type, path, instanceId })
  const [editing, setEditing] = useState<EffectiveConfigItem>()
  const [removing, setRemoving] = useState<EffectiveConfigItem>()
  const remove = useOverride(baseline.id, instanceId ?? 0)
  const item = preview.isSuccess ? preview.data.items.find(row => row.baselineId === baseline.id && row.type === type && row.path === path) : null
  return <div className="space-y-3 border-t pt-3">
    <WorkspaceError error={preview.error ?? remove.error} />
    {preview.isPending && <p>{t('common.loading')}</p>}
    {preview.isSuccess && !item && <p>{t('gitOps.noEffective')}</p>}
    {item && <>
      <div className="flex flex-wrap items-center gap-2">
        <StatusBadge label={t(`gitOps.source.${item.source}`)} level={item.source === 'baseline' ? 'neutral' : 'info'} />
        <p className="text-xs text-muted-foreground">{t('gitOps.revision', { revision: item.overrideRevision || item.revision })}</p>
        <p className="text-xs text-muted-foreground">{item.affectedInstances.length
          ? t('gitOps.affected', { ids: item.affectedInstances.join(', ') }) : t('gitOps.noTarget')}</p>
      </div>
      <TextPreview text={item.valueMasked} />
      {override && instanceId && <div className="flex flex-wrap gap-2">
        <Button size="sm" variant="outline" disabled={remove.isPending} onClick={() => setEditing(item)}>
          {t(item.overrideRevision ? 'gitOps.replaceOverride' : 'gitOps.addOverride')}
        </Button>
        {item.overrideRevision > 0 && <Button size="sm" variant="outline" className="text-danger-ink" disabled={remove.isPending}
          onClick={() => setRemoving(item)}>{t('gitOps.removeOverride')}</Button>}
      </div>}
    </>}
    {editing && override && instanceId && <EditOverride item={editing} instanceId={instanceId} onClose={() => setEditing(undefined)} />}
    {removing && override && instanceId && <DangerConfirm open title={t('gitOps.removeOverride')} confirmLabel={t('gitOps.removeConfirm')}
      description={t('gitOps.removeHint', { id: instanceId, path })} pending={remove.isPending} onCancel={() => setRemoving(undefined)}
      onConfirm={() => remove.mutate({ path, revision: removing.overrideRevision }, { onSettled: () => setRemoving(undefined) })} />}
  </div>
}

/** 实例预览为只读过滤条件，变更条件后先清除旧预览，再明确请求新结果。 */
interface BaselinesProps { write: boolean; readInstances: boolean; override: boolean }

export function WorkspaceBaselines({ write, readInstances, override }: BaselinesProps) {
  const { t } = useTranslation()
  const [selected, setSelected] = useState<number>()
  const [editing, setEditing] = useState<GitOpsBaseline | null>()
  const [target, setTarget] = useState('')
  const [preview, setPreview] = useState<{ id: number; request: number }>()
  const [search, setSearch] = useState('')
  const list = useGitOpsBaselines()
  const busy = useWorkspaceBusy()
  const rows = list.isSuccess ? (list.data.items ?? []).filter(item =>
    [item.environment, item.type, item.path].some(part => part.toLowerCase().includes(search.trim().toLowerCase()))) : []
  const current = rows.find(item => item.id === selected) ?? rows[0]
  return <div className="space-y-3">
    <WorkspaceError error={list.error} />
    <div className="grid gap-4 lg:grid-cols-[minmax(17rem,1fr)_minmax(0,2fr)]">
      <Panel title={t('gitOps.baselinesTab')} icon={<Layers />} className="min-w-0" bodyClassName="space-y-3" actions={write &&
        <Button size="sm" variant="outline" disabled={busy} onClick={() => setEditing(null)}><Plus aria-hidden />{t('gitOps.newBaseline')}</Button>}>
        {list.isPending && <p>{t('common.loading')}</p>}
        <Field label={t('gitOps.filter')} value={search} disabled={busy} onChange={value => { setPreview(undefined); setSearch(value) }} />
        {list.isSuccess && !rows.length && <p className="text-sm text-muted-foreground">{t('gitOps.emptyBaselines')}</p>}
        <div className="max-h-96 space-y-1 overflow-auto">
          {rows.map(row => <Button key={row.id} variant={current?.id === row.id ? 'secondary' : 'ghost'} aria-pressed={current?.id === row.id}
            className="h-auto w-full flex-col items-start gap-1 py-2 text-left whitespace-normal break-all" disabled={busy}
            onClick={() => { setSelected(row.id); setPreview(undefined) }}>
            <span>{row.environment} / {row.type}</span><code className="text-xs text-muted-foreground">{row.path}</code>
          </Button>)}
        </div>
      </Panel>
      {current && <Panel className="min-w-0" title={t('gitOps.effective')} bodyClassName="space-y-4" actions={write &&
        <Button variant="outline" size="sm" disabled={busy} onClick={() => setEditing(current)}>{t('gitOps.editBaseline')}</Button>}>
        <p className="font-mono text-xs break-all">environments/{current.environment}/types/{current.type}/{current.path}</p>
        <p className="text-sm text-muted-foreground">{t(readInstances ? 'gitOps.previewHint' : 'gitOps.noTarget')}</p>
        <div className="flex flex-wrap items-end gap-3">
          {readInstances && <Field label={t('gitOps.instanceId')} value={target} disabled={busy}
            onChange={value => { setTarget(value); setPreview(undefined) }} />}
          <Button size="sm" disabled={busy || (!!target && !validId(target))} onClick={() => setPreview({ id: current.id, request: (preview?.request ?? 0) + 1 })}>
            {t('gitOps.previewEffective')}
          </Button>
        </div>
        {preview?.id === current.id && <EffectivePreview key={`${current.id}:${target}:${preview.request}`} baseline={current}
          instanceId={target ? Number(target) : undefined} override={override} />}
      </Panel>}
    </div>
    {write && editing !== undefined && <EditBaseline initial={editing} onClose={() => setEditing(undefined)} onSaved={id => {
      setSearch(''); setSelected(id); setEditing(undefined); setPreview(undefined)
    }} />}
  </div>
}

function splitItems(raw: string) {
  return [...new Set(raw.split(/[\s,，]+/).filter(Boolean))]
}

export function ReferencePreflight() {
  const { t } = useTranslation()
  const [names, setNames] = useState('')
  const [targets, setTargets] = useState('')
  const check = useSecretPreflight()
  const ids = splitItems(targets)
  const refs = splitItems(names)
  const validNames = refs.length > 0 && refs.length <= 256 && refs.every(name => /^JM_GITOPS_VALUE_[A-Z0-9_]{1,239}$/.test(name))
  const validIds = ids.length > 0 && ids.length <= 256 && ids.every(validId)
  const missing = check.data?.references.some(ref => !ref.available)
  return <Panel icon={<KeyRound />} title={t('gitOps.preflightTab')} bodyClassName="space-y-4">
    <p className="text-sm text-muted-foreground">{t('gitOps.preflightHint')}</p>
    <div className="grid gap-4 lg:grid-cols-2">
      <div className="space-y-2">
        <Label htmlFor="gitops-references">{t('gitOps.references')}</Label>
        <Textarea id="gitops-references" value={names} disabled={check.isPending} spellCheck={false} autoComplete="off"
          className="font-mono text-sm" placeholder="JM_GITOPS_VALUE_NAME" onChange={event => { check.reset(); setNames(event.target.value) }} />
        {!!names && !validNames && <p className="text-xs text-danger-ink">{t('gitOps.invalidNames')}</p>}
      </div>
      <div className="space-y-2">
        <Field label={t('gitOps.targetIds')} value={targets} onChange={value => { check.reset(); setTargets(value) }} disabled={check.isPending} placeholder="30, 31" />
        {!!targets && !validIds && <p className="text-xs text-danger-ink">{t('gitOps.invalidIds')}</p>}
      </div>
    </div>
    <Button size="sm" disabled={check.isPending || !validIds || !validNames}
      onClick={() => check.mutate({ targetIds: ids.map(Number), references: refs })}>
      {t(check.isPending ? 'common.loading' : 'gitOps.check')}
    </Button>
    <WorkspaceError error={check.error} />
    {check.data && <div className="space-y-2">
      <p role={missing ? 'alert' : 'status'} className={missing ? 'text-danger-ink' : 'text-success-ink'}>
        {t(missing ? 'gitOps.failed' : 'gitOps.passed')}
      </p>
      {check.data.references.map(ref => <div key={ref.name} className="flex flex-wrap items-center justify-between gap-2 border-t pt-2">
        <code className="text-xs break-all">{ref.name}</code>
        <StatusBadge level={ref.available ? 'success' : 'danger'} label={t(ref.available ? 'gitOps.available' : 'gitOps.missing')} />
      </div>)}
    </div>}
  </Panel>
}
