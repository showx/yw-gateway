import type { Channel, Employee, EmployeeInfo, Route } from './api'
import type { Team } from './teamAdmin'

export type EmployeeAccess = Pick<Employee,'channel_ids'|'models'|'team_channel_ids'|'team_models'> & {id?:number}

export function assignableChannel(channel:Channel, employeeId?:number) {
  return channel.owner_employee_id == null || (channel.auth_type==='chatgpt' && !!employeeId && channel.owner_employee_id===employeeId)
}

export function employeeUnbound(channel?:Channel) {
  return channel?.owner_employee_id != null && !channel.has_key
}

// A disabled or missing personal account must never silently switch to a team account.
export function inheritedChannels(access:EmployeeAccess, channels:ReadonlyMap<number,Channel>) {
  if (!access.channel_ids || !access.team_channel_ids?.length) return []
  for (const id of access.channel_ids) {
    const channel = channels.get(id)
    if (channel?.auth_type!=='api_key' || channel.owner_employee_id!=null) return []
  }
  return access.team_channel_ids.map(id=>channels.get(id))
    .filter((c):c is Channel=>c?.auth_type==='chatgpt' && c.owner_employee_id==null)
}

// Recompute the preview from the selected team, never from the employee's former grants.
export function editorAccessFor(form:EmployeeInfo, team?:Team, id?:number):EmployeeAccess {
  const selected = team?.id===form.team_id ? team : undefined
  return {id,channel_ids:form.channel_ids,models:form.models,
    team_channel_ids:selected?.channel_ids,team_models:selected?.models}
}

// Only write individual grants. An omitted channel_ids preserves legacy access.
export function employeePayload({channel_ids,models,name,team_id,enabled,rpm,quota,daily_quota,weekly_quota,total_quota}:EmployeeInfo, initialTeamID?:number) {
  const access = channel_ids === null ? {models:[...models]} : {channel_ids:[...channel_ids],models:[]}
  const expected = initialTeamID===undefined ? {} : {expected_team_id:initialTeamID}
  return {name:name.trim(),team_id,...expected,enabled,rpm,quota,daily_quota,weekly_quota,total_quota,...access}
}

export function employeeConnection(access:EmployeeAccess, channels:Channel[], models:Route[], localBase:string, lanBase:string) {
  const assigned = access.channel_ids === null ? null : new Set(access.channel_ids)
  const byID = new Map(channels.map(c=>[c.id,c]))
  const inherited = new Set(inheritedChannels(access,byID).map(c=>c.id))
  const teamModels = new Set<string>()
  const available = { openai:new Set<string>(), anthropic:new Set<string>() }
  const local = new Set<string>()
  const direct = new Map<string,Channel>()
  for (const model of models) {
    const ch = byID.get(model.channel_id)
    if (!ch?.enabled || !model.enabled || !assignableChannel(ch,assigned ? access.id : undefined)) continue
    if (employeeUnbound(ch) || (ch.auth_type==='chatgpt' && ch.has_key===false)) continue
    if (assigned && !assigned.has(ch.id)) {
      if (inherited.has(ch.id) && (!access.team_models?.length || access.team_models.includes(model.name))) teamModels.add(model.name)
      continue
    }
    if (!assigned && access.models.length && !access.models.includes(model.name)) continue
    if (!assigned && ch.auth_type==='chatgpt') {
      local.add(model.name)
      if (lanBase) continue
    } else available[ch.protocol].add(model.name)
    // Match the first direct Responses route in billing.go. Group aliases
    // only take effect when there is no direct route for that alias.
    if (ch.protocol==='openai') {
      const prev = direct.get(model.name)
      if (!prev || ch.priority>prev.priority || (ch.priority===prev.priority && ch.id<prev.id)) direct.set(model.name,ch)
    }
  }
  // Keep individual aliases first and deduplicate matching group aliases.
  teamModels.forEach(name=>available.openai.add(name))
  const localOnly = local.size>0 && !available.openai.size && !available.anthropic.size
  const lan = !!lanBase && !localOnly
  const base = lan ? lanBase : localBase
  if (!lan) local.forEach(name=>available.openai.add(name))
  const openAI = {name:'OpenAI 兼容',url:base,models:[...available.openai]}
  const toolModels = openAI.models.filter(name=>direct.has(name)
    ? direct.get(name)?.auth_type==='chatgpt'
    : teamModels.has(name) || local.has(name))
  const clients = [
    openAI,
    {name:'Anthropic',url:base.replace(/\/v1\/?$/, ''),models:[...available.anthropic]},
  ].filter(c=>c.models.length)
  return {clients,lan,localOnly,hasLocal:local.size>0,teamModels:[...teamModels],codex:openAI.models.length ? {...openAI,toolModels} : null}
}
