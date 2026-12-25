import { usd, type Employee } from './api.ts'
import { periods, type Period } from './employeeQuota.ts'

export const batchLimit = 200
export type BatchEmployee = Omit<Employee,'models'|'keys'|'channel_ids'>
type Limit = Period['limit']
type Mode = 'set'|'add'|'subtract'
type QuotaDraft = Record<Limit,{mode:Mode, amount:string}>
type QuotaPatch = Partial<Record<Limit,{mode:Mode, value:number}>>
type Draft = {quotas:QuotaDraft} | {rpm:string|null} | {enabled:boolean|null}
type Change = {title:string, before:string, after:string, spent?:string, reached?:boolean, skipped?:boolean}

export function quotaDraft():QuotaDraft {
  const blank = () => ({mode:'set' as const, amount:''})
  return {daily_quota:blank(), weekly_quota:blank(), quota:blank(), total_quota:blank()}
}

// Sum decimal amounts in the same billionths of a dollar used by the gateway.
function nanos(decimal:string) {
  const [whole,fraction=''] = decimal.split('.')
  return BigInt(whole || '0')*1000000000n + BigInt(fraction.padEnd(9,'0'))
}
function asNanos(n:number) {
  return nanos(n < 1e-6 ? n.toFixed(9) : String(n))
}
function dollars(n:bigint) {
  return Number(String(n/1000000000n)+'.'+String(n%1000000000n).padStart(9,'0'))
}
const maximum = 100000000000000000n
const cap = (n:number) => n ? usd(n) : '不限'
const rpmText = (n:number|null) => n===null ? '跟随全局' : n ? n+' 次/分钟' : '不限次数'
const stateText = (enabled:boolean) => enabled ? '已启用' : '已停用'

function parseDraft(draft:Draft) {
  if ('enabled' in draft) {
    if (draft.enabled===null) return '请选择启用或停用'
    return {enabled:draft.enabled}
  }
  if ('rpm' in draft) {
    if (draft.rpm===null) return {rpm:null}
    const raw = draft.rpm.trim()
    if (!/^\d+$/.test(raw) || Number(raw)>100000) return '请输入 0 到 100000 之间的整数'
    return {rpm:Number(raw)}
  }
  const quotas:QuotaPatch = {}
  for (const {limit,title} of periods) {
    const {mode,amount} = draft.quotas[limit]
    const raw = amount.trim()
    if (!raw && mode==='set') continue
    if (!/^(?:\d+\.?\d{0,9}|\.\d{1,9})$/.test(raw) || Number(raw)>1e8)
      return title+'额度须在 0 到 1 亿美元之间，最多 9 位小数'
    const value = Number(raw)
    if (asNanos(value)!==nanos(raw)) return title+'金额过于精细，请减少小数位数'
    if (!value && mode!=='set') return title+'的增减金额须大于 0'
    quotas[limit] = {mode,value}
  }
  if (!Object.keys(quotas).length) return '请至少填写一个周期的金额'
  return {quotas}
}

// The same parsed patch drives both the review screen and the POST. Never
// derive new limits from a refreshed employee list after the user reviews it.
export function prepareBatch(people:BatchEmployee[], draft:Draft) {
  if (!people.length || people.length>batchLimit) return '每批请选择 1 至 '+batchLimit+' 名员工'
  if (new Set(people.map(p=>p.id)).size!==people.length || people.some(p=>!p.revision))
    return '员工资料不完整，请刷新名单后重新选择'
  const patch = parseDraft(draft)
  if (typeof patch==='string') return patch
  const rows = []
  for (const person of people) {
    const changes:Change[] = []
    if (patch.enabled!==undefined && patch.enabled!==person.enabled) {
      changes.push({title:'状态',before:stateText(person.enabled),after:stateText(patch.enabled)})
    } else if (patch.rpm!==undefined && patch.rpm!==person.rpm) {
      changes.push({title:'请求上限',before:rpmText(person.rpm),after:rpmText(patch.rpm)})
    } else if (patch.quotas) {
      for (const {limit,cost,title} of periods) {
        const edit = patch.quotas[limit]
        if (!edit) continue
        const current = person[limit]
        if (edit.mode!=='set' && !current) {
          changes.push({title,before:'不限',after:'跳过',skipped:true})
          continue
        }
        const delta = asNanos(edit.value)
        const next = edit.mode==='set' ? delta : asNanos(current)+(edit.mode==='add' ? delta : -delta)
        const who = person.name+'（#'+person.id+'）的'+title+'额度'
        if (next>maximum) return who+'将超过 1 亿美元，请减小增幅'
        if (edit.mode==='subtract' && next<=0n) return who+'减少后须大于 0，请减小降幅或移除该员工'
        if (next===asNanos(current)) continue
        const amount = dollars(next)
        if (asNanos(amount)!==next) return who+'无法精确预览，请减少增减金额的小数位数'
        changes.push({title,before:cap(current),after:cap(amount),spent:usd(person[cost]),
          reached:amount>0 && person[cost]>=amount})
      }
    }
    rows.push({person,changes,changed:changes.some(c=>!c.skipped),reached:changes.some(c=>c.reached)})
  }
  const employees = people.map(({id,revision})=>({id,revision}))
  return {
    body:{employees,...patch}, rows,
    updated:rows.filter(row=>row.changed).length,
    reached:rows.filter(row=>row.reached).length,
    unlimited:periods.filter(p=>patch.quotas?.[p.limit]?.value===0).map(p=>p.title),
  }
}
