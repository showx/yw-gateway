import type { Employee } from './api'

export const periods = [
  { id:'day', title:'今日', limit:'daily_quota', cost:'daily_spent' },
  { id:'week', title:'本周', limit:'weekly_quota', cost:'weekly_spent' },
  { id:'month', title:'本月', limit:'quota', cost:'spent' },
  { id:'total', title:'累计', limit:'total_quota', cost:'total_spent' },
] as const
export type Period = (typeof periods)[number]
export type Quotas = Pick<Employee,Period['limit']>
type Budget = Quotas & Pick<Employee,Period['cost']>

export function quotaWarnings(e:Budget) {
  return periods.filter(p=>e[p.limit]>0 && e[p.cost]/e[p.limit]>=0.8-Number.EPSILON)
    .map(p=>p.title+(e[p.cost]>=e[p.limit]?'已达上限':'已用 '+Math.floor(100*e[p.cost]/e[p.limit]+1e-10)+'%'))
}
