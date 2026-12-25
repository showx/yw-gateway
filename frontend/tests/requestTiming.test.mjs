import test from 'node:test'
import assert from 'node:assert/strict'
import { connectionDetails, endDetails, endLabel, formatOutputSpeed, sampleResult, timingSegments } from '../src/requestTiming.ts'

test('output speed shows the server rate in tokens per second and distinguishes unavailable values', () => {
  assert.deepEqual([12.5, 1000/3, 0.0007, null, undefined, 0, Infinity].map(formatOutputSpeed),
    ['12.5 Token/秒','333.33 Token/秒','<0.01 Token/秒','—','—','—','—'])
})

test('old 499 entries stay unclassified even with output timings or upstream HTTP 200', () => {
  assert.equal(endLabel(499), '阶段未记录')
  assert.equal(endLabel(499, {first_output_ms:10, attempts:[{status:200}]}), '阶段未记录')
  assert.equal(endLabel(499, {end_reason:'unknown'}), '阶段未记录')
  assert.equal(endLabel(200), '')
  assert.equal(endLabel(0), '')
})

test('end labels distinguish observed client failures, upstream failures and responses terminal events', () => {
  assert.equal(endLabel(499, {end_reason:'client_before_output'}), '首次输出前断开')
  assert.equal(endLabel(499, {end_reason:'client_after_output', first_output_ms:0}), '首次输出后断开')
  assert.equal(endLabel(499, {end_reason:'client_write_failed', first_output_ms:15}), '写回客户端失败')
  assert.equal(endLabel(502, {end_reason:'upstream_interrupted'}), '上游中断')
  assert.equal(endLabel(504, {end_reason:'upstream_timeout'}), '上游超时')
  assert.equal(endLabel(200, {end_reason:'completed'}), '已完成')
  assert.equal(endLabel(200, {end_reason:'incomplete'}), '回复未完成')
})

test('only report differing HTTP headers and measured final waits for interrupted or incomplete calls', () => {
  const timing = {response_status:200, first_output_ms:10, max_gap_ms:4000, after_last_output_ms:0}
  assert.deepEqual(endDetails(499, timing), {responseStatus:200, afterOutput:0})
  assert.deepEqual(endDetails(504, {...timing, after_last_output_ms:5000}), {responseStatus:200, afterOutput:5000})
  assert.deepEqual(endDetails(200, {...timing, end_reason:'completed'}), {responseStatus:undefined, afterOutput:undefined})
  assert.deepEqual(endDetails(200, {...timing, end_reason:'incomplete'}), {responseStatus:undefined, afterOutput:0})
  assert.deepEqual(endDetails(499, {first_output_ms:10, max_gap_ms:4000}), {responseStatus:undefined, afterOutput:undefined})
})

test('model output divides forwarding without adding connection or independent probe time', () => {
  const stages = timingSegments({
    total_ms:1000, forward_ms:950, first_output_ms:350, output_ms:650,
    codex_open_ms:100, probe:{total_ms:2000}
  })
  assert.deepEqual(stages.map(s => s.ms), [50,300,650])
})

test('non-streaming calls do not use first HTTP byte as a model output', () => {
  const stages = timingSegments({total_ms:450,forward_ms:400,attempts:[{first_byte_ms:90}]})
  assert.deepEqual(stages.map(s => s.ms), [50,400])
  assert.equal(timingSegments({total_ms:0,forward_ms:0,first_output_ms:0,output_ms:0}).length,3)
})

test('missing connection phases stay absent, fast measurements stay visible', () => {
  assert.equal(connectionDetails({tcp_ms:0, tunnel_ms:230, tls_ms:60}), 'TCP <0.001 秒 · 代理协商 0.23 秒 · TLS 0.06 秒')
  assert.equal(connectionDetails({reused:true}),'')
})

test('network failures report the affected stage, unsupported checks are distinct from failures', () => {
  assert.equal(sampleResult({status:'ok', total_ms:1102}), '1.102 秒')
  assert.equal(sampleResult({status:'timeout', stage:'tunnel'}), '代理协商超时')
  assert.equal(sampleResult({status:'failed', stage:'tls'}), 'TLS 握手失败')
  assert.equal(sampleResult({status:'unsupported', stage:'config'}), '代理配置暂不支持检测')
})
