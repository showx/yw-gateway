import type { employeeConnection } from './employeeChannels'
import type { Settings } from './api'
import { gatewayCAEndpoint } from './browserTrust.ts'
import { localImageConfig } from './localImages.ts'

// Only use the origin from each setting. Credentials, query strings and
// fragments are never part of the shared link or configuration.
function gatewayURL(value:string, path:string) {
  let url:URL
  try { url = new URL(value) } catch { return null }
  if (!['http:','https:'].includes(url.protocol) || url.pathname!==path || url.username || url.password) return null
  return {origin:url.origin,host:url.hostname,port:url.port,local:['localhost','127.0.0.1','[::1]'].includes(url.hostname),http:url.protocol==='http:'}
}

// Only show a second chat URL when the server advertises both protocols.
export function lanChatAddresses(s?:Pick<Settings,'lan_enabled'|'lan_http_compat'|'lan_base'>) {
  if (!s?.lan_enabled || !s.lan_http_compat) return null
  const web=gatewayURL(s.lan_base,'/v1')
  if (!web || web.local || s.lan_base!==web.origin+'/v1') return null
  const address=web.host+':'+(web.port || (web.http?'80':'443'))+'/v1'
  return {https:'https://'+address,http:'http://'+address}
}

// The same employee bearer goes to both endpoints. On LAN HTTP only the
// gateway's own dedicated HTTPS listener can receive usage requests.
export function codexTarget(base:string, codexURL?:string, bundle=false) {
  const web=gatewayURL(base.replace(/\/$/,''),'/v1')
  if (!web) return null
  const api=gatewayURL(codexURL ?? '','/v1/usage/me')
  const insecure=web.http && !web.local
  const usage=!insecure ? web : api && !api.http && api.host===web.host ? api : null
  return {
    base:web.origin+'/v1', page:web.origin+'/usage/', local:web.local, insecure,
    usage:usage ? usage.origin+'/v1/usage/me' : '',
    bundle:bundle && !!usage && (insecure || !!gatewayCAEndpoint(base,codexURL)),
  }
}

type CodexClient = ReturnType<typeof employeeConnection>['codex']

export function codexModel(client:CodexClient, selected='') {
  const models=client?.models ?? []
  return [selected,'gpt-6.2-sol'].find(name=>name && models.includes(name)) || models[0] || ''
}

// Only a key issued by this gateway may be embedded, and only on explicit
// request. The ordinary template and its preview never need the credential.
export function codexConfig(client:CodexClient, model:string, codexURL?:string, secret?:string, images:'remote'|'local'='remote') {
  if (!client?.models.includes(model) || !model || /[\s\p{Cc}\p{Cs}]/u.test(model) || /sk-yw-[A-Za-z0-9_-]{43}/i.test(model)) return null
  const target=codexTarget(client.url,codexURL)
  if (!target || (secret!==undefined && !/^sk-yw-[A-Za-z0-9_-]{43}$/.test(secret))) return null
  const tools=client.toolModels?.includes(model)
  const mcpURL=target.base+'/mcp?'+new URLSearchParams({model})
  return [
    'model_provider = "custom"',
    'model = '+JSON.stringify(model),
    '',
    '[model_providers.custom]',
    'name = "YW Gateway"',
    'base_url = '+JSON.stringify(target.base),
    'wire_api = "responses"',
    'requires_openai_auth = false',
    'supports_websockets = false',
    ...(tools ? ['supports_standalone_web_search = true'] : []),
    ...(target.usage ? ['usage_url = '+JSON.stringify(target.usage)] : []),
    secret ? 'experimental_bearer_token = '+JSON.stringify(secret)
      : '# experimental_bearer_token = "在此填入员工 Key"',
    ...(tools ? [
      '',
      '[mcp_servers.yw_gateway]',
      ...(images==='local' ? localImageConfig(mcpURL,secret) : [
        'url = '+JSON.stringify(mcpURL),
        secret ? 'http_headers = { Authorization = "Bearer '+secret+'" }'
          : '# http_headers = { Authorization = "Bearer 在此填入同一员工 Key" }',
      ]),
      'tool_timeout_sec = 300',
      '# 自动允许此工具生成和编辑图片，调用会消耗账号额度。',
      'tools.imagegen.approval_mode = "approve"',
    ] : []),
    '',
  ].join('\n')
}

// The employee portal can also be served on the gateway's dedicated TLS
// listener. Never hand out a plain HTTP LAN login or a different host.
export function authorizationAccess(base:string, codexURL?:string, localBase='') {
  const web=gatewayURL(base.replace(/\/$/,''),'/v1')
  if (!web) return null
  const api=gatewayURL(codexURL ?? '','/v1/usage/me')
  const local=gatewayURL(localBase.replace(/\/$/,''),'/v1')
  const target=!web.http || web.local ? web
    : api && !api.http && api.host===web.host ? api
    : local?.local ? local : null
  return target && {page:target.origin+'/authorize/',local:target.local}
}

export function usageAccess(base:string, codexURL?:string, bundle=false) {
  // A web link over plain LAN HTTP may be available even when Codex cannot use it.
  const target = codexTarget(base,codexURL,bundle)
  if (!target) return null
  const line = target.usage ? 'usage_url = "'+target.usage+'"' : null
  return {
    page:target.page,
    bundle:target.bundle,
    config:target.bundle ? null : line,
    certificateConfig:target.bundle ? line : null,
    configLocal: target.local,
    local:target.local,
    insecure:target.insecure,
  }
}
