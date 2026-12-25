import test from 'node:test'
import assert from 'node:assert/strict'
import { dashboardDefault, dashboardViewParams, reportRange } from '../src/reportDates.ts'

test('the default is a single Shanghai day even across midnight and year boundaries',()=>{
  assert.equal(dashboardDefault,'今天')
  assert.deepEqual(reportRange(undefined,new Date('2026-12-31T15:59:59Z')), {from:'2026-12-31',to:'2026-12-31'})
  assert.deepEqual(reportRange(undefined,new Date('2026-12-31T16:00:00Z')), {from:'2027-01-01',to:'2027-01-01'})
})

test('the default URL follows today but explicit dates and detail queries stay fixed',()=>{
  const filters={from:'2026-12-24',to:'2026-12-24',employee_id:'42',sort:'tokens'}
  const nextDay = new Date('2026-12-24T16:01:00Z')
  const reopen = follow => ({...reportRange(undefined,nextDay),...Object.fromEntries(dashboardViewParams(filters,follow))})
  assert.deepEqual(reopen(true),{...filters,from:'2026-12-25',to:'2026-12-25'})
  assert.deepEqual(reopen(false), filters)
  assert.equal(filters.from,'2026-12-24')
})

test('manual ranges retain their existing meaning',()=>{
  const now=new Date('2026-12-24T04:00:00Z')
  assert.deepEqual(reportRange('本月',now), {from:'2026-12-01',to:'2026-12-24'})
  assert.deepEqual(reportRange('昨天',now), {from:'2026-12-23',to:'2026-12-23'})
  assert.deepEqual(reportRange('近 30 天',now), {from:'2026-11-25',to:'2026-12-24'})
})
