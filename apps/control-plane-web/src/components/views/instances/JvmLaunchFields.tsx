import { type ComponentProps, useContext, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { cn } from '@jianmanager/ui'
import { NativeSelect } from '@jianmanager/ui/components/native-select'

import { buildJvmCommand, parseJvmCommand, splitMemSpec, joinMemSpec, type JvmCommandParts } from './jvm-command'
import { LaunchWriteContext } from './launch-write-context'

/**
 * JVM 启动命令结构化编辑器（纯受控视图）：把单行 java 命令拆成
 * 内存/GC/jar/程序参数/额外 JVM 标志五个直观字段，编辑任一字段即重建完整命令上行。
 *
 * 数据契约：唯一真源仍是命令字符串（上游 `command`/`onChange`），字段只是它的
 * 结构化投影——`parse → 改字段 → build` 全在纯函数层完成，解析器保序保留全部
 * 额外标志与程序参数 token，不存在「编辑器吞掉手写参数」的路径。
 */

const MEM_UNITS = ['K', 'M', 'G'] as const

/** Radix 菜单在门户中渲染。显式禁用触发器，权限变化时只重建下拉框，收起已展开的菜单。 */
function LaunchSelect(props: ComponentProps<typeof NativeSelect>) {
  const canWrite = useContext(LaunchWriteContext)
  return <NativeSelect {...props} key={canWrite ? 'edit' : 'readonly'} disabled={!canWrite} />
}

function MemInput({
  label,
  value,
  onChange,
  hint,
}: {
  label: string
  /** 原始内存值（如 2G / 512M）；空串=未指定。 */
  value: string
  onChange: (next: string) => void
  hint: string
}) {
  const { amount, unit } = splitMemSpec(value)
  return (
    <label className="flex min-w-0 items-center gap-1.5">
      <span className="shrink-0 text-muted-foreground" title={hint}>{label}</span>
      <input
        className="h-7 w-14 rounded-md border bg-background px-1.5 font-mono text-xs"
        value={amount}
        inputMode="decimal"
        placeholder="—"
        title={hint}
        onChange={(e) => onChange(joinMemSpec(e.target.value, unit || 'G'))}
      />
      <LaunchSelect
        className="h-7 w-[4.2rem] px-1.5 text-xs"
        value={unit || 'G'}
        onChange={(e) => onChange(joinMemSpec(amount, (e.target as HTMLSelectElement).value))}
        aria-label={`${label} unit`}
      >
        {MEM_UNITS.map((u) => (
          <option key={u} value={u}>{u}</option>
        ))}
      </LaunchSelect>
    </label>
  )
}

const INPUT_CLS = 'h-7 min-w-0 flex-1 rounded-md border bg-background px-2 font-mono text-xs'

export function JvmLaunchFields({ command, onChange }: { command: string; onChange: (next: string) => void }) {
  const { t } = useTranslation()
  // 字段草稿是编辑期的真源：若直接派生自 command，输入中态会被重建归一化吃掉
  // （典型：程序参数打空格——build 时 trim 掉尾空格，受控值回弹，空格再也打不进去）。
  // 同步判据：外部变化（实例刷新/raw 模式手改）时重建值与 command 不等 → 重派生；
  // 自身编辑上行的 command 与草稿重建值恒等 → 不动草稿，输入中态保留。
  const [draft, setDraft] = useState<JvmCommandParts | undefined>(() => parseJvmCommand(command))

  useEffect(() => {
    const parsed = parseJvmCommand(command)
    if (!parsed) return
    // eslint-disable-next-line react-hooks/set-state-in-effect -- 外部命令变化时同步草稿（自身上行变化被判据排除）
    setDraft((prev) => (prev && buildJvmCommand(prev) === command ? prev : parsed))
  }, [command])

  const parts = draft ?? parseJvmCommand(command)
  if (!parts) return null

  const update = (patch: Partial<JvmCommandParts>) => {
    const next = { ...parts, ...patch }
    setDraft(next)
    onChange(buildJvmCommand(next))
  }

  return (
    <div className="space-y-2 rounded-lg border border-border/60 bg-muted/20 p-2.5" data-testid="jvm-launch-fields">
      {/* 内存 + GC 一行：占比语义最强的三个字段聚首。 */}
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        <MemInput
          label={t('binary.jvmXms')}
          value={parts.xms}
          hint={t('binary.jvmXmsHint')}
          onChange={(xms) => update({ xms })}
        />
        <MemInput
          label={t('binary.jvmXmx')}
          value={parts.xmx}
          hint={t('binary.jvmXmxHint')}
          onChange={(xmx) => update({ xmx })}
        />
        <label className="flex min-w-0 items-center gap-1.5">
          <span className="shrink-0 text-muted-foreground" title={t('binary.jvmGcHint')}>{t('binary.jvmGc')}</span>
          <LaunchSelect
            className="h-7 w-[7.5rem] px-1.5 text-xs"
            value={parts.gc}
            onChange={(e) => update({ gc: (e.target as HTMLSelectElement).value })}
            aria-label={t('binary.jvmGc')}
          >
            <option value="">{t('binary.jvmGcDefault')}</option>
            {['G1GC', 'ZGC', 'ShenandoahGC', 'ParallelGC', 'SerialGC'].map((gc) => (
              <option key={gc} value={gc}>{gc}</option>
            ))}
          </LaunchSelect>
        </label>
      </div>
      {/* jar + 程序参数一行。 */}
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        <label className="flex min-w-0 flex-1 items-center gap-1.5">
          <span className="shrink-0 text-muted-foreground" title={t('binary.jvmJarHint')}>{t('binary.jvmJar')}</span>
          <input
            className={cn(INPUT_CLS, 'max-w-56')}
            value={parts.jarFile}
            onChange={(e) => update({ jarFile: e.target.value })}
          />
        </label>
        <label className="flex min-w-0 flex-1 items-center gap-1.5">
          <span className="shrink-0 text-muted-foreground" title={t('binary.jvmProgArgsHint')}>{t('binary.jvmProgArgs')}</span>
          <input
            className={INPUT_CLS}
            value={parts.programArgs}
            placeholder="nogui"
            onChange={(e) => update({ programArgs: e.target.value })}
          />
        </label>
      </div>
      {/* 额外 JVM 标志 + java 可执行一行（进阶字段，保序原样透传）。 */}
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        <label className="flex min-w-0 flex-[2] items-center gap-1.5">
          <span className="shrink-0 text-muted-foreground" title={t('binary.jvmExtraHint')}>{t('binary.jvmExtra')}</span>
          <input
            className={INPUT_CLS}
            value={parts.extraFlags}
            placeholder="-Dfile.encoding=UTF-8 -XX:+UseG1GC…"
            onChange={(e) => update({ extraFlags: e.target.value })}
          />
        </label>
        <label className="flex min-w-0 flex-1 items-center gap-1.5">
          <span className="shrink-0 text-muted-foreground" title={t('binary.jvmBinHint')}>{t('binary.jvmBin')}</span>
          <input
            className={cn(INPUT_CLS, 'max-w-36')}
            value={parts.javaBin}
            onChange={(e) => update({ javaBin: e.target.value })}
          />
        </label>
      </div>
    </div>
  )
}
