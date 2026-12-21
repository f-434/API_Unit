export interface RetryFormValues {
  maxRetries?: number | null
  backoffMs?: number | null
  maxBackoffMs?: number | null
  retryOn429?: boolean
  retryOn5xx?: boolean
  retryOnNetwork?: boolean
}

export interface RetryDefaults {
  maxRetries?: number
  backoffMs?: number
  maxBackoffMs?: number
  retryOn429?: boolean
  retryOn5xx?: boolean
  retryOnNetwork?: boolean
}

/** 统一从表单值构建后端 retry 配置，避免各测试页默认值漂移。 */
export function buildRetryConfig(v: RetryFormValues, defaults: RetryDefaults = {}) {
  return {
    maxRetries: Number(v.maxRetries ?? defaults.maxRetries ?? 0),
    backoffMs: Number(v.backoffMs ?? defaults.backoffMs ?? 500),
    maxBackoffMs: Number(v.maxBackoffMs ?? defaults.maxBackoffMs ?? 5000),
    retryOn429: !!(v.retryOn429 ?? defaults.retryOn429 ?? true),
    retryOn5xx: !!(v.retryOn5xx ?? defaults.retryOn5xx ?? true),
    retryOnNetwork: !!(v.retryOnNetwork ?? defaults.retryOnNetwork ?? true),
  }
}
