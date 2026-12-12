// 与后端 tokenmeta.ModelKey 保持一致：小写、去掉 models/ 前缀、非法字符折叠为短横线。
export function sanitizeModelKey(raw: string): string {
  return raw
    .toLowerCase()
    .replace(/^models\//, '')
    .replace(/[^a-z0-9._:@-]+/g, '-')
    .replace(/^[^a-z0-9]+/, '')
    .replace(/-+$/, '')
}

function classifyModel(m: string): string {
  if (m.includes('claude')) return 'claude'
  if (m.includes('gemini') || m.includes('learnlm')) return 'gemini'
  if (/^(gpt-|chatgpt|o1|o3|o4|davinci|babbage)/.test(m)) return 'openai'
  return ''
}

// 与后端 modelfamily.Base 保持一致：去掉命名空间/provider 前缀，保留变体后缀。
export function baseModelName(raw?: string): string {
  let m = (raw || '').trim().toLowerCase()
  const slash = m.lastIndexOf('/')
  if (slash >= 0) m = m.slice(slash + 1)
  m = m.replace(/^ft:/, '')
  const colon = m.indexOf(':')
  if (colon > 0 && classifyModel(m.slice(colon + 1))) m = m.slice(colon + 1)
  return m
}

// 与后端 modelfamily.Of 保持一致：按模型名推断家族。
export function modelFamily(raw?: string): string {
  return classifyModel(baseModelName(raw))
}

// 与后端 ModelKey(modelfamily.VariantBase(...)) 保持一致：基础模型名。
export function modelKeyBase(raw?: string): string {
  let m = baseModelName(raw)
  for (;;) {
    const i = m.lastIndexOf(':')
    if (i <= 0 || !classifyModel(m.slice(0, i))) break
    m = m.slice(0, i)
  }
  return sanitizeModelKey(m)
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
