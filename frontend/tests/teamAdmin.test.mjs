import assert from 'node:assert/strict'
import test from 'node:test'
import { leadersByTeam, memberChoices, rolePermissions, toggleMembers, validUsername } from '../src/teamAdmin.ts'

test('team usernames follow the server character and length limits',()=>{
  for (const username of ['abc','team.lead-1_2','a'.repeat(48)]) assert.equal(validUsername(username),true)
  for (const username of ['admin','ab','a'.repeat(49),'0abc','.abc','ABC','a b','aaa@b']) assert.equal(validUsername(username),false)
})

test('switching roles clears stale grants and enforces read-only administrator permissions',()=>{
  const assigned={role:'leader',team_ids:[1,2],can_view_cost:false,can_view_logs:true}
  const admin={role:'admin',team_ids:[],can_view_cost:true,can_view_logs:false}
  assert.deepEqual(rolePermissions('admin'),admin)
  assert.deepEqual(rolePermissions('admin',assigned),admin)
  assert.deepEqual(rolePermissions('admin',{...assigned,role:'admin'}),admin)
  assert.deepEqual(rolePermissions('leader',admin),
    {role:'leader',team_ids:[],can_view_cost:false,can_view_logs:false})
  assert.deepEqual(assigned.team_ids,[1,2])
})

test('editing a legacy leader keeps scoped rights and uses an independent team list',()=>{
  const legacy={team_ids:[3],can_view_cost:true,can_view_logs:true}
  const draft=rolePermissions('leader',legacy)
  assert.deepEqual(draft,{role:'leader',...legacy})
  draft.team_ids.push(4)
  assert.deepEqual(legacy.team_ids,[3])
})

test('administrators never count as assigned group leaders or block deletion of an empty group',()=>{
  const admin={role:'admin',team_ids:[1,2],enabled:true}
  const leader={role:'leader',team_ids:[1],enabled:false}
  const old={team_ids:[1,3],enabled:true}
  const owners=leadersByTeam([admin,leader,old])
  assert.deepEqual(owners.get(1),[leader,old])
  assert.equal(owners.has(2),false)
  assert.deepEqual(owners.get(3),[old])
})

const people = [
  {id:1,team_id:2}, {id:2,team_id:0}, {id:3,team_id:1}, {id:4,team_id:0},
]
test('new groups cannot take existing members and editing keeps current members first',()=>{
  const creation = memberChoices(people,0)
  assert.deepEqual(creation.filter(m=>!m.locked).map(m=>m.id),[2,4])
  assert.equal(creation.some(m=>m.assigned),false)
  const editing = memberChoices(people,1)
  assert.deepEqual(editing.map(m=>m.id),[3,2,4,1])
  assert.equal(editing[0].assigned,true)
  assert.equal(editing[3].locked,true)
})

test('batch selection applies only to visible unlocked employees',()=>{
  const original = new Set([3])
  const visible = memberChoices(people,1).filter(m=>m.id===1 || m.id===2)
  const added = toggleMembers(original,visible,true)
  assert.deepEqual(added,new Set([2,3]))
  assert.deepEqual(original,new Set([3]))
  assert.deepEqual(toggleMembers(added,visible,false),original)
})
