import assert from 'node:assert/strict'
import { X509Certificate } from 'node:crypto'
import test from 'node:test'
import { rootCertificates } from 'node:tls'
import { browserCertificate, browserTrustSource, usageCertificateWarning } from '../src/browserTrust.ts'

test('independent listener warns on startup failure, legacy CN, expiration and rotation window only',()=>{
  const now=Date.parse('2026-01-01T00:00:00Z')
  const check=(days,legacy=false)=>usageCertificateWarning({
    usage_tls_required:true,usage_cert:{legacy,expires:new Date(now+days*86400000).toISOString()},
  },now)
  assert.equal(usageCertificateWarning({},now),'')
  assert.match(usageCertificateWarning({usage_tls_required:true,usage_cert:null},now),/未启动/)
  assert.match(usageCertificateWarning({usage_tls_required:true,usage_port_unavailable:true,
    usage_cert:{legacy:false,expires:'2027-01-01T00:00:00Z'}},now),/独立.*端口未启动/)
  assert.match(check(0),/失效/)
  assert.match(check(30),/30 天/)
  assert.match(check(31,true),/Windows/)
  assert.equal(check(31),'')
})

// Use a built-in public root as a format fixture. Never read deployment files.
const pem=rootCertificates[0]
const ip=[172,17,42,9].join('.')
const origin='https://'+ip+':27833'
const page=origin+'/authorize/'
const settings={
  lan_enabled:true, lan_base:'http://'+ip+':27831/v1',
  codex_usage_url:origin+'/v1/usage/me', codex_usage_bundle:true, codex_usage_ca:pem,
}

test('HTTP LAN offers a root only for the dedicated authorization port on the same private IP',()=>{
  assert.deepEqual(browserTrustSource(settings,page),{ip,pem})
  assert.equal(browserTrustSource(undefined,page),null)
  for (const change of [
    {lan_enabled:false}, {codex_usage_bundle:false}, {codex_usage_url:undefined},
    {lan_base:'https://'+ip+':27831/v1'}, {lan_base:'http://'+ip+':27833/v1'},
    {lan_base:'http://127.0.0.1:27831/v1'}, {lan_base:'bad-url'},
    {codex_usage_url:'https://other.example.test:27833/v1/usage/me'},
    {codex_usage_url:settings.codex_usage_url+'?query=hidden'},
    {codex_usage_url:settings.codex_usage_url.replace('https://','https://test@')},
  ]) assert.equal(browserTrustSource({...settings,...change},page),null)
  for (const other of ['127.0.0.1','203.0.113.7','gateway.example.test']) {
    assert.equal(browserTrustSource({...settings,lan_base:settings.lan_base.replace(ip,other),
      codex_usage_url:settings.codex_usage_url.replace(ip,other)},page.replace(ip,other)),null)
  }
  for (const wrong of [page.replace('27833','27832'), page.replace('https','http'), origin+'/usage/', page+'#hidden']) {
    assert.equal(browserTrustSource(settings,wrong),null)
  }
})

test('HTTP chat can use the same port for HTTPS authorization only in dual protocol mode',()=>{
  const primary='https://'+ip+':27831'
  const fallback={...settings,codex_usage_url:primary+'/v1/usage/me'}
  const authorize=primary+'/authorize/'
  assert.equal(browserTrustSource(fallback,authorize),null)
  const dual={...fallback,lan_http_compat:true}
  assert.deepEqual(browserTrustSource(dual,authorize),{ip,pem})
  assert.equal(browserTrustSource(dual,page),null)
  assert.equal(browserTrustSource(dual,authorize.replace('https:','http:')),null)
  const otherIP=[172,17,42,10].join('.')
  assert.equal(browserTrustSource({...dual,lan_base:dual.lan_base.replace(ip,otherIP)},authorize),null)
})

test('the shared HTTPS origin offers its root only for the exact bundled authorization endpoint',()=>{
  const primary='https://'+ip+':27831'
  const main={...settings,lan_base:primary+'/v1',codex_usage_url:primary+'/v1/usage/me'}
  const authorize=primary+'/authorize/'
  assert.deepEqual(browserTrustSource(main,authorize),{ip,pem})
  assert.equal(browserTrustSource(main,page),null)
  for (const change of [
    {lan_enabled:false},{codex_usage_bundle:false},{codex_usage_url:settings.codex_usage_url},
    {lan_base:main.lan_base+'?hidden'},{codex_usage_url:main.codex_usage_url+'#hidden'},
    {lan_base:main.lan_base.replace('https://','https://user@')},
  ]) assert.equal(browserTrustSource({...main,...change},authorize),null)
  for (const other of ['127.0.0.1','203.0.113.7','gateway.example.test']) {
    assert.equal(browserTrustSource({...main,lan_base:main.lan_base.replace(ip,other),
      codex_usage_url:main.codex_usage_url.replace(ip,other)},authorize.replace(ip,other)),null)
  }
})

test('download is DER and its SHA-256 matches the X.509 fingerprint independent of PEM line endings',async()=>{
  const cert=new X509Certificate(pem)
  for (const value of [pem,pem.trim().replace(/\r?\n/g,'\r\n')+'\r\n']) {
    const result=await browserCertificate(value)
    assert.deepEqual(Buffer.from(await result.file.arrayBuffer()),cert.raw)
    assert.equal(result.sha256,cert.fingerprint256.replaceAll(':',''))
  }
})

test('reject extra data, private material, malformed or truncated certificate blocks',async()=>{
  const key=pem.replaceAll('CERTIFICATE','PRIVATE KEY')
  const damaged=pem.replace(/\n[A-Za-z0-9+/=]+\n-----END/,'\n-----END')
  for (const data of [undefined,'',key,pem+key,pem+pem,'extra\n'+pem,pem+'extra',damaged,
    '-----BEGIN CERTIFICATE-----\nYWJj\n-----END CERTIFICATE-----\n']) {
    assert.equal(await browserCertificate(data),null)
  }
})
