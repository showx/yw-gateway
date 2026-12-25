export interface PortalTeam { id:number; name:string }
export interface TeamSession {
  authenticated:boolean
  role?:'leader'|'admin'
  username?:string
  name?:string
  must_change?:boolean
  can_view_cost?:boolean
  can_view_logs?:boolean
  teams?:PortalTeam[]
}

export function canViewLogs(session:TeamSession) {
  return session.authenticated && !session.must_change && session.role==='leader' && session.can_view_logs===true
}

export const periods = {day:'今日',week:'本周',month:'本月',total:'累计'}
export type Period = keyof typeof periods
export interface Member {
  id:number; name:string; enabled:boolean
  team_id:number; team_name:string; joined_at:string; last_used_at:string|null
  requests:number; success:number; failed:number; pending:number
  input_tokens:number; output_tokens:number; avg_ms:number; cost?:number
}
export interface TeamTraffic {period:Period;from:string;to:string;items:Member[]}

function emptyUsage() {
  return {members:0,active:0,requests:0,failed:0,success:0,pending:0,input:0,output:0,cost:0}
}
function addMember(usage:ReturnType<typeof emptyUsage>, member:Member) {
  usage.members++
  usage.active+=Number(member.requests>0)
  usage.requests+=member.requests
  usage.failed+=member.failed
  usage.success+=member.success
  usage.pending+=member.pending
  usage.input+=member.input_tokens
  usage.output+=member.output_tokens
  usage.cost+=member.cost ?? 0
}

// The session supplies the group list, including groups with no members.
// Summaries are independent of the member table's search and pagination.
export function summarizeTeams(teams:PortalTeam[], members:Member[]) {
  const total=emptyUsage()
  const visible:Member[]=[]
  const groups=new Map(teams.map(team=>[team.id,{...team,...emptyUsage()}]))
  for (const member of members) {
    const group=groups.get(member.team_id)
    if (!group) continue
    visible.push(member)
    addMember(group,member)
    addMember(total,member)
  }
  const rows=[...groups.values()].sort((a,b)=>(b.input+b.output)-(a.input+a.output) || a.id-b.id)
  return {total,rows,visible}
}

export interface TeamLogs {
  total:number
  items:{
    id:number; created_at:string; model:string; input_tokens:number; output_tokens:number
    status:number; duration_ms:number; cost?:number
  }[]
}

export class AccessError extends Error {}

// Only fixed status codes cross the page boundary, never credentials.
export const loginHash = {
  start: '#dashboard',
  changed: '#dashboard?login=changed',
  expired: '#dashboard?login=expired',
}
export function loginNotice(hash:string) {
  if (hash === loginHash.changed) return '密码已修改，请使用新密码登录。'
  if (hash === loginHash.expired) return '登录已失效，请重新登录。'
  return ''
}

// The team portal has its own session and must never load the admin client.
export async function teamApi<T>(path:string, body?:object): Promise<T> {
  const timeout = new AbortController()
  const timer = setTimeout(()=>timeout.abort(),20000)
  try {
    const res = await fetch('/team/api/'+path,{
      method:body?'POST':'GET', credentials:'same-origin', cache:'no-store', redirect:'error',
      signal:timeout.signal,
      ...(body && {headers:{'Content-Type':'application/json'},body:JSON.stringify(body)}),
    })
    const data = await res.json().catch(()=>null)
    if (!res.ok) {
      const message = typeof data?.error==='string' ? data.error : '请求失败，请重试'
      if (res.status===401 || res.status===403) throw new AccessError(message)
      throw new Error(message)
    }
    if (data===null && res.status!==204) throw new Error('无法读取数据，请刷新重试')
    return data as T
  } catch (e) {
    if (timeout.signal.aborted) throw new Error('请求超时，请稍后重试')
    if (e instanceof TypeError) throw new Error('无法连接网关，请检查网络后重试')
    throw e
  } finally { clearTimeout(timer) }
}

export const int = (n:number)=>n.toLocaleString('en-US')
export const usd = (n?:number)=>n===undefined ? '—' :
  '$'+n.toLocaleString('en-US',{minimumFractionDigits:2,maximumFractionDigits:9})
const dateFormat = new Intl.DateTimeFormat('sv-SE',{
  timeZone:'Asia/Shanghai',year:'numeric',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit',
})
export const when = (time:string|null)=>time && Number.isFinite(Date.parse(time)) ? dateFormat.format(new Date(time)) : '—'
