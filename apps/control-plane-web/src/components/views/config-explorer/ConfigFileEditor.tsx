import { useEffect, useId, useMemo, useState, type ReactNode } from 'react'
import { Switch } from '@jianmanager/ui/components/switch'
import { Input } from '@jianmanager/ui/components/input'
import DangerConfirm from '@/components/views/common/DangerConfirm'
import { useTranslation } from 'react-i18next'
import { History, Save, X } from 'lucide-react'
import { cardSurface, cardSurfaceTone, cn } from '@jianmanager/ui'
import { Button } from '@jianmanager/ui/components/button'
import { Badge } from '@jianmanager/ui/components/badge'
import { NativeSelect } from '@jianmanager/ui/components/native-select'
import EditorShortcutsHelp from '@/components/views/explorer/editor/EditorShortcutsHelp'
import type { ConfigReadResult, CrossCheckIssue, FieldSchema, ModelSchema, ValidationIssue } from '@/lib/config-explorer/config-contracts'

/** 
 * 单文件配置编辑器· 受控视图。
 *
 * 在共享资源管理器的「配置」语义下取代默认 CodeEditor 面板：
 * - schema 文件：文本 ↔ 表单双模式（保留），表单走字段级补丁（保留注释）；
 * - 非 schema 文件：纯文本 + 多格式高亮（复用共享 CodeEditor）；
 * - Ctrl+S（CodeEditor Mod-s）/保存按钮：写入并生成**配置版本**，保存后通知资源管理器刷新；
 * - 跨文件一致性校验保留。
 *
 * 历史版本（diff/回滚）经资源管理器的配置版本抽屉，故本组件只负责编辑与保存。
 * 取数、写入与编辑器本体全部由 props 注入：本视图不触达 api / store / toast。
 */
export interface ConfigFileEditorProps {
  /** 单实例配置页签使用独立工作区；文件资源管理器仍按原布局打开文本。 */
  workspace?: boolean
  /** 窄屏切换文件的入口，由工作区外壳提供。 */
  filePicker?: ReactNode
  /** 相对工作目录的文件路径。 */
  path: string
  /** 文件名（多格式高亮用）。 */
  name: string
  /** 关闭编辑器。 */
  onClose: () => void
  /** 保存成功后回调（刷新资源管理器树/列表）。 */
  onAfterSave: () => void
  /** 打开配置版本抽屉。 */
  onOpenVersions: () => void
  /** 内部 dirty 变化时上报，供资源管理器切换/关闭守卫判断（BUG-018 #36）。 */
  onDirtyChange: (dirty: boolean) => void
  /** 搜索命中跳转目标行（1 起）；未定位时 undefined。 */
  gotoLine?: number
  /** 定位 nonce：变化即重触发定位（同一行再次点击也能重跳）。 */
  gotoNonce?: number
  /** 读取结果（应用侧 `useConfigRead`）。 */
  readData?: ConfigReadResult
  isReadLoading?: boolean
  /** 读取失败原因（有值时展示失败态）。 */
  readError?: string
  /** 保存原文（应用侧 `useWriteConfig`）。 */
  onWrite: (args: { path: string; content: string; message?: string }, opts?: { onSuccess?: () => void }) => void
  /** 按字段补丁保存（应用侧 `useWriteConfigFields`）。 */
  onWriteFields: (
    args: { path: string; fields: Record<string, string>; message?: string },
    opts?: { onSuccess?: () => void },
  ) => void
  /** 跨文件一致性校验（应用侧 `useCrossCheck`）。 */
  onCrossCheck: (args: { path: string; content: string }) => Promise<CrossCheckIssue[]>
  /** 任一写请求进行中（按钮禁用）。 */
  isSaving?: boolean
  /** 校验请求进行中。 */
  isChecking?: boolean
  /** 渲染代码编辑器（应用侧接线层，注入主题等）。 */
  renderCodeEditor: (args: {
    value: string
    filename: string
    gotoLine?: number
    gotoNonce?: number
    onChange: (value: string) => void
    onSave: () => void
  }) => ReactNode
  /** 提示通道：视图算好文案交外壳展示（本包不弹 toast）。 */
  onNotify?: (kind: 'success' | 'error' | 'info', message: string) => void
}

type EditMode = 'text' | 'form'

type FieldEntry = { key: string; schema: FieldSchema }
type FieldGroup = { name: string; fields: FieldEntry[] }

function fieldGroupName(key: string, schema: FieldSchema, fallback: string): string {
  if (schema.group) return schema.group
  const dot = key.indexOf('.')
  return dot > 0 ? key.slice(0, dot) : fallback
}

function groupSchemaFields(schema: ModelSchema, fallback: string): FieldGroup[] {
  const groups: FieldGroup[] = []
  const byName = new Map<string, FieldGroup>()
  for (const [key, fs] of Object.entries(schema.fields)) {
    const name = fieldGroupName(key, fs, fallback)
    let group = byName.get(name)
    if (!group) {
      group = { name, fields: [] }
      byName.set(name, group)
      groups.push(group)
    }
    group.fields.push({ key, schema: fs })
  }
  return groups
}

function fieldErrorKey(fs: FieldSchema, value: string): string | null {
  const trimmed = value.trim()
  if (fs.type === 'int' && !/^-?\d+$/.test(trimmed)) return 'invalidInt'
  if (fs.type === 'bool' && value !== 'true' && value !== 'false') return 'invalidBool'
  if (fs.choices?.length && !fs.choices.includes(value)) return 'invalidChoice'
  return null
}

export function ConfigFileEditor(props: ConfigFileEditorProps) {
  // 仅切换文件才重建工作区；隐藏和恢复页签保留整个编辑会话。
  return <FileSession key={props.workspace ? props.path : undefined} {...props} />
}

function FileSession({
  workspace = false,
  filePicker,
  path,
  name,
  onClose,
  onAfterSave,
  onOpenVersions,
  onDirtyChange,
  gotoLine,
  gotoNonce,
  readData: incoming,
  isReadLoading,
  readError,
  onWrite,
  onWriteFields,
  onCrossCheck,
  isSaving = false,
  isChecking = false,
  renderCodeEditor,
  onNotify,
}: ConfigFileEditorProps) {
  const { t } = useTranslation()
  const notify = (kind: 'success' | 'error' | 'info', message: string) => onNotify?.(kind, message)
  const [preferredMode, setMode] = useState<EditMode>(workspace && !gotoLine ? 'form' : 'text')
  const [textEdit, setDraft] = useState<string>()
  const [fieldEdits, setFormDraft] = useState<Record<string, string>>()
  const [message, setMessage] = useState('')
  const [check, setCheck] = useState<{ source?: ConfigReadResult; issues?: CrossCheckIssue[] }>()
  const sessionId = useId()
  const [discardTarget, setDiscardTarget] = useState<EditMode | null>(null)
  // 只在编辑期间固定原始快照，后台刷新不能替换草稿的字段定义或比较基准。
  const [editingBase, setEditingBase] = useState<ConfigReadResult>()
  // 写接口只返回版本号。重读到达前先以实际提交值为基准，允许用户继续编辑。
  const [saved, setSaved] = useState<{ previous?: ConfigReadResult; data: ConfigReadResult }>()
  const awaitingRead = saved && saved.previous === incoming
  const latest = awaitingRead ? saved.data : incoming
  const readData = editingBase ?? latest

  // eslint-disable-next-line react-hooks/preserve-manual-memoization -- 手动 useMemo 解析 schema JSON，行为正确
  const schema = useMemo<ModelSchema | null>(() => {
    if (!readData?.schemaJson) return null
    try {
      const s = JSON.parse(readData.schemaJson) as ModelSchema
      return s && s.fields && Object.keys(s.fields).length > 0 ? s : null
    } catch {
      return null
    }
  }, [readData?.schemaJson])

  const valueByKey = useMemo<Record<string, string>>(() => {
    const m: Record<string, string> = {}
    for (const f of readData?.fields ?? []) m[f.key] = f.value
    return m
  }, [readData?.fields])

  const initialFields = useMemo(() => {
    const init: Record<string, string> = {}
    if (schema) for (const [key, fs] of Object.entries(schema.fields)) init[key] = valueByKey[key] ?? fs.default ?? ''
    return init
  }, [schema, valueByKey])
  const mode = schema ? preferredMode : 'text'
  const draft = textEdit ?? readData?.content ?? ''
  const formDraft = fieldEdits ?? initialFields

  useEffect(() => {
    if (!readData || workspace) return
    // eslint-disable-next-line react-hooks/set-state-in-effect -- 资源管理器沿用重读后重置草稿的契约
    setDraft(undefined)
    setFormDraft(undefined)
    setMessage('')
    setCheck(undefined)
    if (!schema) setMode('text')
    // eslint-disable-next-line react-hooks/exhaustive-deps -- 资源管理器仅在内容或结构变化时重置
  }, [workspace, readData?.path, readData?.content, schema])

  const issues: ValidationIssue[] = readData?.validation?.issues ?? []
  const textDirty = useMemo(() => readData != null && draft !== readData.content, [draft, readData])
  const changedFields = useMemo(
    () => Object.keys(formDraft).filter((k) => formDraft[k] !== initialFields[k]),
    [formDraft, initialFields],
  )
  const fieldGroups = useMemo(
    () => (schema ? groupSchemaFields(schema, t('configExplorer.defaultGroup')) : []),
    [schema, t],
  )
  const formErrors = useMemo(() => {
    if (!schema) return {}
    const out: Record<string, string> = {}
    for (const [key, fs] of Object.entries(schema.fields)) {
      const err = fieldErrorKey(fs, formDraft[key] ?? '')
      if (err) out[key] = t(`configExplorer.${err}`)
    }
    return out
  }, [formDraft, schema, t])
  const formDirty = changedFields.length > 0
  const dirty = mode === 'text' ? textDirty : formDirty
  const formInvalid = mode === 'form' && Object.keys(formErrors).length > 0
  const saving = isSaving
  const directory = path.includes('/') ? path.slice(0, path.lastIndexOf('/')) : t('configExplorer.instanceRoot', '实例根目录')
  const keepDraft = workspace && dirty
  const ready = keepDraft || (!!readData && !isReadLoading && !readError)

  useEffect(() => {
    // 手动改回原值或保存后释放固定快照。写请求在途时保留用户可能反向编辑到的原值。
    if (!editingBase || dirty || saving) return
    // eslint-disable-next-line react-hooks/set-state-in-effect -- 草稿与基准相同后重新跟随查询结果
    setEditingBase(undefined)
    setDraft(undefined)
    setFormDraft(undefined)
    setMessage('')
  }, [dirty, saving, editingBase])

  // 搜索命中定位：行定位只在文本模式有意义，命中到来时强制切回文本模式
  // （本组件跨文件复用同一实例，上一个文件可能停留在表单模式）。
  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- 命中跳转到来时切模式，属合法同步
    if (!workspace && gotoLine && gotoLine > 0) setMode('text')
  }, [workspace, gotoLine, gotoNonce])

  useEffect(() => {
    onDirtyChange(dirty)
  }, [dirty, onDirtyChange])
  useEffect(() => {
    // 工作区隐藏时也会执行清理，不能让外层守卫误判草稿已丢弃。
    if (!workspace) return () => onDirtyChange(false)
  }, [workspace, onDirtyChange])

  const beginEdit = () => {
    if (!workspace) return
    setEditingBase(readData)
    setCheck(undefined)
  }
  const handleSaved = () => {
    if (workspace && readData) {
      // 只更新保存基准，不覆盖提交后输入的新值或新说明。
      const data = mode === 'text'
        ? { ...readData, content: draft }
        : { ...readData, fields: Object.entries(formDraft).map(([key, value]) => ({ key, value, type: schema?.fields[key]?.type ?? 'string' })) }
      setSaved({ previous: incoming, data })
      setEditingBase(data)
      setMessage((current) => current === message ? '' : current)
      setCheck(undefined)
    }
    onAfterSave()
  }

  const handleSave = () => {
    if (!dirty || saving || formInvalid) return
    if (mode === 'text') {
      onWrite({ path, content: draft, message }, { onSuccess: handleSaved })
    } else {
      const payload: Record<string, string> = {}
      // changedFields 取自 formDraft 的键，值恒存在；判 undefined 仅用于类型收窄
      for (const k of changedFields) {
        const v = formDraft[k]
        if (v !== undefined) payload[k] = v
      }
      onWriteFields({ path, fields: payload, message }, { onSuccess: handleSaved })
    }
  }

  // 表单补丁只在服务端合成原文，跨实例校验必须使用最近一次读到的已保存内容。
  const checkSource = mode === 'text' ? readData : latest
  const crossIssues = check?.source === checkSource ? check?.issues : undefined
  const handleCrossCheck = () => {
    const content = mode === 'text' ? draft : (checkSource?.content ?? '')
    // 编辑或切换模式后舍弃迟到的结果。请求失败由应用层统一提示。
    const pending = { source: checkSource }
    setCheck(pending)
    void onCrossCheck({ path, content }).then((issues) => {
      setCheck((current) => current === pending ? { ...pending, issues } : current)
    }).catch(() => setCheck((current) => current === pending ? undefined : current))
  }

  const handleRevert = () => {
    if (workspace) {
      setEditingBase(undefined)
      setMode(discardTarget ?? mode)
      setDiscardTarget(null)
      setCheck(undefined)
    }
    if (mode === 'text') setDraft(undefined)
    else setFormDraft(undefined)
    setMessage('')
    notify('info', t('configExplorer.reverted'))
  }

  const switchMode = (next: EditMode) => {
    if (next === mode) return
    if (dirty) setDiscardTarget(next)
    else {
      setCheck(undefined)
      setMode(next)
    }
  }

  const invalid = formInvalid || (!dirty && readData?.validation.valid === false)
  const header = workspace ? (
    <div data-testid="config-editor-header" className="shrink-0 space-y-1 border-b p-2 sm:space-y-2 sm:px-4 sm:py-3">
      <div className="flex min-w-0 flex-wrap items-center gap-2">
        {filePicker}
        <div className="min-w-0 flex-1" title={path}>
          <h3 className="truncate text-sm font-semibold">{name}</h3>
          <p className="mt-0.5 truncate text-xs text-muted-foreground">{directory}</p>
        </div>
        <div className="ml-auto flex shrink-0 items-center text-muted-foreground">
          <Button variant="ghost" size="sm" className="h-10 gap-1 px-1.5 sm:h-9" onClick={onOpenVersions}>
            <History aria-hidden className="size-4" />
            <span className="max-[359px]:sr-only">{t('configExplorer.versions')}</span>
          </Button>
          <Button variant="ghost" size="auto" className="size-11 sm:size-9" aria-label={t('common.close')} onClick={onClose}>
            <X aria-hidden className="size-4" />
          </Button>
        </div>
      </div>
      {ready && (
        <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
          {schema ? (
            <div className="flex gap-0.5 rounded-lg bg-muted p-0.5">
              {(['form', 'text'] as const).map((option) => (
                <Button
                  key={option}
                  variant="invisible"
                  size="auto"
                  aria-pressed={mode === option}
                  disabled={option !== mode && (saving || awaitingRead)}
                  onClick={() => switchMode(option)}
                  className={cn('h-9 rounded-md px-3 text-xs sm:h-7', mode === option && 'bg-background font-semibold text-primary shadow-sm')}
                >
                  {option === 'form' ? t('configExplorer.modeForm') : t('configExplorer.rawMode', '原文')}
                </Button>
              ))}
            </div>
          ) : (
            <span className="text-muted-foreground">{t('configExplorer.rawOnly', '该文件仅支持原文编辑')}</span>
          )}
          <span role="status" className={cn('ml-auto text-primary', dirty && 'text-amber-700 dark:text-amber-400', invalid && 'text-destructive')}>
            {invalid ? t('configExplorer.checkInput', '检查输入值') : saving ? t('configExplorer.saving')
              : dirty ? t('configExplorer.unsaved', '有未保存修改') : t('configExplorer.saved', '已保存')}
          </span>
        </div>
      )}
    </div>
  ) : (
      <div
        data-testid="config-editor-header"
        className="flex flex-wrap items-center justify-between gap-2 border-b bg-muted/30 px-2 py-1 text-sm"
      >
        <span className="min-w-0 flex-1 basis-full truncate font-medium sm:basis-auto">
          {name}
          {dirty && <span className="ml-1 text-amber-500">•</span>}
        </span>
        <div className="ml-auto flex min-w-0 flex-wrap items-center justify-end gap-1.5">
          <div className="flex overflow-hidden rounded-md border text-xs">
            {/*
              模式切换是「已分段」的连体按钮组：外层容器出边框与圆角，段内只负责底色。
              故用 invisible + auto（不自带外框），选中态仍按原样由底色表达。
            */}
            <Button
              type="button"
              variant="invisible"
              size="auto"
              className={`px-2 py-1 ${mode === 'text' ? 'bg-primary text-primary-foreground' : 'hover:bg-muted'}`}
              onClick={() => setMode('text')}
            >
              {t('configExplorer.modeText')}
            </Button>
            <Button
              type="button"
              variant="invisible"
              size="auto"
              disabled={!schema}
              title={schema ? '' : t('configExplorer.noSchema')}
              className={`px-2 py-1 disabled:pointer-events-none disabled:opacity-40 ${
                mode === 'form' ? 'bg-primary text-primary-foreground' : 'hover:bg-muted'
              }`}
              onClick={() => schema && setMode('form')}
            >
              {t('configExplorer.modeForm')}
            </Button>
          </div>
          {readData && (
            // data-testid 供 e2e 精确定位：页面上别处也有一模一样的 “valid” 文案
            // （资源列表等），用 getByText 会命中多个元素而触发严格模式报错。
            <Badge
              data-testid="config-validation-badge"
              variant={readData.validation.valid ? 'secondary' : 'destructive'}
            >
              {readData.validation.valid ? 'valid' : 'invalid'}
            </Badge>
          )}
          {mode === 'text' && <EditorShortcutsHelp />}
          <Button size="sm" variant="ghost" className="h-7 gap-1 px-2 text-xs" onClick={onOpenVersions}>
            <History className="size-3.5" /> {t('configExplorer.versions')}
          </Button>
          <Button size="sm" variant="ghost" className="h-7 px-1.5" title={t('common.close')} onClick={onClose}>
            <X className="size-3.5" />
          </Button>
        </div>
      </div>
  )

  return (
    <div className={cn('flex h-full min-w-0 flex-col', workspace && 'min-h-0 flex-1 overflow-hidden bg-card')}>
      {header}
      {discardTarget && (
        <DangerConfirm
          open
          title={t('configExplorer.discardTitle', '放弃未保存的修改？')}
          description={t('configExplorer.discardDescription', '当前文件的修改和版本说明将丢失。')}
          confirmLabel={t('configExplorer.discard', '放弃修改')}
          onConfirm={handleRevert}
          onCancel={() => setDiscardTarget(null)}
        />
      )}
      <div className="flex min-h-0 flex-1 flex-col">
        {keepDraft && readError && (
          <p role="alert" className="max-h-20 overflow-auto px-3 py-2 text-sm wrap-anywhere text-destructive">{readError}</p>
        )}
        {!keepDraft && isReadLoading ? (
          <p className="p-4 text-sm text-muted-foreground">{t('common.loading')}</p>
        ) : !keepDraft && readError ? (
          <p className="p-4 text-sm text-destructive">{readError}</p>
        ) : mode === 'text' ? (
          <div className="min-h-0 flex-1">
            {renderCodeEditor({
              value: draft,
              filename: name,
              gotoLine,
              gotoNonce,
              onChange: (value) => {
                beginEdit()
                setDraft(value)
              },
              onSave: handleSave,
            })}
          </div>
        ) : (
          <div className={cn('min-h-0 flex-1 overflow-auto', workspace ? 'px-3 pb-2 sm:px-4' : 'space-y-3 p-3')}>
            {!workspace && schema?.description && <p className="text-xs text-muted-foreground">{schema.description}</p>}
            {fieldGroups.map((group) => (
              // 字段分组保留 <fieldset>/<legend> 的表单语义（换成 Card 的 div 会丢掉
              // 「一组字段」的可访问名与分组关系），因此复用 Card 同源的表面常量，
              // 让圆角/描边/底色/阴影仍由 packages/ui 一处决定。原 bg-card/35 → faint 档。
              <fieldset
                key={group.name}
                className={workspace ? 'min-w-0 divide-y border-b last:border-b-0' : cn('space-y-2 p-3', cardSurface, cardSurfaceTone.faint)}
              >
                <legend className={workspace ? 'sr-only' : 'px-1 text-xs font-medium text-muted-foreground'}>{group.name}</legend>
                {group.fields.map(({ key, schema: fs }) => {
                  const val = formDraft[key] ?? ''
                  const inputId = workspace ? `${sessionId}-${key}` : `config-field-${key.replace(/[^a-zA-Z0-9_-]/g, '-')}`
                  const error = formErrors[key]
                  const errorId = `${inputId}-error`
                  const onChange = (v: string) => {
                    beginEdit()
                    setFormDraft((d) => ({ ...(d ?? initialFields), [key]: v }))
                  }
                  return (
                    <div
                      key={key}
                      data-testid={`config-field-row-${key}`}
                        className={workspace
                        ? 'grid min-w-0 grid-cols-1 gap-2 py-3 sm:grid-cols-[minmax(0,1fr)_minmax(8rem,34%)] sm:items-center sm:gap-3'
                        : 'grid min-w-0 gap-2 sm:grid-cols-3 sm:items-start'}
                    >
                      {workspace ? (
                        <label htmlFor={inputId} className="min-w-0 text-sm wrap-anywhere">
                          {fs.description && <span className="block">{fs.description}</span>}
                          <span className="block font-mono text-xs text-muted-foreground">{key}</span>
                        </label>
                      ) : (
                        <label htmlFor={inputId} className="break-all font-mono text-xs sm:pt-1.5" title={fs.description}>
                          {key}
                        </label>
                      )}
                      <div className={cn('min-w-0 space-y-1', workspace ? 'text-left sm:text-right' : 'sm:col-span-2')}>
                        {fs.type === 'bool' && workspace ? (
                          <Switch
                            id={inputId}
                            checked={val === 'true'}
                            aria-invalid={!!error}
                            aria-describedby={error ? errorId : undefined}
                            onCheckedChange={(checked) => onChange(String(checked))}
                          />
                        ) : fs.type === 'bool' ? (
                          <NativeSelect
                            id={inputId}
                            className="w-full"
                            size="sm"
                            value={val === 'true' ? 'true' : 'false'}
                            onChange={(e) => onChange(e.target.value)}
                          >
                            <option value="true">true</option>
                            <option value="false">false</option>
                          </NativeSelect>
                        ) : fs.choices && fs.choices.length > 0 ? (
                          // `fs.choices` 由配置 schema 提供，长度不受控 → 原生下拉 + 统一外观
                          <NativeSelect
                            id={inputId}
                            aria-invalid={!!error}
                            aria-describedby={error ? errorId : undefined}
                            className="w-full"
                            size="sm"
                            value={val}
                            onChange={(e) => onChange(e.target.value)}
                          >
                            {fs.choices.map((c) => (
                              <option key={c} value={c}>
                                {c}
                              </option>
                            ))}
                          </NativeSelect>
                        ) : (
                          <input
                            id={inputId}
                            type="text"
                            inputMode={fs.type === 'int' ? 'numeric' : undefined}
                            aria-invalid={!!error}
                            aria-describedby={error ? errorId : undefined}
                              className={workspace
                              ? 'h-10 w-full min-w-0 rounded-md border bg-background px-2 text-left text-sm focus-visible:ring-2 focus-visible:ring-ring aria-invalid:border-destructive sm:h-9 sm:text-right'
                              : 'w-full rounded bg-muted px-2 py-1.5 text-xs'}
                            value={val}
                            onChange={(e) => onChange(e.target.value)}
                          />
                        )}
                        {error && (
                          <p id={errorId} className="text-[10px] text-destructive">
                            {error}
                          </p>
                        )}
                        {!workspace && fs.description && <p className="text-[10px] text-muted-foreground">{fs.description}</p>}
                      </div>
                    </div>
                  )
                })}
              </fieldset>
            ))}
          </div>
        )}

        {/* 校验告警（解析/字段级） */}
        {issues.length > 0 && (
          <div className="max-h-24 overflow-auto border-t bg-red-50 p-2 dark:bg-red-950">
            {issues.map((it, i) => (
              <p key={i} className="text-xs text-red-600 dark:text-red-300">
                [{it.level}] {it.key ? `${it.key}: ` : ''}
                {it.message}
              </p>
            ))}
          </div>
        )}

        {/* 跨文件一致性校验结果 */}
        {crossIssues != null && (
          <div className="max-h-28 overflow-auto border-t bg-amber-50 p-2 dark:bg-amber-950">
            {crossIssues.length === 0 ? (
              <p className="text-xs text-green-600 dark:text-green-400">{t('configExplorer.crossCheckPass')}</p>
            ) : (
              crossIssues.map((it, i) => (
                <p key={i} className="text-xs text-amber-700 dark:text-amber-300">
                  [{it.level}] {it.key ? `${it.key}: ` : ''}
                  {it.message}
                </p>
              ))
            )}
          </div>
        )}

        {/* 底部：提交说明 + 校验/保存/撤销 */}
        {(!workspace || ready) && (
          <div
            data-testid="config-editor-footer"
            className={cn('flex shrink-0 flex-wrap items-center gap-2 border-t p-2', workspace && 'justify-end px-2 py-1.5 sm:px-4 sm:py-3 [&_button]:h-10 sm:[&_button]:h-9')}
          >
            {workspace && dirty && mode === 'form' && (
              <p className="basis-full text-xs text-muted-foreground">
                {t('configExplorer.checkSavedOnly', '跨实例校验仅检查已保存的配置，不包含表单草稿。')}
              </p>
            )}
            {workspace ? dirty && (
              <Input
                className="min-w-0 basis-full text-xs"
                aria-label={t('configExplorer.versionNote', '版本说明（选填）')}
                placeholder={t('configExplorer.versionNote', '版本说明（选填）')}
                value={message}
                onChange={(e) => setMessage(e.target.value)}
              />
            ) : (
              <input
                className="min-w-0 flex-1 basis-full rounded bg-muted px-2 py-1 text-xs sm:basis-0"
                placeholder={t('configExplorer.commitMsg')}
                value={message}
                onChange={(e) => setMessage(e.target.value)}
              />
            )}
            <Button
              size="sm"
              variant={workspace ? 'ghost' : 'outline'}
              className={workspace ? 'mr-auto' : 'shrink-0'}
              disabled={isChecking || (workspace && mode === 'form' && (!latest || awaitingRead))}
              onClick={handleCrossCheck}
            >
              {isChecking ? t('common.loading') : t('configExplorer.crossCheck')}
            </Button>
            <Button size="sm" variant="outline" disabled={!dirty || saving} onClick={() => workspace ? setDiscardTarget(mode) : handleRevert()}>
              {t('configExplorer.revert')}
            </Button>
            <Button size="sm" className="shrink-0 gap-1" disabled={!dirty || saving || formInvalid} onClick={handleSave}>
              {!workspace && <Save className="size-3.5" />}
              {saving ? t('configExplorer.saving') : workspace ? t('configExplorer.saveConfig', '保存配置') : t('common.save')}
            </Button>
          </div>
        )}
      </div>
    </div>
  )
}
