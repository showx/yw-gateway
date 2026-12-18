import assert from 'node:assert/strict'
import test from 'node:test'
import {authorizationLink,callbackError,loginAttempt,remainingTime} from '../src/chatgpt.ts'

const state='sample-state-for-current-attempt'
const code='test_code-~.1234'
const login='https://auth.openai.com/authorize?state='+state
const fields='code='+code+'&state='+state
const base='http://localhost:1455/auth/callback'

test('accept a Code, matching parameters or a full local callback in the current attempt',()=>{
  for(const input of [
    code, ' '+code+' ', fields, '?'+fields, base+'?'+fields,
    base.replace('localhost','127.0.0.1')+'?'+fields+'&scope=openid+email&iss=https%3A%2F%2Fauth.openai.com',
    'state='+state+'&code='+encodeURIComponent(code).replace('~','%7E')
  ]) assert.equal(callbackError(input,login),'')
})

test('reject incomplete, malformed or unrelated callback input without echoing it',()=>{
  for(const input of [
    '', 'tiny', code.repeat(130), 'code='+code, fields+'-other', 'state='+state, fields+'&state='+state,
    fields+'&code='+code, fields+'&access_token=secret', fields+'&scope=%XX', fields+'&scope=a;b',
    '??'+fields, base+'??'+fields, base+'?'+fields+'#fragment',
    'https://localhost:1455/auth/callback?'+fields, 'http://localhost:1455/success?'+fields,
    base.replace('/auth/', '@other.invalid/auth/')+'?'+fields, 'http://localhost:3000/auth/callback?'+fields,
    'http://other.invalid/?'+fields, login, 'sk-' + code, 'eyJ'+code, 'Cookie='+code,
    'refresh_token'+code, 'Bearer '+code, 'code=sk-'+code+'&state='+state
  ]) {
    const message=callbackError(input,login)
    assert.ok(message)
    assert.ok(!message.includes(code) && !message.includes(state))
  }
  assert.ok(callbackError(code,'https://auth.openai.com/authorize'))
  assert.ok(callbackError(fields, 'https://other.invalid/?state='+state))
})

test('accept only official origins and exact device verification pages',()=>{
  for (const domain of ['auth.openai.com','chatgpt.com']) {
    const url='https://'+domain+'/codex/device'
    assert.equal(authorizationLink(url,'device'),url)
    for(const suffix of ['/', '/other', '?next=elsewhere','#fragment']) assert.equal(authorizationLink(url+suffix,'device'),'')
  }
  for (const link of ['http://auth.openai.com', 'https://a@chatgpt.com', 'https://chatgpt.com:8088',
    'https://auth.openai.com.other.invalid', 'javascript:noop()', '/login', 'https://chatgpt.com/\npath']) {
    assert.equal(authorizationLink(link),'')
  }
  assert.equal(authorizationLink(login),login)
  assert.equal(authorizationLink(login,'device'),'')
})

test('store only random attempt IDs per channel and do not clear a newer attempt',()=>{
  const items = new Map()
  const original = Object.getOwnPropertyDescriptor(globalThis,'sessionStorage')
  try {
    Object.defineProperty(globalThis,'sessionStorage',{configurable:true,value:{
      getItem:key=>items.get(key),setItem:(key,value)=>items.set(key,value),removeItem:key=>items.delete(key)
    }})
    const fresh=loginAttempt(0), edit=loginAttempt(9)
    const old=fresh.create(), next=fresh.create(), other=edit.create()
    assert.notEqual(old,next)
    assert.equal(items.size,2)
    for (const value of items.values()) assert.match(value,/^[a-f0-9]{32}$/)
    fresh.forget(old)
    assert.equal(fresh.read(),next)
    fresh.forget(next)
    assert.equal(fresh.read(),'')
    assert.equal(edit.read(),other)
    Object.defineProperty(globalThis,'sessionStorage',{configurable:true,get(){throw new Error('blocked')}})
    assert.match(fresh.create(),/^[a-f0-9]{32}$/)
    assert.equal(fresh.read(),'')
    fresh.forget(old)
  } finally {
    if(original) Object.defineProperty(globalThis,'sessionStorage',original)
    else delete globalThis.sessionStorage
  }
})

test('count down until expiration',()=>{
  assert.equal(remainingTime(600000,0),'10:00')
  assert.equal(remainingTime(1234,1233),'00:01')
  assert.equal(remainingTime(1234,1235),'00:00')
  assert.equal(remainingTime(NaN,0),'00:00')
})
