import assert from 'node:assert/strict'
import test from 'node:test'
import { quotaStatus, resetLabel, usageLabel, windowStatus } from '../src/windowTime.ts'

const now = Date.parse('2026-04-03T10:00:00+08:00')
const at = ms => new Date(now + ms).toISOString()
const sample = (five, seven) => ({ updated_at: at(0), five, seven })
const minute = 60_000
const zeroTime = '0001-01-01T00:00:00Z'

test('missing or invalid percentages do not read as unused quota', () => {
  assert.equal(quotaStatus(undefined, now), 'unknown')
  assert.equal(quotaStatus({ error: 'timeout' }, now), 'unknown')
  for (const percent of [undefined, null, NaN, Infinity, -1, 101, '0']) {
    assert.equal(usageLabel(percent), '—')
    assert.equal(usageLabel(percent, true), '—')
    assert.equal(quotaStatus(sample({ percent }), now), 'unknown')
  }
})

test('used and remaining labels agree and distinguish tiny balances from zero', () => {
  for (const [percent, used, left] of [
    [0, '0%', '100%'], [0.001, '<0.1%', '>99.9%'], [0.1, '0.1%', '99.9%'],
    [21.25, '21.3%', '78.7%'], [79.999, '<80%', '>20%'], [99.9, '99.9%', '0.1%'],
    [99.999, '>99.9%', '<0.1%'], [100, '100%', '0%']
  ]) {
    assert.equal(usageLabel(percent), used)
    assert.equal(usageLabel(percent, true), left)
  }
})

test('a single reported window is enough for a warning and thresholds use the raw reading', () => {
  for (const [percent, expected] of [
    [0, 'normal'], [79.999, 'normal'], [80, 'low'], [99.999, 'low'], [100, 'exhausted']
  ]) {
    assert.equal(quotaStatus(sample({ percent }), now), expected)
    assert.equal(quotaStatus(sample(undefined, { percent }), now), expected)
  }
  assert.equal(quotaStatus(sample({ percent: 80 }, { percent: 100 }), now), 'exhausted')
  assert.equal(quotaStatus(sample({ percent: 0 }, { percent: 85 }), now), 'low')
})

test('a reset invalidates only its own window, without inferring a new balance', () => {
  const source = sample({ percent: 100, reset_at: at(0) }, { percent: 12, reset_at: at(minute) })
  assert.equal(quotaStatus(source, now - 1), 'exhausted')
  assert.equal(windowStatus(source, 'five', now), 'stale')
  assert.equal(quotaStatus(source, now), 'normal')
  assert.equal(quotaStatus(source, now + minute), 'stale')
  assert.equal(quotaStatus(sample({ percent: 92, reset_at: at(-1) }), now), 'stale')
})

test('timeouts, reauthorization and invalid sampling times never trigger balance alerts', () => {
  const source = sample({ percent: 100 }, { percent: 80 })
  for (const issue of [
    { error: 'timeout' }, { needs_reauth: true }, { updated_at: undefined },
    { updated_at: 'bad' }, { updated_at: zeroTime }, { updated_at: at(24 * 60 * minute) }
  ]) {
    assert.equal(quotaStatus({ ...source, ...issue }, now), 'stale')
  }
})

test('a 15-minute-old reading is still valid, older readings are historical', () => {
  const source = sample({ percent: 90 })
  assert.equal(quotaStatus(source, now - 15_000), 'low')
  assert.equal(quotaStatus(source, now + 15 * minute), 'low')
  assert.equal(quotaStatus(source, now + 15 * minute + 1), 'stale')
})

test('an unknown reset time is distinct from a passed deadline or a missing sample', () => {
  for (const reset_at of [undefined, zeroTime, 'invalid']) {
    assert.equal(resetLabel(reset_at, now), '重置时间未知')
    assert.equal(quotaStatus(sample({ percent: 0, reset_at }), now), 'normal')
  }
  assert.equal(resetLabel(at(0), now), '重置时间已到')
  assert.equal(resetLabel(at(minute - 1), now), '不足 1 分钟')
  assert.equal(resetLabel(at(minute), now), '1 分')
  assert.equal(resetLabel(at(61 * minute), now), '1 时 1 分')
  assert.equal(resetLabel(at(49 * 60 * minute), now), '2 天 1 时')
})
