import assert from 'node:assert/strict'
import test from 'node:test'
import { assignableChannel, editorAccessFor, employeeConnection, employeePayload, employeeUnbound } from '../src/employeeChannels.ts'

const employee = {name:' Demo ',team_id:7,enabled:true,models:['chat'],channel_ids:null,
  quota:1,daily_quota:0,weekly_quota:0,total_quota:0}
const channels = [
  {id:1,enabled:true,auth_type:'chatgpt',protocol:'openai',name:'private-account',email:'private@example.org'},
  {id:2,enabled:true,auth_type:'api_key',protocol:'openai',name:'private-route',base_url:'https://private.example.org'},
  {id:3,enabled:true,auth_type:'api_key',protocol:'anthropic'},
  {id:4,enabled:false,auth_type:'chatgpt',protocol:'openai'},
]
const models = [
  {channel_id:1,enabled:true,name:'chat',upstream_model:'private-model'},
  {channel_id:1,enabled:true,name:'shared'},
  {channel_id:1,enabled:false,name:'disabled'},
  {channel_id:2,enabled:true,name:'shared'},
  {channel_id:2,enabled:true,name:'team'},
  {channel_id:3,enabled:true,name:'messages'},
  {channel_id:4,enabled:true,name:'off'},
]
const local = 'http://localhost:27831/v1'
const lan = 'https://gateway.example.org/v1'
const connection = (ids, names=[], base=lan) =>
  employeeConnection({channel_ids:ids,models:names},channels,models,local,base)

test('saving a legacy employee omits channel_ids and preserves the model list',()=>{
  const payload = employeePayload(employee)
  assert.equal('channel_ids' in payload,false)
  assert.deepEqual(payload.models,['chat'])
  assert.equal(payload.name,'Demo')
  assert.equal(payload.team_id,7)
  assert.equal('expected_team_id' in payload,false)
})

test('employee RPM overrides keep the distinction between inheritance, unlimited and a custom limit',()=>{
  for (const rpm of [null,0,1,100000]) {
    assert.equal(employeePayload({...employee,rpm},employee.team_id).rpm,rpm)
  }
})

test('employee edits always compare the initial team, including ungrouped and unchanged membership',()=>{
  for (const [before,after] of [[0,7],[7,7],[7,9],[7,0]]) {
    const payload = employeePayload({...employee,team_id:after},before)
    assert.equal(payload.team_id,after)
    assert.equal(payload.expected_team_id,before)
  }
})

test('the preview and new key use only the selected team, never the previous group of an employee',()=>{
  const first = {id:7,channel_ids:[1],models:['chat']}
  const next = {id:9,channel_ids:[1],models:['shared']}
  const preview = (team_id,group)=>employeeConnection(editorAccessFor({
    ...employee,channel_ids:[],team_id,team_channel_ids:[1],team_models:['chat'],
  },group),channels,models,local,lan).codex
  assert.deepEqual(preview(7,first).models,['chat'])
  assert.deepEqual(preview(9,next).models,['shared'])
  assert.deepEqual(preview(9,{id:9,channel_ids:[1]}).models,['chat','shared'])
  assert.equal(preview(0),null)
  assert.equal(preview(9,first),null)
  assert.equal(preview(9,{id:9}),null)
})

test('saving a channel assignment always sends the list, even if empty, and clears legacy models',()=>{
  for (const ids of [[],[1],[1,2]]) {
    const payload = employeePayload({...employee,channel_ids:ids,team_channel_ids:[4],team_models:['chat']})
    assert.deepEqual(payload.channel_ids,ids)
    assert.deepEqual(payload.models,[])
    assert.equal('team_channel_ids' in payload,false)
    assert.equal('team_models' in payload,false)
  }
})

test('employees with no assigned ChatGPT inherit enabled group aliases on LAN, personal aliases first',()=>{
  const receipt = (ids,allow)=>employeeConnection({
    channel_ids:ids,models:[],team_channel_ids:[1,4],team_models:allow,
  },channels,models,local,lan)
  const group = receipt([],['chat','disabled','off'])
  assert.deepEqual(group.clients,[{name:'OpenAI 兼容',url:lan,models:['chat']}])
  assert.deepEqual(group.codex,{...group.clients[0],toolModels:['chat']})
  assert.equal(group.hasLocal,false)
  assert.deepEqual(receipt([],[]).codex.models,['chat','shared'])
  const mixed = receipt([2,3],['chat'])
  assert.deepEqual(mixed.clients,[
    {name:'OpenAI 兼容',url:lan,models:['shared','team','chat']},
    {name:'Anthropic',url:'https://gateway.example.org',models:['messages']},
  ])
  assert.deepEqual(receipt([2]).codex.models,['shared','team','chat'])
  assert.doesNotMatch(JSON.stringify(mixed),/private/)
})

test('a personal ChatGPT selection, missing channel or legacy grant excludes the group',()=>{
  const receipt = ids=>employeeConnection({
    channel_ids:ids,models:['team'],team_channel_ids:[1],team_models:['chat'],
  },channels,models,local,lan)
  assert.deepEqual(receipt([1]).codex.models,['chat','shared'])
  for (const ids of [[4],[99],[4,99]]) assert.equal(receipt(ids).codex,null)
  assert.deepEqual(receipt([2,4]).codex.models,['shared','team'])
  assert.deepEqual(receipt(null).codex.models,['team'])
  const disconnected={...channels[3],owner_employee_id:5,enabled:true,has_key:false}
  const personal=employeeConnection({id:5,channel_ids:[4],models:[],team_channel_ids:[1]},
    [channels[0],disconnected],models,local,lan)
  assert.deepEqual(personal.clients,[])
})

test('team access never exposes private, unbound, missing or API-key channels',()=>{
  for (const channel of [{...channels[0],owner_employee_id:5,has_key:true},{...channels[0],has_key:false}]) {
    const receipt=employeeConnection({id:5,channel_ids:[],models:[],team_channel_ids:[1,2,3,99]},
      [channel,...channels.slice(1)],models,local,lan)
    assert.deepEqual(receipt.clients,[])
  }
})

test('empty, missing and disabled channels never grant models',()=>{
  for (const ids of [[],[99],[4],[4,99]]) {
    assert.deepEqual(connection(ids,['chat']).clients,[])
  }
})

test('the receipt exposes only gateway addresses and enabled aliases from assigned channels',()=>{
  const single = connection([1],['stale'])
  assert.equal(single.lan,true)
  assert.equal(single.hasLocal,false)
  assert.deepEqual(single.clients,[{name:'OpenAI 兼容',url:lan,models:['chat','shared']}])
  const multiple = connection([1,2,3,4])
  assert.deepEqual(multiple.clients,[
    {name:'OpenAI 兼容',url:lan,models:['chat','shared','team']},
    {name:'Anthropic',url:'https://gateway.example.org',models:['messages']},
  ])
  assert.doesNotMatch(JSON.stringify(multiple),/private/)
  assert.equal(connection([1],[],'').clients[0].url,local)
})

test('legacy ChatGPT remains local, mixed legacy access omits ChatGPT-only names on LAN',()=>{
  const personal = connection(null,['chat'])
  assert.equal(personal.localOnly,true)
  assert.deepEqual(personal.clients,[{name:'OpenAI 兼容',url:local,models:['chat']}])
  const mixed = connection(null,['chat','shared'])
  assert.deepEqual(mixed.clients,[{name:'OpenAI 兼容',url:lan,models:['shared']}])
  assert.deepEqual(connection(null).clients[0].models,['shared','team'])
})

test('personal channels are selectable only for their owner, never a new employee',()=>{
  const personal={...channels[0],owner_employee_id:5,has_key:true}
  assert.equal(assignableChannel(channels[0]),true)
  assert.equal(assignableChannel(personal),false)
  assert.equal(assignableChannel(personal,0),false)
  assert.equal(assignableChannel(personal,4),false)
  assert.equal(assignableChannel(personal,5),true)
  assert.equal(employeeUnbound(personal),false)
  assert.equal(employeeUnbound({...personal,has_key:false}),true)
  assert.equal(employeeUnbound(channels[0]),false)
})

test('a receipt shows personal aliases only for an explicitly assigned, bound owner',()=>{
  const personal={...channels[0],owner_employee_id:5,has_key:true}
  const receipt=(id,ids,channel=personal)=>employeeConnection({id,channel_ids:ids,models:[]},[channel],models,local,lan)
  assert.deepEqual(receipt(5,[1]).clients[0].models,['chat','shared'])
  for(const args of [[5,null],[4,[1]],[5,[]],[undefined,[1]],[5,[1],{...personal,has_key:false}]]) {
    assert.deepEqual(receipt(...args).clients,[])
  }
})
