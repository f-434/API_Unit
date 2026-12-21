/** 与后端 authenticity.hostedConfigured 保持一致的配置就绪判断。 */
export function isAuthenticityHostedReady(settings: any): boolean {
  if (!settings) return false
  const profile = String(settings?.profile || '').trim().toLowerCase()
  return !!(
    settings?.mcp?.serverUrl?.trim?.() ||
    settings?.proof?.baseUrl?.trim?.() ||
    settings?.proof?.domain?.trim?.() ||
    (profile === 't1y-legacy' && settings?.legacy?.domain?.trim?.())
  )
}
