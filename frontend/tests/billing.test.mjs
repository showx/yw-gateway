import test from 'node:test'
import assert from 'node:assert/strict'
import { billingItems, formatCacheHitRate, modelDraft, modelPayload } from '../src/billing.ts'

test('cache hit percentages preserve real misses, complete hits and unknown rates', () => {
  assert.deepEqual([null, undefined, -1, 101, NaN, 0, 0.001, 17.5, 200/3, 99.999, 100].map(formatCacheHitRate),
    ['—', '—', '—', '—', '—', '0%', '<0.01%', '17.5%', '66.67%', '>99.99%', '100%'])
})

const route = {
  id: 1, channel_id: 8, name: 'alias', upstream_model: 'gpt-6.3-astra', enabled: false,
  input_price: 8, output_price: 40, cache_read_price: null, cache_write_price: 0,
  effective_cache_read_price: 0.4, effective_cache_write_price: 0
}

test('model edits preserve a free tier without pinning automatic rates', () => {
  const form = modelDraft(route, 10)
  assert.equal(form.cache_read_price, '')
  assert.equal(form.cache_write_price, 0)
  assert.deepEqual(modelPayload(form), {
    channel_id: 8, name: 'alias', upstream_model: 'gpt-6.3-astra', enabled: false,
    input_price: 8, output_price: 40, cache_read_price: null, cache_write_price: 0
  })
  form.cache_read_price = 0.25
  form.cache_write_price = ''
  assert.equal(modelPayload(form).cache_read_price, 0.25)
  assert.equal(modelPayload(form).cache_write_price, null)
  const created = modelPayload(modelDraft(undefined, 10))
  assert.equal(created.channel_id, 10)
  assert.equal(created.cache_read_price, null)
  assert.equal(created.cache_write_price, null)
})

const call = {
  input_tokens: 100000, cache_read_tokens: 80000, cache_write_tokens: 10000, output_tokens: 1000,
  input_price: 8, cache_read_price: 0.4, cache_write_price: 10, output_price: 40
}

test('the charge breakdown counts each input token once and retains the settled prices', () => {
  const items = billingItems(call)
  assert.deepEqual(items.map(({ tokens, price }) => [tokens, price]), [
    [10000, 8], [80000, 0.4], [10000, 10], [1000, 40]
  ])
  assert.equal(items.reduce((sum, item) => sum + item.tokens * item.price, 0) / 1e6, 0.252)
  assert.equal(billingItems({ ...call, cache_read_price: 0 })[1].price, 0)
})

test('only confirmed items with a price snapshot are shown, including explicit zeros', () => {
  assert.deepEqual(billingItems({ estimated: true, input_tokens: 23197323, output_tokens: 0 }), [])
  assert.deepEqual(billingItems({ ...call, input_estimated: true, output_estimated: true }), [])
  assert.deepEqual(billingItems({ ...call, input_estimated: true, output_tokens: 0 }),
    [{ name: '输出', tokens: 0, price: 40 }])
  assert.deepEqual(billingItems({ ...call, output_estimated: true }), billingItems(call).slice(0, 3))
})
