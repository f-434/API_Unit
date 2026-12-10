// 与后端 tokenmeta.ModelKey 保持一致：小写、去掉 models/ 前缀、非法字符折叠为短横线。
export function sanitizeModelKey(raw: string): string {
  return raw
    .toLowerCase()
    .replace(/^models\//, '')
    .replace(/[^a-z0-9._:@-]+/g, '-')
    .replace(/^[^a-z0-9]+/, '')
    .replace(/-+$/, '')
}
