import assert from 'node:assert/strict'
import test from 'node:test'
import { ElMessage } from 'element-plus'
import { api, attentionRefresh, clearSession, session, settings } from '../src/api.ts'
import { resetUnknown } from '../src/channelReset.ts'

function setup(t, respond) {
  session.value = { authenticated:true, setup:false, api_base:'' }
  settings.value = { version:'test' }
  t.after(clearSession)
  const messages = t.mock.method(ElMessage, 'error', () => {})
  t.mock.method(globalThis, 'fetch', respond)
  return messages
}

test('a proxy-provided empty 401 clears the current console session and its settings', async t => {
  setup(t, async () => new Response(null, {status:401}))
  await assert.rejects(api('/settings'), /登录/)
  assert.equal(session.value.authenticated, false)
  assert.equal(settings.value, undefined)
})

test('an incorrect current password leaves the active session intact', async t => {
  setup(t, async () => Response.json({error:'密码错误'}, {status:401}))
  await assert.rejects(api('/password', 'POST'), /密码错误/)
  assert.equal(session.value.authenticated, true)
})

test('late replies from a previous login cannot invalidate a new session or publish results', async t => {
  let complete
  const messages = setup(t, () => new Promise(resolve => {complete = resolve}))
  const before = attentionRefresh.value
  for (const response of [
    Response.json({error:'请先登录'}, {status:401}),
    Response.json({ok:true}),
  ]) {
    const pending = api('/channels/7/enabled', 'PUT', {enabled:true})
    clearSession()
    session.value = { authenticated:true, setup:false, api_base:'' }
    settings.value = { version:'new' }
    complete(response)
    await assert.rejects(pending, { name:'AbortError' })
    assert.equal(session.value.authenticated, true)
    assert.equal(settings.value.version, 'new')
  }
  assert.equal(messages.mock.callCount(), 0)
  assert.equal(attentionRefresh.value, before)
})

test('dropped and malformed write receipts warn against submitting twice', async t => {
  const replies = [
    () => { throw new TypeError('lost connection') },
    () => new Response('truncated'),
    () => new Response('Bad gateway', {status:502}),
    () => Response.json(null),
  ]
  setup(t, async () => replies.shift()())
  for (const path of ['/employees', '/keys/9/rotate', '/employees/import', '/employees/7/keys']) {
    await assert.rejects(api(path, 'POST'), /未确认.*勿重复/)
  }
  assert.equal(fetch.mock.callCount(), 4)
})

test('session duration saves require a confirmed integer from 1 to 720 hours', async t => {
  let receipt
  setup(t, async () => Response.json(receipt))
  const save = () => api('/settings/session','PUT',{session_hours:168})
  for (receipt of [{ok:true}, {session_hours:'168'}, {session_hours:0}, {session_hours:1.5}, {session_hours:721}]) {
    await assert.rejects(save(), /未确认/)
  }
  for (const hours of [1, 168, 720]) {
    receipt = {session_hours:hours}
    assert.deepEqual(await save(), receipt)
  }
})

test('a batch response needs an explicit success and a count of changed employees', async t => {
  let receipt
  setup(t, async () => Response.json(receipt))
  for (receipt of [{ok:true}, {updated:4}, {ok:true,updated:-1}, {ok:true,updated:2.1}]) {
    await assert.rejects(api('/employees/batch','POST'), /未确认.*勿重复/)
  }
  receipt={ok:true,updated:0}
  assert.deepEqual(await api('/employees/batch','POST'),receipt)
})

test('only complete one-time credentials reach the success dialogs', async t => {
  const row = {id:4, name:'demo', key:'sk-yw-'+'x'.repeat(43)}
  const account = {username:'demo', password:'test-only'}
  const results = [
    ['/employees', row, {id:4}],
    ['/keys/9/rotate', {key:row.key}, {key:'incomplete'}],
    ['/employees/4/keys', {key:row.key}, {ok:true}],
    ['/employees/import', {created:[row], skipped:[]}, {created:[{...row, key:null}], skipped:[]}],
    ['/leaders', account, {username:account.username}],
    ['/leaders/9/reset-password', account, {username:account.username, password:''}],
  ]
  let receipt
  setup(t, async () => Response.json(receipt))
  for (const [path, valid, invalid] of results) {
    receipt = valid
    assert.deepEqual(await api(path, 'POST'), valid)
    receipt = invalid
    await assert.rejects(api(path, 'POST'), /未确认.*勿重复/)
  }
})

test('cancelling a request suppresses errors and session changes', async t => {
  const messages = setup(t, async () => Response.json({error:'请先登录'}, {status:401}))
  const controller = new AbortController()
  const request = api('/operations', 'GET', undefined, controller.signal)
  controller.abort()
  await assert.rejects(request, {name:'AbortError'})
  assert.equal(messages.mock.callCount(), 0)
  assert.equal(session.value.authenticated, true)
})

test('write timeout identifies an uncertain result, while reset cards keep their own warning', async t => {
  setup(t, async (_, {signal}) => {
    const wait = new Promise((_, reject) => signal.addEventListener('abort', () => reject(signal.reason)))
    t.mock.timers.tick(60000)
    return wait
  })
  t.mock.timers.enable({apis:['setTimeout']})
  await assert.rejects(api('/employees/7/keys','POST'), /超时.*未确认.*勿重复/)
  await assert.rejects(api('/channels/5/use-reset','POST'), {message:resetUnknown})
})

test('read-only errors distinguish HTTP failures, invalid data and transport outages', async t => {
  const replies = [
    () => new Response('<html>Proxy error</html>', {status:503}),
    () => new Response('<html>not JSON</html>'),
    () => { throw new TypeError('offline') },
    () => Response.json({error:'记录已变更，请刷新后重试'}, {status:409}),
  ]
  setup(t, async () => replies.shift()())
  await assert.rejects(api('/channels'), /503/)
  await assert.rejects(api('/settings'), /数据/)
  await assert.rejects(api('/windows/ch-1/refresh','POST'), /无法连接/)
  await assert.rejects(api('/employees/3','PUT'), /记录已变更/)
})

test('inline polling suppresses repeated error messages but handles expired sessions', async t => {
  const replies = [new Response(null, {status:503}), new Response(null, {status:401})]
  const messages = setup(t, async () => replies.shift())
  const poll = () => api('/active-requests','GET',undefined,undefined,'inline')
  await assert.rejects(poll(), /503/)
  assert.equal(messages.mock.callCount(),0)
  await assert.rejects(poll(), /登录/)
  assert.equal(session.value.authenticated,false)
  assert.equal(messages.mock.callCount(),1)
})
