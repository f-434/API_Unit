import { Spin, Switch } from 'antd'
import {
  ScheduleModuleConfig,
  countModuleCustomized,
  type ModuleConfigContext,
} from './ScheduleModuleConfigs'
import { moduleCatalogEntry } from '../moduleCatalog'

/**
 * 首页的单个测试项目卡片：关闭时保持紧凑，启用后原地展开配置。
 * 切换关闭不会清空已经填写的配置，重新启用即恢复。
 */
export default function TestProjectCard({
  kind,
  title,
  enabled,
  onToggle,
  value,
  ctx,
  loading,
  error,
  onChange,
  onError,
}: {
  kind: string
  title: string
  enabled: boolean
  onToggle: (enabled: boolean) => void
  value?: Record<string, any>
  ctx: ModuleConfigContext
  loading?: boolean
  error?: string
  onChange: (next: Record<string, any>) => void
  onError: (msg: string) => void
}) {
  const info = moduleCatalogEntry(kind)
  const customized = countModuleCustomized(kind, value)
  const stateText = error
    ? '配置有误'
    : loading
      ? '读取默认值…'
      : customized > 0
        ? `已自定义 ${customized} 项`
        : '默认配置'

  return (
    <article
      id={`module-card-${kind}`}
      className={`module-card${enabled ? ' is-enabled' : ''}`}
    >
      <div className="module-card-head">
        <span
          className="module-card-icon"
          style={{ background: `${info.tint}14`, color: info.tint }}
        >
          {info.icon}
        </span>
        <div className="module-card-info">
          <div className="module-card-title">{title}</div>
          <div className="module-card-desc">{info.description}</div>
        </div>
        <div className="module-card-side">
          {enabled && (
            <span className={`module-card-state${error ? ' is-error' : ''}`}>{stateText}</span>
          )}
          <Switch
            checked={enabled}
            onChange={onToggle}
            aria-label={`${enabled ? '停用' : '启用'}${title}`}
          />
        </div>
      </div>
      {enabled && (
        <div className="module-card-body">
          {loading ? (
            <span className="module-card-loading">
              <Spin size="small" />
              <span className="muted">读取设置默认值…</span>
            </span>
          ) : (
            <>
              <ScheduleModuleConfig
                embedded
                kind={kind}
                title={title}
                value={value}
                ctx={ctx}
                onChange={onChange}
                onError={onError}
              />
              {error && <div className="module-error">{error}</div>}
            </>
          )}
        </div>
      )}
    </article>
  )
}
