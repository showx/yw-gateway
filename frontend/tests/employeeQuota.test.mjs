import assert from 'node:assert/strict'
import test from 'node:test'
import { periods, quotaWarnings } from '../src/employeeQuota.ts'

const base={ daily_quota:0, weekly_quota:0, quota:0, total_quota:0,
  daily_spent:0, weekly_spent:0, spent:0, total_spent:0 }

test('an unlimited period never raises a spending warning',()=>{
  assert.deepEqual(quotaWarnings({...base,spent:30,total_spent:90}), [])
})
test('each period warns on its own 80% threshold and after a cap reduction',()=>{
  for (const {limit,cost,title} of periods) {
    assert.deepEqual(quotaWarnings({...base,[limit]:10,[cost]:7.999}), [])
    assert.deepEqual(quotaWarnings({...base,[limit]:10,[cost]:8}), [title+'已用 80%'])
    assert.deepEqual(quotaWarnings({...base,[limit]:9,[cost]:10}), [title+'已达上限'])
  }
})
test('a healthy month does not hide daily or cumulative warnings',()=>{
  assert.deepEqual(quotaWarnings({...base, daily_quota:1,daily_spent:1,quota:100,spent:10,
    total_quota:200,total_spent:170}), ['今日已达上限','累计已用 85%'])
})
