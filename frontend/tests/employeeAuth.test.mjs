import test from 'node:test'
import assert from 'node:assert/strict'
import { selfServiceAuth, employeeAuth, modelAccess, secureOrigin } from '../src/employeeAuth.ts'

const key='sk-yw-'+'X'.repeat(43)
const id='attempt-1'
const revision='first-check'
const account={employee:'测试',revision,bound:false,models:[]}
const linked={...account,bound:true,assigned:true,enabled:true,email:'t***@example.test',plan:'plus',models:['model-a']}
const pending={id,status:'waiting',method:'browser',manual_callback:true,expires_at:'2026-12-21T01:05:30Z'}
const redirect_uri='http://localhost:1455/auth/callback'
const state='current-attempt-state'
const params=new URLSearchParams({redirect_uri,response_type:'code',state,code_challenge:'a'.repeat(43),code_challenge_method:'S256'})
const browser={...pending,auth_url:'https://auth.openai.com/oauth/authorize?'+params}
const fields='code=temporary-test-code&state='+state
const callback=redirect_uri+'?'+fields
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
  await assert.rejects(selfServiceAuth().start(),{status:403})
  assert.equal(fetch.mock.callCount(),0)
})

test('default authorization uses no employee credential and keeps the attempt ID in POST bodies',async t=>{
  const next=[
    ['start',{},browser],
    ['callback',{id,callback},{ok:true}],
    ['status',{id},{...pending,callback_submitted:true,reading_quota:true}],
    ['status',{id},authorized],
    ['confirm',{id},{ok:true}],
    ['cancel',{id},{ok:true}],
  ]
  const signal=new AbortController().signal
  const expected=next.slice()
  const requests=mock(t,()=>Response.json({...next.shift()[2],secret:'never-render'}))
  const api=selfServiceAuth(signal)
  const login=await api.start()
  assert.equal(login.auth_url,browser.auth_url)
  assert.equal(login.method,'browser')
  assert.equal(login.manual_callback,true)
  assert.equal(login.secret,undefined)
  assert.equal(await api.callback(login,' '+callback+' '),undefined)
  const submitted=await api.status(login.id)
  assert.equal(submitted.callback_submitted,true)
  assert.equal(submitted.reading_quota,true)
  assert.equal(submitted.auth_url,undefined)
  assert.equal(submitted.email,undefined)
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
  const api=selfServiceAuth()
  for (const action of ['status','confirm','cancel']) await assert.rejects(api[action]('../admin'),/标识/)
  assert.equal(requests.mock.callCount(),0)
  value={...browser,auth_url:'https://chatgpt.com.example.test/oauth/authorize?'+params}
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
    ['start',{revision},browser],
    ['callback',{id,callback:fields},{ok:true}],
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
  const login=await api.start(revision)
  assert.equal(login.auth_url,browser.auth_url)
  assert.equal(await api.callback(login,fields),undefined)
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

test('only start supplies an official browser login URL with a local callback and state',async t=>{
  let value
  mock(t,()=>Response.json(value))
  const api=employeeAuth(key)
  for (const domain of ['chatgpt.com','auth.openai.com']) {
    const auth_url='https://'+domain+'/oauth/authorize?'+params
    value={...browser,auth_url}
    assert.equal((await api.start(revision)).auth_url,auth_url)
  }
  for (const auth_url of ['http://chatgpt.com/oauth/authorize?'+params,'https://chatgpt.com.example.test/oauth/authorize?'+params,
    'https://auth.openai.com/codex/device','https://chatgpt.com/','https://chatgpt.com@other.example.test/oauth/authorize?'+params,
    browser.auth_url+'&state=another',browser.auth_url.replace('localhost','other.invalid'),browser.auth_url.replace('state=', 'bad=')]) {
    value={...browser,auth_url}
    await assert.rejects(api.start(revision),/核实/)
  }
  value={...browser,method:'device'}
  await assert.rejects(api.start(revision),/核实/)
  value={...browser,email:'not-yet-confirmed',error:key,user_code:'ignored'}
  const progress=await api.status(id)
  assert.equal(progress.auth_url,undefined)
  assert.equal(progress.user_code,undefined)
  assert.equal(progress.email,undefined)
  assert.equal(progress.error,undefined)
  for (const invalid of [{id:'mismatch'},{email:''},{expires_at:'invalid'},{status:'success'},{callback_submitted:'false'},{manual_callback:1}]) {
    value={...authorized,...invalid}
    await assert.rejects(api.status(id),/核实/)
  }
})

test('employee callbacks require this attempt’s state, never a bare code, credential or arbitrary URL',async t=>{
  const requests=mock(t,()=>Response.json({ok:true}))
  for (const api of [selfServiceAuth(),employeeAuth(key)]) {
    for (const input of ['temporary-test-code','code=temporary-test-code',callback+'-other',fields+'&state='+state,
      'https://other.invalid/?'+fields,callback.replace('1455','8888'),callback.replace('temporary-test-code',key)]) {
      await assert.rejects(api.callback(browser,input),e=>e.status===400 && !e.message.includes(input) && !e.message.includes(key))
    }
    for (const invalid of [{id:'../admin'},{manual_callback:false},{callback_submitted:true},{reading_quota:true},{status:'authorized'}]) {
      await assert.rejects(api.callback({...browser,...invalid},callback),/无法提交/)
    }
  }
  assert.equal(requests.mock.callCount(),0)
})

test('startup conflicts and callback errors stay private and leave account confirmation to polling',async t=>{
  let status=409
  mock(t,()=>Response.json({error:callback},{status}))
  for (const api of [selfServiceAuth(),employeeAuth(key)]) {
    status=409
    await assert.rejects(api.start(revision),/1455/)
    for (status of [200,400,409,429,502]) {
      await assert.rejects(api.callback(browser,callback),e=>e.status===(status===200?0:status) && !e.message.includes(callback))
    }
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
