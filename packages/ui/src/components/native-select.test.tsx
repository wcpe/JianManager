import { render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import type { ChangeEventHandler } from "react"
import { beforeAll, describe, expect, it, vi } from "vitest"

import { NativeSelect, NativeSelectOption } from "./native-select"

/**
 * NativeSelect 契约（2026-12 Radix 化后）：对外保留原生 select 的 props/children API，
 * 对内是 shadcn Select（Radix）——trigger 仍是 role=combobox；选择经合成 onChange 回调
 * 且 target.value 可读；size 走 data 钩子；空串 value 经 sentinel 映射可用。
 */

// Radix Select 在 jsdom 缺这几个 API（与应用侧测试同款 polyfill）。
beforeAll(() => {
  if (!Element.prototype.scrollIntoView) Element.prototype.scrollIntoView = () => {}
  if (!Element.prototype.hasPointerCapture) Element.prototype.hasPointerCapture = () => false
  if (!Element.prototype.setPointerCapture) Element.prototype.setPointerCapture = () => {}
  if (!Element.prototype.releasePointerCapture) Element.prototype.releasePointerCapture = () => {}
})

function selectChange(value: string) {
  return expect.objectContaining({
    target: expect.objectContaining({ value }),
    currentTarget: expect.objectContaining({ value }),
  })
}

describe("NativeSelect", () => {
  it("选择选项经合成 onChange 回调且 target.value 可读", async () => {
    const user = userEvent.setup()
    const onChange = vi.fn<ChangeEventHandler<HTMLSelectElement>>()
    render(
      <NativeSelect aria-label="部署方式" size="sm" defaultValue="a" onChange={onChange}>
        <NativeSelectOption value="a">就地</NativeSelectOption>
        <NativeSelectOption value="b">迁移</NativeSelectOption>
      </NativeSelect>,
    )

    const trigger = screen.getByRole("combobox", { name: "部署方式" })
    expect(trigger).toHaveAttribute("data-size", "sm")
    expect(trigger).toHaveTextContent("就地")

    await user.click(trigger)
    await user.click(await screen.findByRole("option", { name: "迁移" }))

    expect(onChange).toHaveBeenCalledExactlyOnceWith(selectChange("b"))
    expect(trigger).toHaveTextContent("迁移")
  })

  it("受控值与空串选项（sentinel 映射）", async () => {
    const user = userEvent.setup()
    const onChange = vi.fn<ChangeEventHandler<HTMLSelectElement>>()
    render(
      <NativeSelect aria-label="状态" value="" onChange={onChange}>
        <NativeSelectOption value="">全部</NativeSelectOption>
        <NativeSelectOption value="running">运行中</NativeSelectOption>
      </NativeSelect>,
    )

    const trigger = screen.getByRole("combobox", { name: "状态" })
    // 空串受控值命中空串选项，其文案照常显示（原生语义一致）。
    expect(trigger).toHaveTextContent("全部")

    await user.click(trigger)
    await user.click(await screen.findByRole("option", { name: "运行中" }))
    expect(onChange).toHaveBeenCalledExactlyOnceWith(selectChange("running"))
  })

  it("数字 value 按原生语义字符串化回调", async () => {
    const user = userEvent.setup()
    const onChange = vi.fn<ChangeEventHandler<HTMLSelectElement>>()
    render(
      <NativeSelect aria-label="存储" defaultValue={0} onChange={onChange}>
        <NativeSelectOption value={0}>本地</NativeSelectOption>
        <NativeSelectOption value={9}>远端</NativeSelectOption>
      </NativeSelect>,
    )

    await user.click(screen.getByRole("combobox", { name: "存储" }))
    await user.click(await screen.findByRole("option", { name: "远端" }))
    // 原生 DOM 里 option value 恒为字符串；调用点的 Number(e.target.value) 依赖这一行为。
    expect(onChange).toHaveBeenCalledExactlyOnceWith(selectChange("9"))
  })
})
