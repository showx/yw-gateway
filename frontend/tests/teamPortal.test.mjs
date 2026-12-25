import assert from 'node:assert/strict'
import test from 'node:test'
import { canViewLogs, loginHash, loginNotice, summarizeTeams } from '../src/teamPortal.ts'

test('only recognized return links display a notice at the shared sign-in page',()=>{
  assert.equal(loginNotice(loginHash.start),'')
  assert.match(loginNotice(loginHash.changed),/新密码/)
  assert.match(loginNotice(loginHash.expired),/已失效/)
  assert.equal(loginNotice('#dashboard?login=untrusted'),'')
})

test('only an authenticated leader with explicit permission can open per-request logs',()=>{
  const leader={authenticated:true,role:'leader',can_view_logs:true}
  assert.equal(canViewLogs(leader),true)
  for (const change of [{role:'admin'},{role:undefined},{role:'other'},{can_view_logs:false},
    {can_view_logs:undefined},{authenticated:false},{must_change:true}]) {
    assert.equal(canViewLogs({...leader,...change}),false)
  }
})

const teams=[{id:1,name:'A'},{id:2,name:'B'},{id:3,name:'C'}]
const idle={id:1,team_id:1,requests:0,success:0,failed:0,pending:0,input_tokens:0,output_tokens:0}
const one={...idle,id:2,requests:3,success:2,failed:1,input_tokens:7,output_tokens:5,cost:0.25}
const two={...idle,id:3,team_id:2,requests:2,success:1,pending:1,input_tokens:8,output_tokens:8,cost:0.125}

test('the group summary counts idle members and pending requests and ranks by total tokens',()=>{
  const {rows,total}=summarizeTeams(teams,[one,two,idle])
  assert.deepEqual(rows.map(t=>t.name),['B','A','C'])
  assert.deepEqual(total,{members:3,active:2,requests:5,success:3,failed:1,pending:1,input:15,output:13,cost:0.375})
  assert.deepEqual(rows[1],{id:1,name:'A',members:2,active:1,requests:3,success:2,failed:1,pending:0,input:7,output:5,cost:0.25})
  assert.equal(rows[2].members,0)
  assert.equal(rows[2].requests,0)
  assert.equal(rows[2].cost,0)
})

test('member view and totals follow the same group selection and exclude ungrouped rows',()=>{
  const data=[idle,one,two,{...two,id:4,team_id:0}]
  const {visible,total}=summarizeTeams([teams[0]],data)
  assert.deepEqual(visible,[idle,one])
  assert.equal(total.cost,one.cost)
  assert.equal(total.members,2)
  assert.equal(summarizeTeams(teams,data).total.members,3)
  const empty=summarizeTeams([],data)
  assert.deepEqual(empty.visible,[])
  assert.deepEqual(empty.rows,[])
  assert.equal(empty.total.requests,0)
})
