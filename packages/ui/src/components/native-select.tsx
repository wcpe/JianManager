"use client"
/**
 * @file NativeSelect：原生 select API 的 Radix 实现适配层（2026-12 FR-584 迁移）。
 *       历史：原是原生 `<select>` 的样式化包装；用户要求全站消灭原生控件观感后，
 *       140+ 调用点逐一手改成本与风险都不可行——改为在本组件内部以 shadcn Select
 *       （Radix）实现，对外 props/children 契约（value/onChange/option 子元素）不变：
 *       - 子元素 `<option>` / `<NativeSelectOption>` 仅作数据声明被内省，不落原生 DOM；
 *       - onChange 仍按原生语义回调（合成事件只保证 `target.value` 可读，调用点全部如此）；
 *       - 空串 value 映射到内部 sentinel（Radix SelectItem 禁空串）。
 *       新代码请直接用 `./select` 的 Select 组合式 API；本层为存量迁移的兼容桥。
 * @input  ./select 的 Radix Select 原语
 * @output NativeSelect、NativeSelectOption、NativeSelectOptGroup
 * @sync   行为/样式变更时同步 native-select.test.tsx
 * @since  上游 shadcn 基线拉取适配（2026-10）；Radix 化改造（2026-12）
 */
import * as React from "react"

import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "./select"

/** Radix SelectItem 禁止空串 value；原生空串选项（占位/「全部」语义）映射到内部 sentinel。 */
const EMPTY_SENTINEL = "__native_select_empty__"

function toKey(v: unknown): string {
  const s = v == null ? "" : String(v)
  return s === "" ? EMPTY_SENTINEL : s
}

function fromKey(key: string): string {
  return key === EMPTY_SENTINEL ? "" : key
}

interface OptionSpec {
  key: string
  label: React.ReactNode
  disabled?: boolean
}

/** 内省 option/NativeSelectOption 子元素为数据声明；fragment 递归展开（`.map` 数组由 toArray 拍平）。 */
function collectOptions(children: React.ReactNode): OptionSpec[] {
  const out: OptionSpec[] = []
  for (const child of React.Children.toArray(children)) {
    if (!React.isValidElement(child)) continue
    if (child.type === React.Fragment) {
      out.push(...collectOptions((child.props as { children?: React.ReactNode }).children))
      continue
    }
    if (child.type !== "option" && child.type !== NativeSelectOption) continue
    const props = child.props as { value?: string | number; children?: React.ReactNode; disabled?: boolean }
    // 原生语义：option 无 value 属性时以文本内容为值。
    const raw = props.value ?? (typeof props.children === "string" ? props.children : "")
    out.push({ key: toKey(raw), label: props.children, disabled: props.disabled })
  }
  return out
}

type NativeSelectProps = Omit<React.ComponentProps<"select">, "size" | "multiple"> & {
  size?: "sm" | "default"
}

function NativeSelect({ className, size = "default", value, defaultValue, onChange, children, disabled, ...props }: NativeSelectProps) {
  const options = React.useMemo(() => collectOptions(children), [children])

  const controlled = value !== undefined
  const controlledKey = controlled ? toKey(value) : undefined
  const defaultKey = !controlled && defaultValue !== undefined ? toKey(defaultValue) : undefined

  // 未受控时本地跟踪选中值（Radix 是受控组件模型；原生 defaultValue 语义靠它复刻）。
  const [innerKey, setInnerKey] = React.useState<string | undefined>(defaultKey)
  const currentKey = controlled ? controlledKey : innerKey

  const handleChange = (key: string) => {
    if (!controlled) setInnerKey(key)
    if (!onChange) return
    const v = fromKey(key)
    // 合成事件只保证 target.value / currentTarget.value 可读——全站调用点都仅读这两个字段；
    // 其余事件字段（bubbles/preventDefault 等）无人消费，不造全量假货。
    const synthetic = {
      target: { value: v },
      currentTarget: { value: v },
    } as React.ChangeEvent<HTMLSelectElement>
    ;(onChange as React.ChangeEventHandler<HTMLSelectElement>)(synthetic)
  }

  return (
    <Select
      value={currentKey}
      onValueChange={handleChange}
      disabled={disabled}
    >
      <SelectTrigger size={size} className={className} {...(props as Record<string, unknown>)}>
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {options.map((o, i) => (
          <SelectItem key={`${o.key}-${i}`} value={o.key} disabled={o.disabled} data-value={fromKey(o.key)}>
            {o.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}

/** 兼容性数据声明组件：仅作 NativeSelect 子元素被内省，自身永不渲染为 DOM。 */
function NativeSelectOption({ className, ...props }: React.ComponentProps<"option">) {
  void className
  return <option data-slot="native-select-option" {...props} />
}

function NativeSelectOptGroup({ className, ...props }: React.ComponentProps<"optgroup">) {
  void className
  return <optgroup data-slot="native-select-optgroup" {...props} />
}

export { NativeSelect, NativeSelectOptGroup, NativeSelectOption }
