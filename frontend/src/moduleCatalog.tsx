import { useMemo, type ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import {
  ApiOutlined,
  DatabaseOutlined,
  ExperimentOutlined,
  FileSearchOutlined,
  PictureOutlined,
  SafetyCertificateOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons'
import { api } from './api'
import { kindLabel } from './format'
import type { Kind } from './types'

/** 已下线的测试项目：不再出现在导航、首页卡片、定时任务选项与结果页中。 */
export const RETIRED_KINDS = new Set<string>(['request_diff', 'injection'])

export interface ModuleCatalogEntry {
  icon: ReactNode
  description: string
  tint: string
}

const MODULE_CATALOG: Record<string, ModuleCatalogEntry> = {
  stress: {
    icon: <ThunderboltOutlined />,
    description: '并发、时长或爬坡负载，统计 QPS、延迟与成功率',
    tint: '#165dff',
  },
  cache_hit: {
    icon: <DatabaseOutlined />,
    description: '验证上游提示词缓存是否命中，对比缓存 Token 占比',
    tint: '#16a34a',
  },
  token_audit: {
    icon: <FileSearchOutlined />,
    description: '核对响应中的 Token 用量与本地分词器基准',
    tint: '#d97706',
  },
  authenticity: {
    icon: <SafetyCertificateOutlined />,
    description: '多维度检测模型真实性、工具调用与流式响应',
    tint: '#0891b2',
  },
  image_detection: {
    icon: <PictureOutlined />,
    description: '检测生图响应来源、C2PA 与 SynthID 签名',
    tint: '#c026d3',
  },
  claude_signature: {
    icon: <ApiOutlined />,
    description: '核验 Claude 思维签名与原生协议一致性',
    tint: '#2563eb',
  },
}

/** 首页卡片的展示顺序；未列出的新模块按后端返回顺序排在后面。 */
const MODULE_ORDER: string[] = [
  'stress',
  'cache_hit',
  'token_audit',
  'authenticity',
  'image_detection',
  'claude_signature',
]

export function moduleCatalogEntry(kind: string): ModuleCatalogEntry {
  return MODULE_CATALOG[kind] || {
    icon: <ExperimentOutlined />,
    description: '自定义测试项目',
    tint: '#4e5969',
  }
}

export interface ModuleRegistryItem extends ModuleCatalogEntry {
  kind: Kind
  title: string
}

function moduleRank(kind: string): number {
  const i = MODULE_ORDER.indexOf(kind)
  return i === -1 ? MODULE_ORDER.length : i
}

/**
 * 把后端已注册模块列表（meta.kinds）与展示元数据合并成前端唯一的测试项目清单。
 * 后端注册表是唯一数据源：新增模块会自动出现（使用兜底图标/说明并排在末尾），
 * 下线模块不再出现；标题以 meta 返回为准。
 */
export function buildModuleRegistry(kinds?: { kind: Kind; title: string }[]): ModuleRegistryItem[] {
  return (kinds || [])
    .filter(k => !RETIRED_KINDS.has(k.kind))
    .map(k => ({
      kind: k.kind,
      title: k.title || kindLabel(k.kind),
      ...moduleCatalogEntry(k.kind),
    }))
    .sort((a, b) => moduleRank(a.kind) - moduleRank(b.kind))
}

/**
 * 测试项目注册表的订阅入口。依赖 React Query 的 ['meta'] 缓存：
 * 首页、定时任务、历史筛选都订阅同一份数据，任何一方触发 meta 失效/刷新，
 * 所有页面会同步更新，等同于一个轻量发布订阅。
 */
export function useModuleRegistry() {
  const query = useQuery({ queryKey: ['meta'], queryFn: api.meta })
  const items = useMemo(() => buildModuleRegistry(query.data?.kinds), [query.data?.kinds])
  return {
    items,
    meta: query.data,
    isLoading: query.isLoading,
    isFetching: query.isFetching,
    refetch: query.refetch,
  }
}

/** 兼容旧的纯函数调用：只返回 kind + title。 */
export function visibleModuleKinds(kinds?: { kind: Kind; title: string }[]): { kind: Kind; title: string }[] {
  return buildModuleRegistry(kinds).map(({ kind, title }) => ({ kind, title }))
}
