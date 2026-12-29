import type {
  Attack, AuthenticityAdvisorConfig, AuthenticityMathTask, ClaudeSignatureParseResponse, DiffResponse, EmailConfigView,
  ImageDetectionConfigResponse, Item, ItemDetail, Kind, Live, Meta, Paged, Price, Prompt, PromptCalibrationAggregation,
  PromptCalibrationJob, QuickScheme, QuickStartResponse, Run, RunRow, RunView,
  ScheduledTask, Snapshot, SnapshotDetail, Target, TokenFamilyNode, TokenizerStatus,
} from './types'

export class ApiError extends Error {
  status: number
  payload: any
  constructor(status: number, payload: any) {
    super(typeof payload === 'string' ? payload : payload?.error || `HTTP ${status}`)
    this.status = status
    this.payload = payload
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    credentials: 'include',
    ...init,
    headers: {
      ...(init?.body ? { 'Content-Type': 'application/json' } : {}),
      ...(init?.headers || {}),
    },
  })
  const text = await res.text()
  let payload: any = null
  if (text) {
    try { payload = JSON.parse(text) } catch { payload = text }
  }
  if (!res.ok) {
    if (res.status === 401 && !location.pathname.startsWith('/login')) {
      location.href = '/login'
    }
    throw new ApiError(res.status, payload)
  }
  return payload as T
}

const get = <T>(path: string) => request<T>(path)
const post = <T>(path: string, body?: any) => request<T>(path, { method: 'POST', body: body === undefined ? undefined : JSON.stringify(body) })
const put = <T>(path: string, body?: any) => request<T>(path, { method: 'PUT', body: body === undefined ? undefined : JSON.stringify(body) })
const del = <T>(path: string) => request<T>(path, { method: 'DELETE' })

export const api = {
  health: () => get<{ ok: boolean; version: string }>('/api/health'),
  authStatus: () => get<{ authEnabled: boolean; authenticated: boolean }>('/api/auth/status'),
  login: (password: string) => post<{ ok: boolean }>('/api/auth/login', { password }),
  logout: () => post<{ ok: boolean }>('/api/auth/logout'),
  meta: () => get<Meta>('/api/meta'),
  settings: () => get<any>('/api/settings'),

  targets: () => get<{ items: Target[] }>('/api/targets'),
  createTarget: (body: any) => post<{ item: Target }>('/api/targets', body),
  updateTarget: (id: string, body: any) => put<{ item: Target }>(`/api/targets/${id}`, body),
  deleteTarget: (id: string) => del<{ ok: boolean }>(`/api/targets/${id}`),
  testTarget: (body: { baseUrl: string; apiKey?: string; protocol?: string; modelsPath?: string; targetId?: string }) => post<any>('/api/targets/test', body),
  targetModels: (id: string) => post<any>(`/api/targets/${id}/models`),

  prompts: () => get<{ items: Prompt[] }>('/api/prompts'),
  createPrompt: (body: any) => post<{ item: Prompt }>('/api/prompts', body),
  updatePrompt: (id: string, body: any) => put<{ item: Prompt }>(`/api/prompts/${id}`, body),
  deletePrompt: (id: string) => del<{ ok: boolean }>(`/api/prompts/${id}`),
  importPrompts: (prompts: any[]) => post<{ created: number }>('/api/prompts/import', { prompts }),
  setPromptTokenReference: (id: string, body: { family: string; tokens: number }) =>
    post<{ item: Prompt }>(`/api/prompts/${id}/token-reference`, body),
  startPromptCalibration: (body: {
    targetId: string
    promptIds: string[]
    requests: number
    aggregation: PromptCalibrationAggregation
    tokenFamily: string
    models: string[]
  }) => post<{ id: string; job: PromptCalibrationJob }>('/api/prompts/calibrations', body),
  promptCalibration: (id: string) => get<{ job: PromptCalibrationJob }>(`/api/prompts/calibrations/${id}`),
  cancelPromptCalibration: (id: string) => post<{ job: PromptCalibrationJob }>(`/api/prompts/calibrations/${id}/cancel`),
  confirmPromptCalibration: (id: string, items: { promptId: string; family: string; model: string; tokens: number }[]) =>
    post<{ items: Prompt[] }>(`/api/prompts/calibrations/${id}/confirm`, { items }),

  tokenFamilies: () => get<{ items: TokenFamilyNode[] }>('/api/token-families'),
  saveTokenFamilies: (items: TokenFamilyNode[]) => put<{ items: TokenFamilyNode[] }>('/api/token-families', { items }),

  attacks: () => get<{ items: Attack[]; categories: { id: string; label: string }[] }>('/api/attacks'),
  createAttack: (body: any) => post<{ item: Attack }>('/api/attacks', body),
  updateAttack: (id: string, body: any) => put<{ item: Attack }>(`/api/attacks/${id}`, body),
  deleteAttack: (id: string) => del<{ ok: boolean }>(`/api/attacks/${id}`),
  importAttacks: (attacks: any[]) => post<{ created: number }>('/api/attacks/import', { attacks }),
  resetAttacks: () => post<{ ok: boolean; count: number }>('/api/attacks/reset-builtin'),

  prices: () => get<{ items: Price[] }>('/api/prices'),
  createPrice: (body: any) => post<{ item: Price }>('/api/prices', body),
  updatePrice: (id: string, body: any) => put<{ item: Price }>(`/api/prices/${id}`, body),
  deletePrice: (id: string) => del<{ ok: boolean }>(`/api/prices/${id}`),

  tokenizerStatus: () => get<TokenizerStatus>('/api/tokenizers/status'),
  tokenizerCount: (body: any) => post<any>('/api/tokenizers/count', body),
  ensureGeminiTokenizer: () => post<any>('/api/tokenizers/ensure'),
  reloadTokenizers: () => post<any>('/api/tokenizers/reload'),
  resetGeminiTokenizer: (download = true) => post<any>('/api/tokenizers/reset', { download }),
  purgeRuns: (days: number) => post<{ deleted: number }>('/api/settings/purge', { days }),
  emailConfig: () => get<{ settings: EmailConfigView }>('/api/email/config'),
  saveEmailConfig: (body: any) => post<{ settings: EmailConfigView }>('/api/email/config', body),
  testEmail: () => post<{ ok: boolean; error?: string }>('/api/email/test'),
  schedules: () => get<{ items: ScheduledTask[] }>('/api/schedules'),
  createSchedule: (body: any) => post<{ item: ScheduledTask }>('/api/schedules', body),
  updateSchedule: (id: string, body: any) => put<{ item: ScheduledTask }>(`/api/schedules/${id}`, body),
  deleteSchedule: (id: string) => del<{ ok: boolean }>(`/api/schedules/${id}`),
  startSchedule: (id: string) => post<{ item: ScheduledTask }>(`/api/schedules/${id}/start`),
  stopSchedule: (id: string) => post<{ item: ScheduledTask }>(`/api/schedules/${id}/stop`),
  runSchedule: (id: string) => post<{ ok: boolean }>(`/api/schedules/${id}/run`),
  quickSchemes: () => get<{ items: QuickScheme[] }>('/api/quick-schemes'),
  createQuickScheme: (body: any) => post<{ item: QuickScheme }>('/api/quick-schemes', body),
  updateQuickScheme: (id: string, body: any) => put<{ item: QuickScheme }>(`/api/quick-schemes/${id}`, body),
  deleteQuickScheme: (id: string) => del<{ ok: boolean }>(`/api/quick-schemes/${id}`),
  quickStart: (body: { name?: string; targetId?: string; baseUrl?: string; apiKey?: string; tokenFamily?: string; schemeId?: string; models: string[]; modules?: Kind[]; moduleConfigs?: Record<string, any> }) =>
    post<QuickStartResponse>('/api/quick-start', body),
  authenticityConfig: () => get<{
    settings: any
    mathTasks?: AuthenticityMathTask[]
    advisorDefaults?: AuthenticityAdvisorConfig
    builtinToolDefaults?: {
      prompt?: string
      expected?: string
      maxTokens?: number
      thinkingLevel?: string
      timeoutMs?: number
    }
    streamDefaults?: {
      prompt?: string
      maxTokens?: number
      timeoutMs?: number
      minTotalMs?: number
      burstWindowMs?: number
      count?: number
    }
    integrityDefaults?: {
      promptIds?: string[]
      anomalyThresholdPct?: number
      fileUri?: string
      fileSamples?: number
      longContextTokens?: number
      thinkingSamples?: number
      signatureCharsPerThoughtToken?: number
      maxOutputTokens?: number
      tokenScalingProbe?: boolean
      tokenScalingPadTokens?: number
      fixedReplyPatterns?: string[]
    }
  }>('/api/authenticity/config'),
  saveAuthenticityConfig: (settings: any) => post<{ settings: any }>('/api/authenticity/config', settings),
  authenticityTemplates: (params: Record<string, string | number | undefined> = {}) => {
    const q = new URLSearchParams()
    Object.entries(params).forEach(([k, v]) => { if (v !== undefined && v !== '') q.set(k, String(v)) })
    return get<{ items: any[] }>(`/api/authenticity/templates?${q}`)
  },
  authenticityTemplate: (id: string) => get<{ item: any }>(`/api/authenticity/templates/${id}`),
  createAuthenticityTemplate: (body: any) => post<{ item: any }>('/api/authenticity/templates', body),
  publishAuthenticityTemplate: (id: string) => post<{ ok: boolean }>(`/api/authenticity/templates/${id}/publish`),
  archiveAuthenticityTemplate: (id: string) => post<{ ok: boolean }>(`/api/authenticity/templates/${id}/archive`),

  parseClaudeSignatures: (body: { items?: { label?: string; signature: string }[]; text?: string }) =>
    post<ClaudeSignatureParseResponse>('/api/claude-signature/parse', body),

  imageDetectionConfig: () => get<ImageDetectionConfigResponse>('/api/image-detection/config'),
  saveImageDetectionConfig: (body: {
    baseUrl?: string; apiKey?: string; clearKey?: boolean
    proxyUrl?: string; clearProxy?: boolean; forceTls12?: boolean
  }) =>
    post<ImageDetectionConfigResponse>('/api/image-detection/config', body),

  createRun: (kind: Kind, config: any) => post<{ id: string; run: Run }>('/api/runs', { kind, config }),
  runs: (params: { kind?: string; status?: string; limit?: number; offset?: number } = {}) => {
    const q = new URLSearchParams()
    if (params.kind) q.set('kind', params.kind)
    if (params.status) q.set('status', params.status)
    q.set('limit', String(params.limit ?? 200))
    q.set('offset', String(params.offset ?? 0))
    return get<{ items: RunRow[]; total: number }>(`/api/runs?${q}`)
  },
  run: (id: string) => get<RunView>(`/api/runs/${id}`),
  stopRun: (id: string) => post<{ ok: boolean; reason?: string }>(`/api/runs/${id}/stop`),
  retestRun: (id: string, selections: { targetId: string; model: string }[]) =>
    post<{ id: string; run: Run; models: number }>(`/api/runs/${id}/retest`, { selections }),
  deleteRun: (id: string) => del<{ ok: boolean }>(`/api/runs/${id}`),
  items: (id: string, params: Record<string, string | number | boolean | undefined>) => {
    const q = new URLSearchParams()
    Object.entries(params).forEach(([k, v]) => {
      if (v !== undefined && v !== '' && v !== false) q.set(k, String(v))
    })
    return get<{ items: Item[]; total: number; limit: number; offset: number }>(`/api/runs/${id}/items?${q}`)
  },
  item: (id: string, itemId: number) => get<{ item: ItemDetail }>(`/api/runs/${id}/items/${itemId}`),

  snapshots: (params: Record<string, string | number | undefined> = {}) => {
    const q = new URLSearchParams()
    Object.entries(params).forEach(([k, v]) => {
      if (v !== undefined && v !== '') q.set(k, String(v))
    })
    return get<Paged<Snapshot>>(`/api/snapshots?${q}`)
  },
  runSnapshots: (runId: string, params: Record<string, string | number | undefined> = {}) => {
    const q = new URLSearchParams()
    Object.entries(params).forEach(([k, v]) => {
      if (v !== undefined && v !== '') q.set(k, String(v))
    })
    return get<Paged<Snapshot>>(`/api/runs/${runId}/snapshots?${q}`)
  },
  snapshot: (id: number) => get<{ item: SnapshotDetail }>(`/api/snapshots/${id}`),
  diff: (leftId: number, rightId: number, mode: 'wire' | 'canonical') =>
    post<DiffResponse>('/api/diffs', { leftId, rightId, mode }),

  exportRunUrl: (id: string, format: 'json' | 'html' | 'csv', items = false) =>
    `/api/runs/${id}/export?format=${format}${items ? '&items=1' : ''}`,
  exportDiffUrl: (left: number, right: number, mode: 'wire' | 'canonical', format: 'json' | 'html') =>
    `/api/diffs/export?left=${left}&right=${right}&mode=${mode}&format=${format}`,
}

export function download(url: string) {
  const a = document.createElement('a')
  a.href = url
  a.rel = 'noopener'
  document.body.appendChild(a)
  a.click()
  a.remove()
}

export function downloadBlob(filename: string, content: string, mime = 'application/json') {
  const blob = new Blob([content], { type: mime })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  a.style.display = 'none'
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

export interface RunSubscription {
  close: () => void
}

export function subscribeRun(
  id: string,
  handlers: {
    onLive?: (live: Live) => void
    onDone?: (done: { runId: string; status: string; error?: string }) => void
    onError?: (err: Event) => void
  },
): RunSubscription {
  const es = new EventSource(`/api/runs/${id}/events`)
  const parse = (e: MessageEvent) => {
    try { return JSON.parse(e.data) } catch { return null }
  }
  es.addEventListener('snapshot', (e) => {
    const data = parse(e as MessageEvent)
    if (data) handlers.onLive?.(data as Live)
  })
  es.addEventListener('update', (e) => {
    const data = parse(e as MessageEvent)
    if (data) handlers.onLive?.(data as Live)
  })
  es.addEventListener('done', (e) => {
    const data = parse(e as MessageEvent)
    if (data) handlers.onDone?.(data)
    es.close()
  })
  es.onerror = (e) => {
    handlers.onError?.(e)
    if (es.readyState === EventSource.CLOSED) es.close()
  }
  return { close: () => es.close() }
}
