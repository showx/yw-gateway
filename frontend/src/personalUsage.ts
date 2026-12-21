export const periodNames = {day:'今日',week:'本周',month:'本月',total:'累计'} as const
export const pricingNotes = {
  priced:'',
  free:'当前可用模型的单价均为 0。调用仍会统计请求和 Token，美元额度不会随之扣减。',
  partial:'部分单价为 0。对应的 Token 计入用量，不扣减美元额度。',
  unavailable:'暂无可用的模型定价信息，请联系管理员确认模型权限和定价。',
} as const

export type Period = keyof typeof periodNames
export interface UsagePeriod {
  period:Period
  limit:number|null
  spent:number
  held:number
  remaining:number|null
  reset_at:string|null
  requests:number
  input_tokens:number
  output_tokens:number
}
export interface PersonalReport {
  as_of:string
  pricing:keyof typeof pricingNotes
  periods:UsagePeriod[]
}

export function tightest(periods:UsagePeriod[]) {
  const finite = periods.filter(p=>p.remaining!==null)
  const lowest = Math.min(...finite.map(p=>p.remaining!))
  return finite.filter(p=>p.remaining===lowest)
}

export function occupancy(p:UsagePeriod) {
  if (p.limit===null) return null
  const paid = Math.min(100,100*p.spent/p.limit)
  const used = Math.min(100,100*(p.spent+p.held)/p.limit)
  const percent = p.remaining===0 ? '100%' : used>0 && used<1 ? '<1%' : Math.min(99,Math.floor(used+1e-10))+'%'
  return {paid,held:used-paid,used,percent}
}

const dollars = new Intl.NumberFormat('en-US',{style:'currency',currency:'USD',maximumFractionDigits:9})
export const usd = (n:number|null)=>n===null?'不限额':dollars.format(n)
const dates = new Intl.DateTimeFormat('sv-SE',{
  timeZone:'Asia/Shanghai',year:'numeric',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit',
})
export const timestamp = (value:string)=>dates.format(new Date(value))
export const int = (n:number)=>n.toLocaleString('en-US')

// Reject incomplete reports. A missing restriction must never look unlimited.
function parseReport(data:PersonalReport):PersonalReport {
  const validTime = (s:string)=>typeof s==='string' && Number.isFinite(Date.parse(s))
  const amount = (n:unknown):n is number=>typeof n==='number' && Number.isFinite(n) && n>=0
  const names = Object.keys(periodNames)
  if (!validTime(data.as_of) || !Object.hasOwn(pricingNotes,data.pricing) ||
      !Array.isArray(data.periods) || data.periods.length!==names.length) throw new Error()
  const periods = names.map(name=>{
    const row = data.periods.find(p=>p.period===name)
    if (!row) throw new Error()
    const {period,limit,remaining,spent,held,reset_at,requests,input_tokens,output_tokens} = row
    if (!(limit===null && remaining===null || amount(limit) && limit>0 && amount(remaining) && remaining<=limit)
      || !amount(spent) || !amount(held) || reset_at!==null && !validTime(reset_at)
      || ![requests,input_tokens,output_tokens].every(n=>Number.isSafeInteger(n) && n>=0)) throw new Error()
    return {period,limit,remaining,spent,held,reset_at,requests,input_tokens,output_tokens}
  })
  return {as_of:data.as_of,pricing:data.pricing,periods}
}

export async function readPersonalUsage(key:string,signal:AbortSignal):Promise<PersonalReport> {
  let response:Response
  try {
    response = await fetch('/v1/usage/personal',{
      method:'GET',headers:{Authorization:'Bearer '+key,Accept:'application/json'},
      credentials:'omit',mode:'same-origin',cache:'no-store',redirect:'error',referrerPolicy:'no-referrer',signal,
    })
  } catch {
    throw new Error('无法连接网关，请检查网络后重试。')
  }
  // Neither server errors nor exceptions are safe to echo back to the user.
  if (response.status===401 || response.status===403) throw new Error('员工密钥无效、已过期或已停用，请检查后重试。')
  if (response.status===429) throw new Error('查询过于频繁，请稍后重试。')
  if (!response.ok) throw new Error('暂时无法查询个人用量，请稍后重试。')
  try { return parseReport(await response.json()) }
  catch { throw new Error('用量数据不完整，请稍后重新查询。') }
}
