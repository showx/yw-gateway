import assert from 'node:assert/strict'
import test from 'node:test'
import { duration, phaseLabel, requestActivity, timeoutLabel } from '../src/activeRequests.ts'
import { attentionTracker, quietTask } from '../src/attention.ts'

test('the displayed request timeout is the recorded policy, never a model or status inference', () => {
  for (const [key,label] of [['chat','普通聊天'],['codex','Codex 编程'],['reasoning','深度推理'],['default','其他请求']]) {
    assert.equal(timeoutLabel({timeout_class:key,timeout_seconds:432}), label+' · 432 秒')
  }
  assert.equal(timeoutLabel(), '')
  assert.equal(timeoutLabel({timeout_class:'future',timeout_seconds:180}), '')
  assert.equal(timeoutLabel({timeout_class:'chat'}), '')
  assert.equal(timeoutLabel({end_reason:'upstream_timeout',timeout_seconds:180}), '')
})

test('live rows prioritize server warnings without guessing from elapsed time or mutating the snapshot', () => {
  const rows = [
    {request_id:'a',warning:'none',quiet_ms:200000,elapsed_ms:400000},
    {request_id:'b',warning:'slow',quiet_ms:61000},
    {request_id:'c',warning:'stalled',quiet_ms:156000},
    {request_id:'d',warning:'slow',quiet_ms:69000},
  ]
  const activity = requestActivity({requests:rows})
  assert.deepEqual(activity.rows.map(r=>r.request_id),['c','d','b','a'])
  assert.equal(activity.stalled,1)
  assert.equal(activity.slow,2)
  assert.equal(rows[0].request_id,'a')
  assert.deepEqual(requestActivity({requests:[]}),{rows:[],slow:0,stalled:0})
})

test('the most recent event is reported separately from the duration without a progress event', () => {
  assert.deepEqual(['waiting','reasoning','output','tool','other'].map(phaseLabel),
    ['等待首个事件','推理','模型输出','工具调用','未记录'])
  assert.deepEqual([0,500,59999,60000,127000,undefined].map(duration),
    ['<1 秒','<1 秒','59 秒','1 分 0 秒','2 分 7 秒','—'])
})

test('global warnings use non-overlapping server counts and configured thresholds', () => {
  assert.equal(quietTask({}),undefined)
  const task = quietTask({slow_requests:2,stalled_requests:3,warn_seconds:35,alert_seconds:75})
  assert.equal(task.count,5)
  assert.equal(task.urgent,true)
  assert.equal(task.name,'请求无进展 · 告警 3 · 预警 2')
  assert.equal(task.description,'连续无进展 35 秒预警，75 秒告警')
  assert.equal(task.href,'#logs?status=pending')
})

test('notifications fire on entry and escalation, not for repeated polls or a downgrade', () => {
  const tracker = attentionTracker()
  const slow = {slow_requests:2}
  const high = {stalled_requests:1}
  assert.equal(tracker.update(slow).quiet.count,2)
  assert.equal(tracker.update({slow_requests:3}).quiet,undefined)
  assert.equal(tracker.update(high).quiet.urgent,true)
  assert.equal(tracker.update({...slow,...high}).quiet,undefined)
  assert.equal(tracker.update(slow).quiet,undefined)
  tracker.update({})
  assert.equal(tracker.update(high).quiet.urgent,true)
  assert.equal(tracker.update(slow).quiet,undefined)
  tracker.clear()
})
