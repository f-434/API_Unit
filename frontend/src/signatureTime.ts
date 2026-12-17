import type { SignatureRequest } from './types'

export type SignatureTimestampStatus = 'current' | 'drift' | 'stale' | 'missing' | 'none' | string

export interface SignatureTimeInfo {
  present: boolean
  status: SignatureTimestampStatus
  deltaMs: number
  signedAt?: string
  hasSignature: boolean
}

export interface SignatureTimeSummary {
  total: number
  present: number
  current: number
  drift: number
  stale: number
  missing: number
  none: number
  maxAbsDeltaMs?: number
}

const CURRENT_MS = 5 * 60 * 1000
const DRIFT_MS = 24 * 60 * 60 * 1000

/** 把毫秒差值分类；阈值与后端 compareTimestamps 保持一致。 */
export function classifyTimestampDelta(deltaMs: number): SignatureTimestampStatus {
  const abs = Math.abs(deltaMs)
  if (abs <= CURRENT_MS) return 'current'
  if (abs <= DRIFT_MS) return 'drift'
  return 'stale'
}

/**
 * 取一条请求的签名时间摘要。优先使用后端新字段；旧历史报告没有这些字段时
 * 从 signatures 中现算，保证旧结果也能看到时间状态和差值。
 */
export function signatureTimeInfo(req: SignatureRequest): SignatureTimeInfo {
  const sigs = req.signatures || []
  const parsedWithTs = sigs.find(s => !s.opaque && !s.parseError && !!s.unixTimestamp && s.unixTimestamp > 0)
  const signedAtFallback = parsedWithTs?.signedAtUtc8
  if (req.timestampStatus) {
    return {
      present: !!req.timestampPresent,
      status: req.timestampStatus,
      deltaMs: Number(req.timestampDeltaMs || 0),
      signedAt: req.timestampSignedAt || signedAtFallback,
      hasSignature: sigs.length > 0,
    }
  }
  if (parsedWithTs && parsedWithTs.unixTimestamp) {
    const deltaMs = parsedWithTs.unixTimestamp * 1000 - req.requestTime
    return {
      present: true,
      status: classifyTimestampDelta(deltaMs),
      deltaMs,
      signedAt: signedAtFallback,
      hasSignature: true,
    }
  }
  return {
    present: false,
    status: sigs.length > 0 ? 'missing' : 'none',
    deltaMs: 0,
    hasSignature: sigs.length > 0,
  }
}

export function emptySignatureTimeSummary(): SignatureTimeSummary {
  return { total: 0, present: 0, current: 0, drift: 0, stale: 0, missing: 0, none: 0 }
}

export function addSignatureTimeToSummary(out: SignatureTimeSummary, req: SignatureRequest): void {
  out.total++
  const info = signatureTimeInfo(req)
  if (info.present) {
    out.present++
    const abs = Math.abs(info.deltaMs)
    if (out.maxAbsDeltaMs === undefined || abs > out.maxAbsDeltaMs) out.maxAbsDeltaMs = abs
  }
  switch (info.status) {
    case 'current': out.current++; break
    case 'drift': out.drift++; break
    case 'stale': out.stale++; break
    case 'missing': out.missing++; break
    case 'none': out.none++; break
  }
}

export function summarizeSignatureTime(requests: SignatureRequest[]): SignatureTimeSummary {
  const out = emptySignatureTimeSummary()
  for (const req of requests) addSignatureTimeToSummary(out, req)
  return out
}

export function timestampStatusText(status: string): string {
  switch (status) {
    case 'current': return '当前时间'
    case 'drift': return '有偏差'
    case 'stale': return '时间异常'
    case 'missing': return '无时间戳'
    case 'none': return '无签名'
    default: return status || '-'
  }
}

export function timestampStatusColor(status: string): string {
  switch (status) {
    case 'current': return 'green'
    case 'drift': return 'gold'
    case 'stale': return 'red'
    case 'missing': return 'orange'
    default: return 'default'
  }
}

export function timestampAbsText(ms: number): string {
  const abs = Math.abs(ms)
  if (abs < 1000) return `${Math.round(abs)} 毫秒`
  if (abs < 60_000) return `${(abs / 1000).toFixed(1)} 秒`
  if (abs < 3_600_000) return `${(abs / 60_000).toFixed(1)} 分钟`
  if (abs < 86_400_000) return `${(abs / 3_600_000).toFixed(1)} 小时`
  return `${(abs / 86_400_000).toFixed(1)} 天`
}

/** 带方向的时间差：正数表示签名时间晚于请求时间，负数表示早于请求时间。 */
export function timestampDiffText(ms: number): string {
  const sign = ms > 0 ? '+' : ms < 0 ? '-' : ''
  return `${sign}${timestampAbsText(ms)}`
}

/** 与后端 SignedAtUTC8 相同的 UTC+8 时间格式，便于直接对照。 */
export function formatUtc8(ms: number): string {
  if (!ms) return '-'
  return new Date(ms + 8 * 3_600_000).toISOString().slice(0, 19).replace('T', ' ')
}
