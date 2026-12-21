import assert from 'node:assert/strict'
import test from 'node:test'
import { employeeConnection } from '../src/employeeChannels.ts'
import { codexConfig, codexModel, usageAccess } from '../src/usageAccess.ts'

const base='http://gateway.example.org:27831/v1'
const https='https://gateway.example.org:27833/v1/usage/me'
const local='http://127.0.0.1:27831/v1'
const client={url:base,models:['team','gpt-6.2-sol']}
const key='sk-yw-'+'A'.repeat(43)

function withCredentials(value) {
  const url=new URL(value)
  url.username='test-user'
  url.password='test-only'
  return url.href
}

test('the default is an authorized alias and a previous choice cannot leak across employees',()=>{
  const channels=[
    {id:1,protocol:'openai',enabled:true,auth_type:'api_key'},
    {id:2,protocol:'anthropic',enabled:true,auth_type:'api_key'},
    {id:3,protocol:'openai',enabled:true,auth_type:'chatgpt'},
  ]
  const models=[{channel_id:1,enabled:true,name:'team'},{channel_id:2,enabled:true,name:'messages'},
    {channel_id:3,enabled:true,name:'chat'},{channel_id:1,enabled:false,name:'disabled'}]
  const connect=(ids,allow=[])=>employeeConnection({channel_ids:ids,models:allow},channels,models,local,base).codex
  assert.equal(connect([]),null)
  assert.equal(connect([2]),null)
  assert.equal(codexModel(client),'gpt-6.2-sol')
  assert.equal(codexModel(client,'team'),'team')
  assert.equal(codexModel(connect([1,2]),'chat'),'team')
  assert.equal(codexConfig(connect([1,2]),'messages',https),null)
  assert.equal(codexConfig(connect([1,2]),'disabled',https),null)
  assert.equal(codexConfig(null,'team',https),null)
  const personal=codexConfig(connect(null,['chat']),'chat',https)
  assert.ok(personal.includes('usage_url = "'+local+'/usage/me"'))
  assert.ok(!personal.includes('gateway.example.org'))
})

test('custom config distinguishes key-free preview from explicit employee key export',()=>{
  const preview=codexConfig(client,'team',https)
  assert.match(preview,/^model_provider = "custom"\nmodel = "team"\n\n\[model_providers\.custom\]\n/)
  for(const line of ['name = "YW Gateway"','base_url = "'+base+'"','wire_api = "responses"',
    'requires_openai_auth = false','supports_websockets = false','usage_url = "'+https+'"']) {
    assert.ok(preview.split('\n').includes(line))
  }
  assert.doesNotMatch(preview,/^experimental_bearer_token|sk-yw-|OPENAI_API_KEY|env_key/m)
  const config=codexConfig(client,'team',https,key)
  assert.deepEqual(config.split('\n').filter(line=>line.includes(key)),['experimental_bearer_token = "'+key+'"'])
  for(const invalid of ['','sk-proj-'+'A'.repeat(43),'sk-yw-short',key+'"\nextra=true']) {
    assert.equal(codexConfig(client,'team',https,invalid),null)
  }
})

test('TOML escapes quotes and backslashes and rejects control characters',()=>{
  const name='a"\\b'
  const config=codexConfig({...client,models:[name]},name,https)
  assert.equal(config.split('\n')[1], 'model = "a\\"\\\\b"')
  for(const invalid of ['','a\nextra=true','a\x7fb']) {
    assert.equal(codexConfig({...client,models:[invalid]},invalid,https),null)
  }
})

test('usage never directs a bearer to a different host or plain HTTP LAN',()=>{
  for (const url of [undefined,base+'/usage/me','https://other.example.org/v1/usage/me',
    withCredentials(https),https+'/other']) {
    assert.doesNotMatch(codexConfig(client,'team',url,key),/usage_url/)
    assert.equal(usageAccess(base,url,true).certificateConfig,null)
  }
  assert.equal(codexConfig({...client,url:withCredentials(base)},'team',https,key),null)
  const config=codexConfig({...client,url:base+'?private#data'},'team',https+'?secret=1#secret',key)
  assert.doesNotMatch(config,/private|secret|data/)
  assert.ok(config.includes('usage_url = "'+https+'"'))
  const access=usageAccess(base,https,true)
  assert.equal(access.config,null)
  assert.equal(access.certificateConfig,'usage_url = "'+https+'"')
  for(const url of [local,'https://other.example.org/v1']) {
    assert.ok(codexConfig({...client,url},'team',https).includes('usage_url = "'+url+'/usage/me"'))
    assert.equal(usageAccess(url,https,true).bundle,false)
  }
})
