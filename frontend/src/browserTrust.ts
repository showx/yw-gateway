import type { Operations, Settings } from './api'

export function usageCertificateWarning(s:Pick<Operations,'usage_tls_required'|'usage_port_unavailable'|'usage_cert'>,now=Date.now()) {
  if (s.usage_port_unavailable) return '独立的授权与余量 HTTPS 端口未启动，请检查证书、地址和端口'
  if (!s.usage_tls_required) return ''
  if (!s.usage_cert) return '授权与余量 HTTPS 未启动，请检查证书、地址和端口'
  const remaining=Date.parse(s.usage_cert.expires)-now
  if (!Number.isFinite(remaining) || remaining<=0) return '授权与余量证书已失效，请轮换并重新分发'
  if (s.usage_cert.legacy) return '旧版授权与余量证书可能被 Windows 拒绝，请安排轮换'
  return remaining<=30*86400000 ? '授权与余量证书将在 30 天内到期，请安排轮换' : ''
}

type TrustSettings = Pick<Settings,'lan_enabled'|'lan_http_compat'|'lan_base'|'codex_usage_url'|'codex_usage_bundle'|'codex_usage_ca'>

// HTTP chat normally uses a dedicated HTTPS port for authorization and
// usage. Only a dual-protocol listener can also serve them on the same port.
export function gatewayCAEndpoint(base:string, usageURL?:string, dual=false) {
  if (!usageURL) return null
  let web:URL, api:URL
  try { web=new URL(base); api=new URL(usageURL) } catch { return null }
  const ip=web.hostname
  const httpChat=base==='http://'+web.host+'/v1' && (web.port!==api.port || dual)
  const shared=base===api.origin+'/v1'
  if (!/^\d+\.\d+\.\d+\.\d+$/.test(ip) || !/^(10\.|172\.(1[6-9]|2\d|3[01])\.|192\.168\.)/.test(ip) ||
      (!httpChat && !shared) || usageURL!=='https://'+api.host+'/v1/usage/me' ||
      api.hostname!==ip || Number(api.port)<1024) return null
  return api
}

export function browserTrustSource(s:TrustSettings|undefined, page:string) {
  if (!s?.lan_enabled || !s.codex_usage_bundle) return null
  const api=gatewayCAEndpoint(s.lan_base,s.codex_usage_url,s.lan_http_compat)
  if (!api || page!==api.origin+'/authorize/') return null
  return {ip:api.hostname, pem:s.codex_usage_ca}
}

// The server verifies the X.509 chain and IP constraints. Accept only its
// single PEM certificate and hash the exact DER bytes that Windows receives.
export async function browserCertificate(pem?:string) {
  if (!pem || pem.length>16384) return null
  const block=/^-----BEGIN CERTIFICATE-----\r?\n([A-Za-z0-9+/=\r\n]+)\r?\n-----END CERTIFICATE-----(?:\r?\n)?$/.exec(pem)
  if (!block) return null
  try {
    const base64=block[1].replace(/[\r\n]/g,'')
    const raw=atob(base64)
    if (btoa(raw)!==base64) return null
    const der=Uint8Array.from(raw,c=>c.charCodeAt(0))
    // The gateway CA is a DER SEQUENCE with a two-byte length and a nested
    // TBSCertificate SEQUENCE. Reject trailing blocks and mislabeled keys.
    if (der[0]!==0x30 || der[1]!==0x82 || der[2]*256+der[3]!==der.length-4 || der[4]!==0x30) return null
    const digest=await crypto.subtle.digest('SHA-256',der)
    const sha256=Array.from(new Uint8Array(digest),v=>v.toString(16).padStart(2,'0')).join('').toUpperCase()
    return {sha256, file:new Blob([der],{type:'application/pkix-cert'})}
  } catch { return null }
}
