import type { ReactNode } from 'react'
import {
  ApiOutlined,
  DatabaseOutlined,
  ExperimentOutlined,
  FileSearchOutlined,
  PictureOutlined,
  SafetyCertificateOutlined,
  ThunderboltOutlined,
} from '@ant-design/icons'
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

/** 过滤已下线的测试项目，并按首页约定顺序排列。 */
export function visibleModuleKinds(kinds?: { kind: Kind; title: string }[]): { kind: Kind; title: string }[] {
  const rank = (kind: string) => {
    const i = MODULE_ORDER.indexOf(kind)
    return i === -1 ? MODULE_ORDER.length : i
  }
  return (kinds || [])
    .filter(k => !RETIRED_KINDS.has(k.kind))
    .sort((a, b) => rank(a.kind) - rank(b.kind))
}
