import assert from 'node:assert/strict'
import test from 'node:test'
import { resetReceipt, resetRequest, resetUnknown } from '../src/channelReset.ts'

const updated_at = '2026-04-03T02:00:00.123456789Z'
const now = Date.parse(updated_at)
const channel = { id: 7, name: 'Team A', email: 'account@example.test', auth_type: 'chatgpt', has_key: true }
const sample = { kind: 'header', channel_id: 7, updated_at, resets: 2 }

test('confirmation binds a single authorized channel to its exact sample, including submillisecond precision', () => {
  const body = resetRequest({ ...channel, enabled: false, owner_employee_id: 12 }, sample, now)
  assert.deepEqual(body, { confirm: true, name: channel.name, email: channel.email, updated_at, resets: 2 })
  for (const change of [{ id: 8 }, { auth_type: 'api_key' }, { has_key: false }, { email: undefined }, { email: ' ' }]) {
    assert.equal(resetRequest({ ...channel, ...change }, sample, now), undefined)
  }
  assert.equal(resetRequest(undefined, sample, now), undefined)
})

test('only a current, successful first-hand reading with a positive count enables redemption', () => {
  assert.equal(resetRequest(channel, undefined, now), undefined)
  for (const change of [
    { kind: 'codex' }, { kind: 'sub2api' }, { previous_resets: true }, { error: 'failed' },
    { needs_reauth: true }, { updated_at: undefined }, { updated_at: 'bad' },
    ...[undefined, null, 0, -1, 0.1, '1', Infinity, NaN].map(resets => ({ resets }))
  ]) {
    assert.equal(resetRequest(channel, { ...sample, ...change }, now), undefined)
  }
  assert.ok(resetRequest(channel, sample, now + 900_000))
  assert.equal(resetRequest(channel, sample, now + 900_001), undefined)
})

test('confirmed and duplicate redemptions use only returned balances for the correct channel', () => {
  const window = { ...sample, resets: 1 }
  const result = resetReceipt(7, { outcome: 'reset', window })
  assert.equal(result.window, window)
  assert.equal(result.warning, false)
  assert.match(result.message, /已使用 1 张/)
  const duplicate = resetReceipt(7, { outcome: 'alreadyRedeemed', window })
  assert.equal(duplicate.window, window)
  assert.match(duplicate.message, /未重复扣卡/)
  for (const entry of [undefined, { ...window, channel_id: 8 }, { ...window, kind: 'codex' }]) {
    const pending = resetReceipt(7, { outcome: 'reset', window: entry })
    assert.equal(pending.window, undefined)
    assert.equal(pending.warning, true)
    assert.match(pending.message, /勿重复使用/)
  }
})

test('warnings survive a successful redemption and ambiguous outcomes never look successful', () => {
  const window = { ...sample, previous_resets: true }
  const pending = resetReceipt(7, { outcome: 'reset', window, warning: '请稍后核对' })
  assert.equal(pending.warning, true)
  assert.match(pending.message, /请稍后核对/)
  for (const reply of [null, {}, { outcome: 'unknown', window }]) {
    assert.deepEqual(resetReceipt(7, reply), { window: undefined, warning: true, message: resetUnknown })
  }
})
