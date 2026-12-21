import assert from 'node:assert/strict'
import test from 'node:test'
import { authorizationAccess, usageAccess } from '../src/usageAccess.ts'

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
