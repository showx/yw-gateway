import { authorizationLink, callbackError } from './chatgpt.ts'

export type PersonalChannel = {
  employee:string
  revision:string
  bound:boolean
  email?:string
  plan?:string
  enabled?:boolean
  assigned?:boolean
  needs_reauth?:boolean
  models:string[]
}
type LoginProgress = {
  id:string
  status:'waiting'|'authorized'|'failed'|'expired'
  expires_at:string
  manual_callback?:boolean
  callback_submitted?:boolean
  reading_quota?:boolean
  email?:string
  plan?:string
}
export type BrowserLogin = LoginProgress & { method:'browser'; auth_url:string }

export function secureOrigin(origin:Pick<Location,'protocol'|'hostname'>) {
  return origin.protocol==='https:' ||
    origin.protocol==='http:' && ['localhost','127.0.0.1','[::1]'].includes(origin.hostname)
}

export class AuthorizationError extends Error {
  status:number
  constructor(message:string,status=0) {
    super(message)
    this.status=status
  }
}

function channel(data:PersonalChannel):PersonalChannel {
  const {employee,revision,bound,email,plan,enabled,assigned,needs_reauth,models}=data
  if (!employee || typeof employee!=='string' || typeof revision!=='string' || !revision ||
      typeof bound!=='boolean' || !Array.isArray(models) || !models.every(m=>typeof m==='string') ||
      [email,plan].some(s=>s!==undefined && typeof s!=='string') ||
      [enabled,assigned,needs_reauth].some(b=>b!==undefined && typeof b!=='boolean')) throw new Error()
  return {employee,revision,bound,email,plan,enabled,assigned,needs_reauth,models}
}

const validID=(id:string)=>typeof id==='string' && /^[A-Za-z0-9_-]{1,128}$/.test(id)
function progress(data:LoginProgress,expected:string):LoginProgress {
  const {id,status,expires_at,reading_quota,manual_callback,callback_submitted,email,plan}=data
  if (!validID(id) || id!==expected || !['waiting','authorized','failed','expired'].includes(status) ||
      status!=='expired' && status!=='failed' && !Number.isFinite(Date.parse(expires_at)) ||
      status==='authorized' && (typeof email!=='string' || !email.trim()) ||
      plan!==undefined && typeof plan!=='string' ||
      [manual_callback,callback_submitted,reading_quota].some(b=>b!==undefined && typeof b!=='boolean')) throw new Error()
  return {id,status,expires_at,reading_quota:reading_quota===true,
    ...(manual_callback!==undefined && {manual_callback}), ...(callback_submitted && {callback_submitted}),
    email:status==='authorized'?email:undefined,plan:status==='authorized'?plan:undefined}
}
function browser(data:BrowserLogin):BrowserLogin {
  const state=progress(data,data.id)
  const auth_url=authorizationLink(data.auth_url)
  if (state.status!=='waiting' || data.method!=='browser' || !auth_url) throw new Error()
  const {searchParams:q,hash}=new URL(auth_url)
  if (hash || q.get('response_type')!=='code' || !q.get('state') ||
      !['http://localhost:1455/auth/callback','http://127.0.0.1:1455/auth/callback'].includes(q.get('redirect_uri')??'') ||
      ['response_type','state','redirect_uri'].some(name=>q.getAll(name).length!==1)) throw new Error()
  return {...state,method:'browser',auth_url}
}

// Keep credentials, attempt IDs and raw response bodies out of page messages.
function authRequest(key:string|null,signal?:AbortSignal) {
  const base=key===null?'/authorize/api/device/':'/authorize/api/'
  async function request<T>(path:string,parse:(data:any)=>T,body?:object,keepalive=false) {
    if (!secureOrigin(location)) throw new AuthorizationError('请用管理员提供的 HTTPS 授权链接。',403)
    if (key!==null && !/^sk-yw-[A-Za-z0-9_-]{43}$/.test(key)) throw new AuthorizationError('请粘贴完整的员工 Key。',401)
    let response:Response
    try {
      response=await fetch(base+path,{
        method:body?'POST':'GET',body:body?JSON.stringify(body):undefined,
        headers:{Accept:'application/json',...(key!==null && {Authorization:'Bearer '+key}),...(body && {'Content-Type':'application/json'})},
        credentials:'omit',mode:'same-origin',cache:'no-store',redirect:'error',referrerPolicy:'no-referrer',
        signal,keepalive,
      })
    } catch {
      throw new AuthorizationError('无法连接网关，请检查网络后重试。')
    }
    const code=response.status
    if (path==='start' && code===409) throw new AuthorizationError(
      '已有授权进行中或网关的 1455 端口被占用，请稍后重试。'+(key===null?'':'若绑定有变化，请刷新账号状态。'),code)
    if (path==='callback' && code===400) throw new AuthorizationError('回调无效，请重新复制本次登录的完整回调地址。',code)
    if (path==='callback' && (code===409 || code===502)) throw new AuthorizationError('尚未确认回调，请先查看登录状态。如仍未完成，请核对回调地址。',code)
    if (key===null && (code===401 || code===409)) throw new AuthorizationError('本次授权未完成或已失效，请重新发起授权。',code)
    if (code===401) throw new AuthorizationError('员工 Key 无效、已过期或已停用，请重新验证。',code)
    if (code===403) throw new AuthorizationError('请使用管理员提供的地址直连网关，在内网中使用 HTTPS。',code)
    if (code===409) throw new AuthorizationError('绑定状态已变化或授权已失效，请刷新账号状态。',code)
    if (code===429) throw new AuthorizationError('授权请求过多，请稍后再试。',code)
    if (!response.ok) throw new AuthorizationError(path==='start'
      ? '未能打开授权页，请重试或联系管理员检查网关的 Codex 登录服务。'
      : '网关暂时无法处理请求，请稍后重试。',code)
    try { return parse(await response.json()) }
    catch { throw new AuthorizationError('无法核实网关返回的数据，请稍后重试。') }
  }
  async function callback(login:BrowserLogin,input:string) {
    if (!validID(login.id) || login.status!=='waiting' || !login.manual_callback ||
        login.callback_submitted || login.reading_quota) throw new AuthorizationError('当前授权无法提交回调，请查看登录状态。')
    const problem=callbackError(input,login.auth_url,'employee')
    if (problem) throw new AuthorizationError(problem,400)
    return request('callback',success,{id:login.id,callback:input.trim()})
  }
  return {request,callback}
}

function success(data:{ok:boolean}) {
  if (data.ok!==true) throw new Error()
}

// The attempt ID is the only credential for this flow. Send it only in the
// POST body, never in a URL or to the employee binding endpoints.
export function selfServiceAuth(signal?:AbortSignal) {
  const {request,callback}=authRequest(null,signal)
  async function attempt<T>(path:string,id:string,parse:(data:any)=>T,keepalive=false) {
    if (!validID(id)) throw new AuthorizationError('授权标识无效，请重新开始。')
    return request(path,parse,{id},keepalive)
  }
  return {
    start:()=>request('start',browser,{}),
    callback,
    status:(id:string)=>attempt('status',id,data=>progress(data,id)),
    confirm:(id:string)=>attempt('confirm',id,success),
    cancel:(id:string,keepalive=false)=>attempt('cancel',id,success,keepalive),
  }
}

export function employeeAuth(key:string,signal?:AbortSignal) {
  const {request,callback}=authRequest(key??'',signal)
  return {
    account:()=>request('account',channel),
    start:(revision:string)=>request('start',browser,{revision}),
    callback,
    status:async(id:string)=>{
      if (!validID(id)) throw new AuthorizationError('授权标识无效，请重新开始。')
      return request('status/'+id,data=>progress(data,id))
    },
    confirm:(id:string)=>request('confirm',channel,{id}),
    unbind:(revision:string)=>request('unbind',channel,{revision}),
    cancel:(id:string,keepalive=false)=>request('cancel',success,{id},keepalive),
  }
}

export function modelAccess(account:PersonalChannel) {
  if (!account.bound) return account.assigned || account.models.length
    ? '重新绑定后，请联系管理员启用你的个人渠道。'
    : '首次绑定会创建个人专属渠道。绑定后，请联系管理员添加模型。'
  if (account.needs_reauth) return '账号登录已失效，请重新授权。'
  if (!account.enabled) return '渠道已停用，请联系管理员启用。'
  if (!account.assigned) return '请联系管理员将这个专属渠道分配给你。'
  if (!account.models.length) return '暂无可用模型，请联系管理员为这个渠道添加并启用模型。'
  return ''
}
