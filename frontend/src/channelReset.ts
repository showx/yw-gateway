import type { Channel, UsageWindow } from './api'
import { historical } from './windowTime.ts'

export const resetUnknown = '重置结果未确认，请先查询用量并核对记录，勿重复使用'

// Keep the original timestamp, including any fractional seconds the server sent.
export function resetRequest(channel: Channel | undefined, window: UsageWindow | undefined, now: number) {
  if (!channel || channel.auth_type !== 'chatgpt' || !channel.has_key || !channel.email?.trim() ||
      window?.kind !== 'header' || window.channel_id !== channel.id || !window.updated_at ||
      historical(window, now) || window.previous_resets ||
      !window.resets || !Number.isSafeInteger(window.resets) || window.resets < 1) return
  return { confirm: true, email: channel.email, name: channel.name, updated_at: window.updated_at, resets: window.resets }
}

export interface ResetResult {
  outcome: 'reset' | 'alreadyRedeemed'
  window?: UsageWindow
  warning?: string
}

export function resetReceipt(id: number, result: ResetResult) {
  if (result?.outcome !== 'reset' && result?.outcome !== 'alreadyRedeemed') {
    return { window: undefined, warning: true, message: resetUnknown }
  }
  const window = result.window?.kind === 'header' && result.window.channel_id === id ? result.window : undefined
  const message = result.outcome === 'reset' ? '已使用 1 张重置卡' : '此操作已处理，未重复扣卡'
  const warning = result.warning || (!window ? '用量未更新，请先查询用量，勿重复使用' : '')
  return { window, warning: !!warning, message: warning ? message + '。' + warning : message }
}
