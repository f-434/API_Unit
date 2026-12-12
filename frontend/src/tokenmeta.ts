// 与后端 tokenmeta.ModelKey 保持一致：小写、去掉 models/ 前缀、非法字符折叠为短横线。
export function sanitizeModelKey(raw: string): string {
  return raw
    .toLowerCase()
    .replace(/^models\//, '')
    .replace(/[^a-z0-9._:@-]+/g, '-')
    .replace(/^[^a-z0-9]+/, '')
    .replace(/-+$/, '')
}

// 与后端 modelfamily.Of 保持一致：按模型名推断家族，冒号后缀不参与截断。
export function modelFamily(raw?: string): string {
  let m = (raw || '').trim().toLowerCase()
  const slash = m.lastIndexOf('/')
  if (slash >= 0) m = m.slice(slash + 1)
  m = m.replace(/^ft:/, '')
  if (m.includes('claude')) return 'claude'
  if (m.includes('gemini') || m.includes('learnlm')) return 'gemini'
  if (/^(gpt-|chatgpt|o1|o3|o4|davinci|babbage)/.test(m)) return 'openai'
  return ''
}

// 与后端 tokenmeta.FamilyForRoot 保持一致：把根节点标识或名称归一到家族。
export function familyOfRoot(raw?: string): string {
  switch ((raw || '').trim().toLowerCase()) {
    case 'gemini': case 'google': return 'gemini'
    case 'gpt': case 'openai': case 'azure': case 'az': return 'openai'
    case 'claude': case 'anthropic': return 'claude'
    default: return ''
  }
}

// 与后端 tokenmeta.defaultFamilyRoots 保持一致：内置口径树的家族根节点。
export function familyRootsForModel(raw?: string): string[] {
  switch (modelFamily(raw)) {
    case 'gemini': return ['gemini', 'google']
    case 'openai': return ['gpt', 'openai', 'azure', 'az']
    case 'claude': return ['claude', 'anthropic']
    default: return []
  }
}
