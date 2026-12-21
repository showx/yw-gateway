export interface Team {
  id:number
  version:number
  name:string
  description:string
  member_ids:number[]
}
export interface Member {
  id:number
  name:string
  department:string
  team_id:number
  enabled:boolean
}
export const roleNames = {leader:'组长',admin:'管理员'} as const
export type TeamRole = keyof typeof roleNames
export interface Leader {
  id:number
  version:number
  role:TeamRole
  name:string
  username:string
  team_ids:number[]
  enabled:boolean
  can_view_cost:boolean
  can_view_logs:boolean
  must_change:boolean
  temporary_until?:string|null
  last_login_at:string|null
}
export interface TeamDirectory {
  teams:Team[]
  employees:Member[]
  leaders:Leader[]
  portal_url:string
  portal_local_url:string
}

type Permissions = Pick<Leader,'role'|'team_ids'|'can_view_cost'|'can_view_logs'>

// Admin scope is dynamic. Never snapshot the current team list or carry
// permissions from the previous role into a newly selected one.
export function rolePermissions(role:TeamRole, source?:Permissions):Permissions {
  if (role==='admin') return {role,team_ids:[],can_view_cost:true,can_view_logs:false}
  if (!source || source.role==='admin') return {role:'leader',team_ids:[],can_view_cost:false,can_view_logs:false}
  return {role:'leader',team_ids:[...source.team_ids],can_view_cost:source.can_view_cost,can_view_logs:source.can_view_logs}
}

export function leadersByTeam(accounts:Leader[]) {
  const index = new Map<number,Leader[]>()
  for (const account of accounts) {
    if (account.role==='admin') continue
    for (const id of account.team_ids) {
      if (!index.has(id)) index.set(id,[])
      index.get(id)!.push(account)
    }
  }
  return index
}

export function validUsername(value:string) {
  return value!=='admin' && /^[a-z][a-z0-9._-]{2,47}$/.test(value)
}

export function memberChoices(employees:Member[], teamID:number) {
  return employees.map(e=>({
    ...e,
    assigned:!!e.team_id && e.team_id===teamID,
    locked:!!e.team_id && e.team_id!==teamID,
  })).sort((a,b)=>Number(a.locked)-Number(b.locked) || Number(b.assigned)-Number(a.assigned))
}

// Bulk actions apply only to eligible rows in the current search, leaving
// membership outside the current filter untouched.
export function toggleMembers(selected:Set<number>, visible:ReturnType<typeof memberChoices>, checked:boolean) {
  const next = new Set(selected)
  for (const row of visible) {
    if (row.locked) continue
    if (checked) next.add(row.id)
    else next.delete(row.id)
  }
  return next
}
