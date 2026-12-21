import assert from 'node:assert/strict'
import test from 'node:test'
import { occupancy, pricingNotes, readPersonalUsage, tightest, timestamp, usd } from '../src/personalUsage.ts'

const sample = {
  as_of:'2026-10-31T16:30:00Z',pricing:'partial',
  periods:['day','week','month','total'].map(period=>({
    period,limit:null,spent:0,held:0,remaining:null,reset_at:null,
    requests:0,input_tokens:0,output_tokens:0,
  })),
}
const key = 'fixture-personal-query'
const query = ()=>readPersonalUsage(key,new AbortController().signal)

test('effective amount is the smallest dollar balance after holds, including ties',()=>{
  const [d,w,m,t] = sample.periods
  assert.deepEqual(tightest(sample.periods),[])
  const rows = [
    {...d,limit:5,spent:1,held:1,remaining:3},
    w,
    {...m,limit:100,spent:95,held:0,remaining:5},
    {...t,limit:200,spent:196,held:1,remaining:3},
  ]
  assert.deepEqual(tightest(rows).map(p=>p.period),['day','total'])
  assert.deepEqual(occupancy(rows[0]),{paid:20,held:20,used:40,percent:'40%'})
  assert.equal(occupancy(w),null)
  rows[2].held=5
  rows[2].remaining=0
  assert.deepEqual(tightest(rows),[rows[2]])
  assert.equal(occupancy(rows[2]).percent,'100%')
  assert.deepEqual(occupancy({...rows[2],spent:105}),{paid:100,held:0,used:100,percent:'100%'})
})

test('unlimited, free, small and exhausted balances stay distinct',()=>{
  assert.equal(usd(null),'不限额')
  assert.equal(usd(0),'$0.00')
  assert.equal(usd(0.000000001),'$0.000000001')
  assert.match(pricingNotes.free,/单价均为 0/)
  assert.ok(pricingNotes.partial && pricingNotes.unavailable && !pricingNotes.priced)
  assert.equal(timestamp(sample.as_of),'2026-11-01 00:30:00')
})

test('only send the credential as a bearer token to the fixed same-origin endpoint',async t=>{
  const response = structuredClone(sample)
  response.hidden = key
  response.periods[0].hidden = key
  response.periods.reverse()
  t.mock.method(globalThis,'fetch',async (url,init)=>{
    assert.equal(url,'/v1/usage/personal')
    assert.equal(init.method,'GET')
    assert.equal(init.body,undefined)
    assert.equal(init.mode,'same-origin')
    assert.equal(init.credentials,'omit')
    assert.equal(init.cache,'no-store')
    assert.equal(init.redirect,'error')
    assert.equal(init.referrerPolicy,'no-referrer')
    assert.equal(init.headers.Authorization,'Bearer '+key)
    return Response.json(response)
  })
  assert.deepEqual(await query(),sample)
})

test('reject malformed responses and never expose server or network error text',async t=>{
  let mock = ()=>Promise.reject(new Error(key))
  t.mock.method(globalThis,'fetch',()=>mock())
  const safe = e=>e instanceof Error && !e.message.includes(key)
  await assert.rejects(query(),safe)
  for (const status of [401,403,429,500]) {
    mock = async ()=>Response.json({error:key},{status})
    await assert.rejects(query(),safe)
  }
  for (const edit of [
    r=>r.periods.pop(), r=>r.periods[1].period='day', r=>r.pricing=key,
    r=>delete r.periods[0].limit, r=>r.periods[1].remaining=0, r=>r.periods[2].spent=key,
  ]) {
    const r=structuredClone(sample)
    edit(r)
    mock=async ()=>Response.json(r)
    await assert.rejects(query(),safe)
  }
})
