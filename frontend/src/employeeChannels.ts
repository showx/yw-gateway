import type { Channel, EmployeeInfo, Route } from './api'

export type EmployeeAccess = Pick<EmployeeInfo,'channel_ids'|'models'> & {id?:number}

export function assignableChannel(channel:Channel, employeeId?:number) {
  return channel.owner_employee_id == null || (!!employeeId && channel.owner_employee_id===employeeId)
}

export function employeeUnbound(channel?:Channel) {
  return channel?.owner_employee_id != null && !channel.has_key
}

// An omitted channel_ids keeps existing model permissions. An explicit empty
// array withdraws all access, even for a key issued before this change.
export function employeePayload({channel_ids,models,...info}:EmployeeInfo) {
  const access = channel_ids === null ? {models:[...models]} : {channel_ids:[...channel_ids],models:[]}
  return {...info,name:info.name.trim(),department:info.department.trim(),...access}
}

export function employeeConnection(access:EmployeeAccess, channels:Channel[], models:Route[], localBase:string, lanBase:string) {
  const assigned = access.channel_ids === null ? null : new Set(access.channel_ids)
  // Legacy model-only access never includes personal accounts.
  const enabled = new Map(channels.filter(c=>c.enabled && !employeeUnbound(c) &&
    assignableChannel(c,assigned ? access.id : undefined) && (!assigned || assigned.has(c.id))).map(c=>[c.id,c]))
  const available = { openai:new Set<string>(), anthropic:new Set<string>() }
  const local = new Set<string>()
  for (const model of models) {
    const ch = enabled.get(model.channel_id)
    if (!ch || !model.enabled) continue
    if (!assigned && access.models.length && !access.models.includes(model.name)) continue
    if (!assigned && ch.auth_type==='chatgpt') local.add(model.name)
    else available[ch.protocol].add(model.name)
  }
  const localOnly = local.size>0 && !available.openai.size && !available.anthropic.size
  const lan = !!lanBase && !localOnly
  const base = lan ? lanBase : localBase
  if (!lan) local.forEach(name=>available.openai.add(name))
  const openAI = {name:'OpenAI 兼容',url:base,models:[...available.openai]}
  const clients = [
    openAI,
    {name:'Anthropic',url:base.replace(/\/v1\/?$/, ''),models:[...available.anthropic]},
  ].filter(c=>c.models.length)
  return {clients,lan,localOnly,hasLocal:local.size>0,codex:openAI.models.length ? openAI : null}
}
