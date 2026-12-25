import type { LogEntry, Route } from './api'

const hitPercent = new Intl.NumberFormat('en-US', {maximumFractionDigits:2})
export function formatCacheHitRate(rate:number | null | undefined) {
  if (rate == null || !Number.isFinite(rate) || rate < 0 || rate > 100) return '—'
  if (rate > 0 && rate < 0.01) return '<0.01%'
  if (rate > 99.99 && rate < 100) return '>99.99%'
  return hitPercent.format(rate) + '%'
}

// Empty number inputs request automatic pricing. A literal 0 is a free tier.
export function modelDraft(model?: Route, channel = 0) {
  return {
    name: model?.name ?? '',
    channel_id: model?.channel_id ?? channel,
    upstream_model: model?.upstream_model ?? '',
    enabled: model?.enabled ?? true,
    input_price: model?.input_price ?? 0,
    output_price: model?.output_price ?? 0,
    cache_read_price: model?.cache_read_price ?? '' as const,
    cache_write_price: model?.cache_write_price ?? '' as const
  }
}

export function modelPayload(form: ReturnType<typeof modelDraft>) {
  return {
    ...form,
    cache_read_price: form.cache_read_price === '' ? null : form.cache_read_price,
    cache_write_price: form.cache_write_price === '' ? null : form.cache_write_price
  }
}

// Input already includes both cache buckets. Historical calls lack a price
// snapshot, so never infer their split or borrow today's model prices.
export function billingItems(call: LogEntry) {
  if (call.input_price == null || call.output_price == null) return []
  const items = []
  if (!call.input_estimated) {
    const read = call.cache_read_tokens ?? 0
    const write = call.cache_write_tokens ?? 0
    items.push({ name: '普通输入', tokens: call.input_tokens - read - write, price: call.input_price })
    if (read) items.push({ name: '缓存读取', tokens: read, price: call.cache_read_price })
    if (write) items.push({ name: '缓存写入', tokens: write, price: call.cache_write_price })
  }
  if (!call.output_estimated) items.push({ name: '输出', tokens: call.output_tokens, price: call.output_price })
  return items
}
