import assert from 'node:assert/strict'
import test from 'node:test'
import { batchLimit, prepareBatch, quotaDraft } from '../src/employeeBatch.ts'

const a = {id:2, revision:'one', name:'同名', enabled:true, rpm:null, daily_quota:3, weekly_quota:8,
  quota:15, total_quota:120, daily_spent:2.5, weekly_spent:3, spent:5, total_spent:77, keys:[{name:'private'}]}
const b = {...a, id:4, revision:'two', enabled:false, quota:0, rpm:60}
const employees = [{id:a.id,revision:a.revision},{id:b.id,revision:b.revision}]
const adjust = (mode,amount,people=[a,b])=>prepareBatch(people,{quotas:{...quotaDraft(),quota:{mode,amount}}})

test('preview and request preserve blank periods, skip unlimited relative changes and send only ids and versions',()=>{
  const plan = adjust('add','12.50')
  assert.deepEqual(plan.body,{employees,quotas:{quota:{mode:'add',value:12.5}}})
  assert.equal(plan.updated,1)
  assert.equal(plan.rows[0].changes[0].after,'$27.50')
  assert.equal(plan.rows[1].changes[0].skipped,true)
  assert.equal(plan.rows[1].changed,false)
  assert.equal(a.quota,15)
  assert.equal(adjust('set','15').updated,1)
  assert.equal(adjust('subtract','1',[b]).updated,0)
})

test('a mixed edit counts each person once and flags new caps at or below prior spending',()=>{
  const quotas = quotaDraft()
  quotas.daily_quota = {mode:'subtract',amount:'.5'}
  quotas.weekly_quota.amount = '0'
  quotas.total_quota.amount = '70'
  const plan = prepareBatch([a,b],{quotas})
  assert.equal(plan.updated,2)
  assert.equal(plan.reached,2)
  assert.deepEqual(plan.unlimited,['本周'])
  assert.deepEqual(plan.rows[0].changes.map(c=>c.after),['$2.50','不限','$70.00'])
  assert.deepEqual(plan.body.quotas,{daily_quota:{mode:'subtract',value:0.5},weekly_quota:{mode:'set',value:0},total_quota:{mode:'set',value:70}})
})

test('bad drafts and unsafe reductions stop the entire preview, without converting blanks to zero',()=>{
  for (const raw of ['','   ','-4','NaN','1e2','1.0000000001','100000001','99999999.999999999','０']) {
    assert.equal(typeof adjust('set',raw),'string',raw)
  }
  assert.equal(typeof adjust('add','0'),'string')
  assert.equal(typeof adjust('subtract',''),'string')
  assert.match(adjust('subtract','4',[a,{...b,quota:4}]),/#4.*大于 0/)
  assert.match(adjust('add','0.000000001',[{...a,quota:100000000}]),/1 亿/)
  assert.match(adjust('add','0.000000001',[{...a,quota:90000000}]),/精确/)
  const plan = adjust('subtract','.000000002',[{...a,quota:0.000000003}])
  assert.equal(plan.rows[0].changes[0].after,'$0.000000001')
  assert.equal(adjust('set','100000000').updated,2)
})

test('status and RPM patches distinguish false, zero and inheritance',()=>{
  for (const enabled of [false,true]) {
    const plan = prepareBatch([a,b],{enabled})
    assert.deepEqual(plan.body,{employees,enabled})
    assert.equal(plan.updated,1)
  }
  for (const rpm of [0,60,null,100000]) {
    const plan = prepareBatch([a,b],{rpm:rpm===null?null:String(rpm)})
    assert.deepEqual(plan.body,{employees,rpm})
    assert.equal(plan.updated,rpm===60 || rpm===null ? 1 : 2)
  }
  for (const rpm of ['','2.5','-1','100001']) assert.equal(typeof prepareBatch([a],{rpm}),'string')
  assert.equal(typeof prepareBatch([a],{enabled:null}),'string')
})

test('selection requires distinct employees, current revisions and at most 200 rows',()=>{
  const rows = Array.from({length:batchLimit},(_,i)=>({...a,id:i+1}))
  assert.equal(prepareBatch(rows,{enabled:false}).updated,batchLimit)
  for (const list of [[],[a,a],[{...a,revision:''}],[...rows,{...a,id:batchLimit+1}]]) {
    assert.equal(typeof prepareBatch(list,{enabled:false}),'string')
  }
})
