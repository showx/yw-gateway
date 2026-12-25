import assert from 'node:assert/strict'
import test from 'node:test'
import { authorizationAccess, codexTarget, lanChatAddresses, usageAccess } from '../src/usageAccess.ts'

const web = 'http://gateway.example.org:27831/v1'
const secureWeb = 'https://gateway.example.org/v1'
const https = 'https://gateway.example.org:27833/v1/usage/me'

function withCredentials(value) {
  const url=new URL(value)
  url.username='test-user'
  url.password='test-only'
  return url.href
}

test('LAN web and Codex endpoints can use separate protocols and ports',()=>{
  const links=usageAccess(web+'/',https)
  assert.equal(links.page,'http://gateway.example.org:27831/usage/')
  assert.equal(links.insecure,true)
  assert.equal(links.config,'usage_url = "'+https+'"')
  assert.equal(links.configLocal,false)
})

test('dual protocol settings show both chat URLs and keep the selected protocol without downgrading authorization',()=>{
  const ip=[10,0,0,1].join('.')
  const http='http://'+ip+':27831'
  const secure='https://'+ip+':27831'
  const dedicated='https://'+ip+':27833'
  const expected={http:http+'/v1',https:secure+'/v1'}
  const settings={lan_enabled:true,lan_http_compat:true,lan_base:expected.https}
  for (const [chat,auth] of [[http,dedicated],[http,secure],[secure,secure]]) {
    const lan_base=chat+'/v1', usage=auth+'/v1/usage/me'
    assert.deepEqual(lanChatAddresses({...settings,lan_base}),expected)
    const target=codexTarget(lan_base,usage,true)
    assert.equal(target.base,lan_base)
    assert.equal(target.page,chat+'/usage/')
    assert.equal(target.usage,usage)
    assert.equal(target.bundle,true)
    assert.equal(authorizationAccess(lan_base,usage).page,auth+'/authorize/')
  }
  for (const change of [{lan_enabled:false},{lan_http_compat:false},{lan_http_compat:undefined},
    {lan_base:'http://127.0.0.1:27831/v1'},{lan_base:expected.https+'?key=hidden'},
    {lan_base:withCredentials(expected.http)},{lan_base:'malformed'}]) {
    assert.equal(lanChatAddresses({...settings,...change}),null)
  }
})

test('the bundled HTTPS setup leaves the web link intact and suppresses standalone configuration',()=>{
  const links = usageAccess(web,https,true)
  assert.equal(links.page,'http://gateway.example.org:27831/usage/')
  assert.equal(links.bundle,true)
  assert.equal(links.config,null)
})

test('missing or unsupported Codex settings never generate a configuration line',()=>{
  for (const value of [undefined,'',web+'/usage/me','http://localhost.example.org/v1/usage/me',
    'http://127.0.0.1.example.org/v1/usage/me','file:///v1/usage/me','https://gateway.example.org/v1/other']) {
    const links=usageAccess(web,value)
    assert.equal(links.config,null)
    assert.equal(links.page,'http://gateway.example.org:27831/usage/')
  }
})

test('local HTTP is allowed only on a loopback origin',()=>{
  for (const host of ['localhost','127.0.0.1','[::1]']) {
    const base='http://'+host+':27831/v1'
    const links=usageAccess(base,base+'/usage/me')
    assert.equal(links.local,true)
    assert.equal(links.insecure,false)
    assert.equal(links.configLocal,true)
    assert.equal(links.config,'usage_url = "'+base+'/usage/me"')
  }
})

test('no credential, query or fragment is shared',()=>{
  const links=usageAccess(web+'?secret=hidden#hidden',https+'?token=hidden#hidden')
  assert.doesNotMatch(JSON.stringify(links),/hidden|secret|token/)
  assert.equal(usageAccess(withCredentials(secureWeb),https),null)
  assert.equal(usageAccess(web,withCredentials(https)).config,null)
  assert.equal(usageAccess('garbage',https),null)
})

test('employee authorization prefers LAN HTTPS, then same-host usage TLS, and only then loopback',()=>{
  const local='http://127.0.0.1:27831/v1'
  const localLink={page:'http://127.0.0.1:27831/authorize/',local:true}
  assert.deepEqual(authorizationAccess(secureWeb+'/',https,local),
    {page:'https://gateway.example.org/authorize/',local:false})
  assert.deepEqual(authorizationAccess(web,https+'?key=hidden#hidden',local),
    {page:'https://gateway.example.org:27833/authorize/',local:false})
  assert.deepEqual(authorizationAccess(local,undefined),localLink)
  for (const url of [undefined,web+'/usage/me','https://other.example.org/v1/usage/me',withCredentials(https)]) {
    assert.deepEqual(authorizationAccess(web,url,local),localLink)
    assert.equal(authorizationAccess(web,url),null)
  }
  assert.equal(authorizationAccess(web,undefined,'http://localhost.example.org/v1'),null)
  assert.equal(authorizationAccess(withCredentials(secureWeb),https),null)
})
