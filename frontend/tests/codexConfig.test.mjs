import assert from 'node:assert/strict'
import test from 'node:test'
import { employeeConnection } from '../src/employeeChannels.ts'
import { authorizationAccess, codexConfig, codexModel, codexTarget, usageAccess } from '../src/usageAccess.ts'

const base='http://gateway.example.org:27831/v1'
const https='https://gateway.example.org:27833/v1/usage/me'
const local='http://127.0.0.1:27831/v1'
const client={url:base,models:['team','gpt-6.2-sol']}
const key='sk-yw-'+'A'.repeat(43)

test('bundled LAN HTTPS keeps chat, usage, authorization and both image adapters on the main port',()=>{
  const origin='https://'+[10,0,0,1].join('.')+':27831'
  const url=origin+'/v1'
  const usage=url+'/usage/me'
  const tools={...client,url,toolModels:['team']}
  const access=usageAccess(url,usage,true)
  assert.equal(access.page,origin+'/usage/')
  assert.equal(access.insecure,false)
  assert.equal(access.bundle,true)
  assert.equal(access.config,null)
  assert.equal(access.certificateConfig,'usage_url = "'+usage+'"')
  assert.equal(authorizationAccess(url,usage).page,origin+'/authorize/')
  assert.equal(codexTarget(url,usage,true).bundle,true)
  for (const mode of ['remote','local']) {
    const config=codexConfig(tools,'team',usage,undefined,mode)
    const field=mode==='local'?'env.YW_GATEWAY_MCP_URL':'url'
    for (const line of ['base_url = "'+url+'"',access.certificateConfig,field+' = "'+url+'/mcp?model=team"']) {
      assert.ok(config.split('\n').includes(line))
    }
  }
  assert.equal(usageAccess(url,usage,false).config,access.certificateConfig)
  for(const stale of [undefined,usage.replace('27831','27833'),usage+'?secret=hidden']) {
    assert.equal(usageAccess(url,stale,true).bundle,false)
  }
  const external='https://gateway.example.org:27831/v1'
  assert.equal(usageAccess(external,external+'/usage/me',true).bundle,false)
})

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
  assert.doesNotMatch(preview,/supports_standalone_web_search|mcp_servers|http_headers/)
  const config=codexConfig(client,'team',https,key)
  assert.deepEqual(config.split('\n').filter(line=>line.includes(key)),['experimental_bearer_token = "'+key+'"'])
  for(const invalid of ['','sk-proj-'+'A'.repeat(43),'sk-yw-short',key+'"\nextra=true']) {
    assert.equal(codexConfig(client,'team',https,invalid),null)
  }
})

test('only the selected ChatGPT alias enables web search and the authenticated image tool',()=>{
  const alias='设计/blue+red&model=bad?#"'
  const tools={...client,url:base+'?private#fragment',models:['api',alias],toolModels:[alias]}
  const preview=codexConfig(tools,alias,https)
  assert.match(preview,/^supports_standalone_web_search = true$/m)
  assert.match(preview,/^\[mcp_servers\.yw_gateway\]$/m)
  assert.match(preview,/^tool_timeout_sec = 300$/m)
  assert.match(preview,/^tools\.imagegen\.approval_mode = "approve"$/m)
  assert.doesNotMatch(preview,/^enabled_tools|^approval_policy|default_tools_approval_mode/m)
  assert.match(preview,/^# http_headers = \{ Authorization = "Bearer /m)
  assert.doesNotMatch(preview,/^http_headers|^experimental_bearer_token|sk-yw-|private|fragment/m)
  const config=codexConfig(tools,alias,https,key)
  const url=new URL(JSON.parse(config.match(/^url = (.+)$/m)[1]))
  assert.equal(url.origin+url.pathname,base+'/mcp')
  assert.deepEqual([...url.searchParams],[['model',alias]])
  assert.equal(url.hash,'')
  assert.deepEqual(config.split('\n').filter(line=>line.includes(key)),[
    'experimental_bearer_token = "'+key+'"',
    'http_headers = { Authorization = "Bearer '+key+'" }',
  ])
  assert.doesNotMatch(codexConfig(tools,'api',https,key),/mcp_servers|supports_standalone_web_search/)
  assert.equal(codexConfig({...tools,models:[key],toolModels:[key]},key,https,key),null)
})

test('tool availability follows direct route priority, team inheritance, and legacy local scope',()=>{
  const channels=[
    {id:1,protocol:'openai',enabled:true,auth_type:'api_key',priority:2},
    {id:2,protocol:'openai',enabled:true,auth_type:'chatgpt',priority:3},
    {id:3,protocol:'openai',enabled:true,auth_type:'chatgpt',priority:2},
  ]
  const models=channels.map(ch=>({channel_id:ch.id,name:'shared',enabled:true})).reverse()
  const enabled=(ids,lan=base)=>{
    const current=employeeConnection({channel_ids:ids,models:[],team_channel_ids:[2]},channels,models,local,lan).codex
    return codexConfig(current,'shared',https).includes('[mcp_servers.yw_gateway]')
  }
  assert.equal(enabled([]),true)
  assert.equal(enabled([1]),false)
  assert.equal(enabled([1,2]),true)
  assert.equal(enabled([1,3]),false)
  assert.equal(enabled(null),false)
  assert.equal(enabled(null,''),true)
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
