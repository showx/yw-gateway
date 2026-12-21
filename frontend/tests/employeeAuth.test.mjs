import test from 'node:test'
import assert from 'node:assert/strict'
import { deviceAuth, employeeAuth, modelAccess, secureOrigin } from '../src/employeeAuth.ts'

const key='sk-yw-'+'X'.repeat(43)
const id='attempt-1'
const revision='first-check'
const account={employee:'测试',revision,bound:false,models:[]}
const linked={...account,bound:true,assigned:true,enabled:true,email:'t***@example.test',plan:'plus',models:['model-a']}
const pending={id,status:'waiting',expires_at:'2026-12-21T01:05:30Z'}
const device={...pending,auth_url:'https://auth.openai.com/codex/device',user_code:'TEST-123'}
const authorized={...pending,status:'authorized',email:'test@example.test',plan:'plus'}
const origin={protocol:'https:',hostname:'gateway.example.org'}

function mock(t,handler) {
  const prior=Object.getOwnPropertyDescriptor(globalThis,'location')
  Object.defineProperty(globalThis,'location',{value:{...origin},configurable:true})
  t.after(()=>{
    if (prior) Object.defineProperty(globalThis,'location',prior)
    else delete globalThis.location
  })
  return t.mock.method(globalThis,'fetch',handler)
}

test('binding management requires a gateway key and both flows require HTTPS except on loopback',async t=>{
  for (const hostname of ['localhost','127.0.0.1','[::1]']) assert.ok(secureOrigin({hostname,protocol:'http:'}))
  const fetch=mock(t,()=>Response.json(account))
  await assert.rejects(employeeAuth('wrong-value').account(),{status:401})
  await assert.rejects(employeeAuth(null).account(),{status:401})
  await assert.rejects(employeeAuth(key).status('../admin'),/标识/)
  globalThis.location.protocol='http:'
  await assert.rejects(employeeAuth(key).account(),{status:403})
  await assert.rejects(deviceAuth().start(),{status:403})
  assert.equal(fetch.mock.callCount(),0)
})

test('default authorization uses no employee credential and keeps the attempt ID in POST bodies',async t=>{
  const next=[
    ['start',{},device],
    ['status',{id},authorized],
    ['confirm',{id},{ok:true}],
    ['cancel',{id},{ok:true}],
  ]
  const signal=new AbortController().signal
  const expected=next.slice()
  const requests=mock(t,()=>Response.json({...next.shift()[2],secret:'never-render'}))
  const api=deviceAuth(signal)
  const login=await api.start()
  assert.equal(login.user_code,device.user_code)
  assert.equal(login.secret,undefined)
  const status=await api.status(login.id)
  assert.equal(status.email,authorized.email)
  assert.equal(status.plan,authorized.plan)
  assert.equal(status.secret,undefined)
  assert.equal(await api.confirm(login.id),undefined)
  await api.cancel(login.id,true)
  assert.equal(requests.mock.callCount(),expected.length)
  requests.mock.calls.forEach(({arguments:[url,options]},i)=>{
    const [path,body]=expected[i]
    assert.equal(url,'/authorize/api/device/'+path)
    assert.equal(options.method,'POST')
    assert.deepEqual(options.headers,{Accept:'application/json','Content-Type':'application/json'})
    assert.equal(options.body,JSON.stringify(body))
    assert.equal(options.mode,'same-origin')
    assert.equal(options.credentials,'omit')
    assert.equal(options.cache,'no-store')
    assert.equal(options.referrerPolicy,'no-referrer')
    assert.equal(options.redirect,'error')
    assert.equal(options.signal,signal)
    assert.equal(options.keepalive,path==='cancel')
  })
})

test('default authorization rejects mismatched attempts, unsafe links and unconfirmed saves',async t=>{
  let value,status=200
  const requests=mock(t,()=>Response.json(value,{status}))
  const api=deviceAuth()
  for (const action of ['status','confirm','cancel']) await assert.rejects(api[action]('../admin'),/标识/)
  assert.equal(requests.mock.callCount(),0)
  value={...device,auth_url:'https://chatgpt.com.example.test/codex/device'}
  await assert.rejects(api.start(),/核实/)
  value={...authorized,id:'different'}
  await assert.rejects(api.status(id),/核实/)
  value={id,status:'expired'}
  assert.equal((await api.status(id)).status,'expired')
  value={ok:false,error:id}
  await assert.rejects(api.confirm(id),/核实/)
  for (status of [401,403,409,429,502]) {
    await assert.rejects(api.confirm(id),e=>e.status===status && !e.message.includes(id) && !e.message.includes('Key'))
  }
})

test('employee binding flow uses same-origin endpoints, no cookies and no key in URL or payload',async t=>{
  const next=[
    ['account',undefined,account],
    ['start',{revision},device],
    ['status/'+id,undefined,authorized],
    ['confirm',{id},linked],
    ['unbind',{revision},account],
    ['cancel',{id},{ok:true}],
  ]
  const signal=new AbortController().signal
  const requests=mock(t,()=>Response.json({...next.shift()[2],secret:'never-render'}))
  const expected=next.slice()
  const api=employeeAuth(key,signal)
  assert.equal((await api.account()).employee,account.employee)
  assert.equal((await api.start(revision)).auth_url,device.auth_url)
  assert.equal((await api.status(id)).email,authorized.email)
  const result=await api.confirm(id)
  assert.equal(result.secret,undefined)
  assert.deepEqual(result.models,linked.models)
  assert.equal((await api.unbind(revision)).bound,false)
  await api.cancel(id,true)
  assert.equal(requests.mock.callCount(),expected.length)
  requests.mock.calls.forEach(({arguments:[url,options]},i)=>{
    const [path,body]=expected[i]
    assert.equal(url,'/authorize/api/'+path)
    assert.equal(options.method,body?'POST':'GET')
    assert.equal(options.headers.Authorization,'Bearer '+key)
    assert.equal(options.headers['Content-Type'],body?'application/json':undefined)
    assert.equal(options.body,JSON.stringify(body))
    assert.equal(options.mode,'same-origin')
    assert.equal(options.credentials,'omit')
    assert.equal(options.cache,'no-store')
    assert.equal(options.referrerPolicy,'no-referrer')
    assert.equal(options.redirect,'error')
    assert.equal(options.signal,signal)
    assert.equal(options.keepalive,path==='cancel')
  })
})

test('only a start response can supply a device code and one of two exact official URLs',async t=>{
  let value
  mock(t,()=>Response.json(value))
  const api=employeeAuth(key)
  for (const auth_url of ['https://chatgpt.com/codex/device','https://auth.openai.com/codex/device']) {
    value={...device,auth_url}
    assert.equal((await api.start(revision)).auth_url,auth_url)
  }
  for (const auth_url of ['http://chatgpt.com/codex/device','https://chatgpt.com.example.test/codex/device',
    'https://auth.openai.com/codex/device?link=1','https://chatgpt.com/','https://chatgpt.com@other.example.test/codex/device']) {
    value={...device,auth_url}
    await assert.rejects(api.start(revision),/核实/)
  }
  value={...device,user_code:'not a valid code'}
  await assert.rejects(api.start(revision),/核实/)
  value={...device,email:'not-yet-confirmed',error:key}
  const progress=await api.status(id)
  assert.equal(progress.auth_url,undefined)
  assert.equal(progress.user_code,undefined)
  assert.equal(progress.email,undefined)
  assert.equal(progress.error,undefined)
  for (const invalid of [{id:'mismatch'},{email:''},{expires_at:'invalid'},{status:'success'}]) {
    value={...authorized,...invalid}
    await assert.rejects(api.status(id),/核实/)
  }
})

test('invalid data and server errors are never reflected into page messages',async t=>{
  let status=200
  mock(t,()=>Response.json({error:key},{status}))
  const api=employeeAuth(key)
  for (status of [200,401,403,409,429,502]) {
    await assert.rejects(api.account(),e=>!e.message.includes(key) && e.status===(status===200?0:status))
  }
})

test('model list is usable only for a valid, assigned and enabled personal channel',()=>{
  assert.equal(modelAccess(linked),'')
  for (const override of [{bound:false},{enabled:false},{assigned:false},{needs_reauth:true},{models:[]}]) {
    assert.ok(modelAccess({...linked,...override}))
  }
})
