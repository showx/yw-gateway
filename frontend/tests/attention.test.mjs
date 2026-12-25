import assert from 'node:assert/strict'
import test from 'node:test'
import { attentionTracker, failureLogLink, usageLogLink } from '../src/attention.ts'

const channel = { id: 7, name: 'Channel A' }
const alert = {
  id: 7, employee_id: 23, employee: 'Example Employee', tokens: 600000, priced_cost: 0,
  token_limit: 500000, cost_limit: 5, detected_at: '2026-06-30T16:03:00Z',
  window_start: '2026-06-30T15:58:00Z', window_end: '2026-06-30T16:03:00Z'
}
const both = { reauth_channels: [channel], usage_alerts: [alert] }
const none = { channels: [], usage: [], failures: [] }

test('new events are grouped by category and deduplicated by active event ID', () => {
  const tracker = attentionTracker()
  assert.deepEqual(tracker.update(both), { ...none, channels: [channel], usage: [alert] })
  assert.deepEqual(tracker.update(both), none)
  assert.deepEqual(tracker.update({
    reauth_channels: [{ ...channel, name: 'Renamed' }],
    usage_alerts: [{ ...alert, tokens: 900000 }]
  }), none)
  const another = { ...alert, id: 8 }
  assert.deepEqual(tracker.update({ reauth_channels: null, usage_alerts: [another, another] }),
    { ...none, usage: [another] })
  // Reauthorization was observed and the same channel failed again.
  assert.deepEqual(tracker.update({ reauth_channels: [channel], usage_alerts: [another] }),
    { ...none, channels: [channel] })
  tracker.clear()
})

test('reload remembers only opaque keys and logout clears them', t => {
  const storage = new Map()
  const previous = Object.getOwnPropertyDescriptor(globalThis, 'sessionStorage')
  Object.defineProperty(globalThis, 'sessionStorage', {
    configurable: true,
    value: {
      getItem: key => storage.get(key),
      setItem: (key, value) => storage.set(key, value),
      removeItem: key => storage.delete(key)
    }
  })
  t.after(() => {
    if (previous) Object.defineProperty(globalThis, 'sessionStorage', previous)
    else delete globalThis.sessionStorage
  })
  attentionTracker().update(both)
  assert.deepEqual([...storage.values()].map(value => JSON.parse(value)), [['c7', 'u7']])
  const reloaded = attentionTracker()
  assert.deepEqual(reloaded.update(both), none)
  reloaded.clear()
  assert.equal(storage.size, 0)
  assert.deepEqual(attentionTracker().update(both), { ...none, channels: [channel], usage: [alert] })
})

test('5xx notifications stay separate from reauthorization and re-arm after the burst clears', () => {
  const failure = {channel_id:7, name:'A', failures:3, timeouts:1,
    first_call_at:'2026-06-30T15:49:00Z', last_failure_at:'2026-06-30T16:03:00Z'}
  const tracker = attentionTracker()
  assert.deepEqual(tracker.update({...both, channel_failures:[failure]}),
    { channels:[channel], usage:[alert], failures:[failure] })
  assert.deepEqual(tracker.update({channel_failures:[{...failure, failures:4}]}), none)
  assert.deepEqual(tracker.update({channel_failures:null}), none)
  assert.deepEqual(tracker.update({channel_failures:[failure]}), {...none, failures:[failure]})
  assert.equal(failureLogLink(failure), '#logs?channel_id=7&status=server_error&from=2026-06-30&to=2026-07-01')
  tracker.clear()
})

test('log links use the employee ID and Shanghai dates even across midnight or a long call', () => {
  assert.equal(usageLogLink(alert), '#logs?employee_id=23&from=2026-06-30&to=2026-07-01')
  const sameDay = { ...alert, window_start: '2026-06-30T16:00:00Z' }
  assert.equal(usageLogLink(sameDay), '#logs?employee_id=23&from=2026-07-01&to=2026-07-01')
  assert.equal(usageLogLink({ ...sameDay, first_call_at: '2026-06-30T15:52:39.123456789Z' }),
    '#logs?employee_id=23&from=2026-06-30&to=2026-07-01')
})
