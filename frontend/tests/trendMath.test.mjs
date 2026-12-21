import assert from 'node:assert/strict'
import test from 'node:test'
import { trendPath, trendPoints, trendScale } from '../src/trendMath.ts'

const call = (date,success,failed=0,avg_ms=0) => ({date,requests:success+failed,success,failed,avg_ms})

test('the partial hour compares to the matching prior hour, with no future zeroes', () => {
  const today = [call('2026-08-04 11:00',1),call('2026-08-04 12:00',2),call('2026-08-04 13:00',0)]
  const old = [call('2026-08-03 11:00',3),call('2026-08-03 12:00',4),call('2026-08-03 13:00',0)]
  const points = trendPoints(today,old,'requests','2026-08-04 12:00')
  assert.deepEqual(points.map(p=>[p.current,p.previous,p.partial,p.future]),[
    [1,3,false,false], [2,4,true,false], [null,null,false,true]
  ])
  assert.equal(points[1].old.date,'2026-08-03 12:00')
})

test('rate and latency keep zero measurements but skip buckets without completed calls', () => {
  const days = [call('2026-08-01',0,1), {...call('2026-08-02',0), requests:3}, call('2026-08-03',2,3,123.4)]
  const points = metric => trendPoints(days,undefined,metric,'2026-08-03 11:00')
  assert.deepEqual(points('rate').map(p=>p.current),[0,null,40])
  assert.deepEqual(points('avg_ms').map(p=>p.current),[0,null,123.4])
  assert.deepEqual(points('requests').map(p=>p.current),[1,3,5])
  assert.equal(points('rate')[2].partial,true)
  assert.equal(points('avg_ms')[2].previous,null)
  assert.equal(trendPath([0,null,20,100]),'M12.5,100M62.5,80L87.5,0')
})

test('vertical scales cover both series, keep request ticks integral and allow tiny costs', () => {
  assert.deepEqual(trendScale('rate',[100,null,98]),{base:95,top:100,count:5})
  assert.deepEqual(trendScale('rate',[100,0]),{base:0,top:100,count:5})
  for (const n of [1,2,3,9,17,31,997,1000000]) {
    const {top,count} = trendScale('requests',[0,n,null])
    assert.ok(top>=n)
    assert.ok(Number.isInteger(top/count))
  }
  for (const n of [1e-9,.000005001,0.03,0.1,0.9]) {
    const {top,count} = trendScale('cost',[0,n])
    assert.ok(top >= n-Number.EPSILON && top < n*2)
    assert.ok(count>=1 && count<=4)
  }
})
