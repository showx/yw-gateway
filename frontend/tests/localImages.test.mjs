import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { mkdtemp, readFile, readdir, rm, writeFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { crc32 } from 'node:zlib'
import { codexConfig } from '../src/usageAccess.ts'

const model='设计/blue+red&model=other'
const key='sk-yw-'+'Z'.repeat(43)
const client={url:'https://gateway.example.org/v1',models:[model,'api'],toolModels:[model]}
const config=(url,secret)=>codexConfig({...client,url},model,undefined,secret,'local')
const args=toml=>JSON.parse(toml.match(/^args = (.+)$/m)[1])

test('local saving runs only for an opted-in tool alias and keeps parameters out of PowerShell',()=>{
  const preview=config(client.url)
  const full=config(client.url,key)
  assert.match(preview,/^command = "powershell.exe"$/m)
  assert.doesNotMatch(preview,/^env\.YW_GATEWAY_KEY|sk-yw-|^url = |http_headers/m)
  assert.deepEqual(args(full),args(preview))
  assert.deepEqual(args(full).slice(0,3),['-NoProfile','-NonInteractive','-Command'])
  assert.doesNotMatch(args(full)[3],/gateway\.example\.org|sk-yw-|blue\+red/)
  assert.doesNotMatch(codexConfig(client,'api',undefined,key,'local'),/mcp_servers|powershell/i)
  assert.doesNotMatch(codexConfig(client,model),/powershell/i)
})

const png=Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=','base64')
// Insert a valid ancillary chunk before IEND to exercise multi-megabyte responses.
function largePNG() {
  const chunk=Buffer.concat([Buffer.from('tEXtcomment\0'),Buffer.alloc(2<<20,65)])
  const size=Buffer.alloc(4), checksum=Buffer.alloc(4)
  size.writeUInt32BE(chunk.length-4)
  checksum.writeUInt32BE(crc32(chunk))
  return Buffer.concat([png.subarray(0,-12),size,chunk,checksum,png.subarray(-12)])
}

const params={name:'imagegen',arguments:{prompt:'改成蓝色',num_last_images_to_include:1},
  _meta:{'x-codex-turn-metadata':{thread_id:'thread-1',turn_id:'turn-1'}}}
const call=id=>({jsonrpc:'2.0',method:'tools/call',id,params})
const image=(bytes,mimeType='image/png')=>({content:[
  {type:'image',mimeType,data:bytes.toString('base64')},{type:'text',text:'图片已生成。'},
]})

async function run(t,requests,results,blocked=false) {
  const home=await mkdtemp(join(tmpdir(),'yw 图片测试 '))
  t.after(()=>rm(home,{recursive:true,force:true}))
  if (blocked) await writeFile(join(home,'Pictures'),'blocked')
  const seen=[]
  const server=createServer(async(req,res)=>{
    let body=''
    for await (const part of req.setEncoding('utf8')) body+=part
    seen.push([req.method,req.url,req.headers.authorization,body])
    const {id}=JSON.parse(body||'{}')
    if (id==='redirect' && req.url!=='/other') return res.writeHead(307,{Location:'/other'}).end()
    res.writeHead(200,{'Content-Type':'application/json; charset=utf-8'})
    res.end(JSON.stringify({jsonrpc:'2.0',id,result:results[id]}))
  })
  server.listen(0,'127.0.0.1')
  await once(server,'listening')
  t.after(()=>server.close())
  const toml=config('http://127.0.0.1:'+server.address().port+'/v1',key)
  const env={SystemRoot:process.env.SystemRoot,PATH:process.env.PATH,HOME:home,USERPROFILE:home,
    LOCALAPPDATA:home,APPDATA:home,TMP:home,TEMP:home}
  for (const [,name,value] of toml.matchAll(/^env\.(YW_GATEWAY_\w+) = (.+)$/gm)) env[name]=JSON.parse(value)
  const child=spawn('powershell.exe',args(toml),
    {cwd:home,windowsHide:true,env,timeout:20000})
  let output='',errors=''
  child.stdout.setEncoding('utf8').on('data',s=>{output+=s})
  child.stderr.setEncoding('utf8').on('data',s=>{errors+=s})
  child.stdin.end(requests.map(r=>JSON.stringify(r)+'\n').join(''))
  const [code]=await once(child,'close')
  assert.equal(code,0,errors)
  assert.equal(errors,'')
  assert.ok(!output.includes(key))
  const replies=output.trim().split(/\r?\n/).map(line=>JSON.parse(line))
  const acknowledged=requests.filter(r=>r.id!=null)
  assert.deepEqual(replies.map(r=>r.id),acknowledged.map(r=>r.id))
  assert.deepEqual(seen,acknowledged.map(r=>['POST','/v1/mcp?'+new URLSearchParams({model}),'Bearer '+key,JSON.stringify(r)]))
  return {dir:join(home,'Pictures','YW-Gateway'),replies}
}

const windows={skip:process.platform!=='win32'}
test('the actual stdio adapter saves exact originals and returns local Markdown without following redirects',windows,async t=>{
  const big=largePNG()
  const {dir,replies}=await run(t,[
    {jsonrpc:'2.0',id:0,method:'initialize',params:{protocolVersion:'2025-06-18'}},
    {jsonrpc:'2.0',method:'notifications/initialized'},
    ...[1,2,'redirect',3,4].map(call),
  ],{0:{instructions:'imagegen'},1:image(big),2:image(png),
    3:image(Buffer.from('<script>alert(1)</script>')),4:image(png,'image/../../run.exe')})
  const files=await readdir(dir)
  assert.equal(files.length,2)
  assert.match(replies[0].result.instructions,/Markdown/i)
  for (const [i,bytes] of [big,png].entries()) {
    const content=replies[i+1].result.content
    assert.ok(content.some(c=>c.type==='image' && c.data===bytes.toString('base64')))
    const path=content.map(c=>c.text).join('\n').match(/!\[.*?\]\(<(.+?\.png)>\)/)[1]
    assert.ok(files.some(f=>join(dir,f).replaceAll('\\','/')===path))
    assert.ok((await readFile(path)).equals(bytes))
  }
  assert.ok(replies[3].error)
  for (const reply of replies.slice(4)) assert.doesNotMatch(JSON.stringify(reply),/!\[/)
})

test('a blocked Pictures directory returns the image with a save warning, without retrying',windows,async t=>{
  const {replies:[reply]}=await run(t,[call(1)],{1:image(png)},true)
  assert.ok(reply.result.content.some(c=>c.type==='image' && c.data===png.toString('base64')))
  const text=reply.result.content.map(c=>c.text).join('\n')
  assert.match(text,/未能保存|保存失败/)
  assert.doesNotMatch(text,/!\[/)
})
