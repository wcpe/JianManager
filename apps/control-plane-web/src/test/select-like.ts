import { screen } from '@testing-library/react'
import type userEvent from '@testing-library/user-event'

/**
 * Radix 化控件的原生 selectOptions 等价物（FR-584 迁移）：
 * 原生 `user.selectOptions(trigger, value)` 按 option value 选；Radix SelectItem 的
 * value 不落 DOM 属性，故 NativeSelect 适配层在 item 上带 `data-value`（原始字面值），
 * 本 helper 按它定位并点击。trigger 传 getByLabelText 等拿到的 combobox 元素。
 */
export async function selectValueLike(
  user: ReturnType<typeof userEvent.setup>,
  trigger: HTMLElement,
  value: string,
): Promise<void> {
  const { waitFor } = await import('@testing-library/react')
  await user.click(trigger)
  const listbox = await screen.findByRole('listbox')
  // 选项数据多为异步加载：在 listbox 内等到目标出现（不存在则按原语义超时抛错）。
  let item: Element | null = null
  await waitFor(() => {
    item = listbox.querySelector(`[data-value="${CSS.escape(value)}"]`)
    if (!item) {
      const available = Array.from(listbox.querySelectorAll('[data-value]')).map((el) => el.getAttribute('data-value'))
      throw new Error(`selectValueLike: 找不到 value=${JSON.stringify(value)} 的选项；当前可选项：${JSON.stringify(available)}`)
    }
  })
  await user.click(item as unknown as HTMLElement)
}

/**
 * 打开 Radix 化的下拉并按序号点击第 index 个选项（替代原生「取 option 元素再选」的写法）。
 * 选项仅在下拉打开时挂载，等待其出现后再点。
 */
export async function pickOptionAt(
  user: ReturnType<typeof userEvent.setup>,
  trigger: HTMLElement,
  index: number,
): Promise<void> {
  await user.click(trigger)
  const listbox = await screen.findByRole('listbox')
  await waitForOptions(listbox, index)
  const options = listbox.querySelectorAll('[role="option"]')
  await user.click(options[index] as HTMLElement)
}

async function waitForOptions(listbox: HTMLElement, index: number): Promise<void> {
  const { waitFor } = await import('@testing-library/react')
  await waitFor(() => {
    if (listbox.querySelectorAll('[role="option"]').length <= index) {
      throw new Error(`选项未就绪：需要 index=${index}，当前 ${listbox.querySelectorAll('[role="option"]').length} 个`)
    }
  })
}
