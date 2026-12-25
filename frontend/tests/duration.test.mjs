import test from 'node:test'
import assert from 'node:assert/strict'
import { filterMilliseconds, filterSeconds, formatSeconds, measuredSeconds } from '../src/duration.ts'

test('seconds preserve milliseconds, fractional averages and small chart ticks', () => {
  assert.deepEqual([0,1,38,999,1000,2351,65432,1194.5,0.025].map(formatSeconds),
    ['0 秒','0.001 秒','0.038 秒','0.999 秒','1 秒','2.351 秒','65.432 秒','1.1945 秒','0.000025 秒'])
  assert.equal(measuredSeconds(0), '<0.001 秒')
  assert.equal(measuredSeconds(1), '0.001 秒')
  assert.equal(measuredSeconds(undefined), '—')
  assert.equal(formatSeconds(-1), '—')
})

test('saved min_ms thresholds round-trip through decimal seconds without changing the cutoff', () => {
  for (const [ms, seconds] of [['0','0'],['1','0.001'],['120','0.12'],['1000','1'],['1001','1.001'],
    ['2351','2.351'],['65000','65'],['9007199254740991','9007199254740.991']]) {
    assert.equal(filterSeconds(ms), seconds)
    assert.equal(filterMilliseconds(seconds), ms)
  }
  assert.equal(filterMilliseconds('.5'), '500')
  assert.equal(filterMilliseconds('1.250'), '1250')
  for (const bad of ['', '.', '-1', '1.0001', '1e3', '0.01 秒', '9007199254740.992']) {
    assert.equal(filterMilliseconds(bad), undefined)
  }
})
