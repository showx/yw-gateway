import test from 'node:test'
import assert from 'node:assert/strict'
import { briefUSD, costPerCall, hourLabel, logLink, percent, successRate, trendCSV } from '../src/analytics.ts'

const row={date:'2026-05-04 08:00',requests:5,success:3,failed:1,pending:1,avg_ms:0,
  tokens:33,input_tokens:26,output_tokens:7,cache_read_tokens:20,cache_write_tokens:4,cost:0.000000003,estimated_cost:0.000000001,
  held_cost:10,overage_cost:0,limited:1,server_error:0}

test('rates and per-call charges exclude pending requests and respect tiny amounts',()=>{
  assert.equal(successRate(row),75)
  assert.equal(costPerCall(row),0.00000000075)
  assert.equal(briefUSD(costPerCall(row)),'<$0.000000001')
  assert.equal(briefUSD(row.cost),'$0.000000003')
  assert.equal(briefUSD(198.1415695),'$198.14')
  assert.equal(briefUSD(0),'$0.00')
  const pending={...row,success:0,failed:0}
  assert.equal(costPerCall(pending),undefined)
  assert.equal(percent(successRate(pending)),'—')
  assert.equal(percent(99.99),'>99.9%')
  assert.equal(percent(0.003),'<0.1%')
})

test('drilldown preserves zero hour, Monday, team, alias and narrower error filters',()=>{
  const active={from:'2026-05-04',team_id:'0',model:'a+b&c',status:'limited'}
  const hash=logLink(active,{status:'error',hour:'0',weekday:'0',min_ms:'0'})
  assert.ok(hash.startsWith('#logs?'))
  assert.deepEqual(Object.fromEntries(new URLSearchParams(hash.split('?')[1])),{...active,hour:'0',weekday:'0',min_ms:'0'})
  assert.equal(hourLabel(0),'00:00–01:00')
  assert.equal(hourLabel(23),'23:00–24:00')
  for (const status of ['recorded_499','legacy_499','client_before_output','client_after_output','client_write_failed']) {
    assert.equal(logLink({status},{status:'error'}), '#logs?status='+status)
  }
})

test('trend CSV pairs baseline and current buckets, skips future hours and differentiates 0 ms from pending',()=>{
  const future={...row,date:'2026-05-04 09:00'}
  const prior={...row,date:'2026-05-03 08:00',success:0,failed:0,pending:5}
  const csv=trendCSV([row,future],[prior,{...prior,date:'2026-05-03 09:00'}],'2026-05-04 08:13')
  const lines=csv.split('\r\n')
  assert.equal(lines.length,4)
  assert.ok(lines[0].startsWith('\ufeff周期,'))
  assert.equal(lines[0].split(',')[7],'平均耗时（秒）')
  assert.equal(trendCSV([{...row,avg_ms:1194.5}]).split('\r\n')[1].split(',')[7],'1.1945')
  assert.equal(lines[1],'本期,2026-05-04 08:00,5,3,1,1,75.0000,0,26,7,33,0.000000003,0.000000001,10.000000000,0.000000000,1,0,20,4')
  assert.match(lines[2],/^上期,2026-05-03 08:00,5,0,0,5,,,26/)
  assert.equal(lines[0].split(',').length,lines[2].split(',').length)
  assert.equal(trendCSV([row]).includes('上期'),false)
})
