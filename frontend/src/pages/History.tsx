import ScrollTable from '../components/ScrollTable'
import { DEFAULT_PAGE_SIZE, PAGE_SIZE_OPTIONS } from '../pagination'
import { useEffect, useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Button, Input, Popconfirm, Segmented, Select, Space, Tag, Tooltip, message } from 'antd'
import { DeleteOutlined, EyeOutlined, ReloadOutlined, SearchOutlined } from '@ant-design/icons'
import { api } from '../api'
import type { Kind, RunRow, TargetRef } from '../types'
import { KindTag, PageHeader, StatusTag, TargetTags } from '../components/common'
import { fmtDuration, fmtInt, fmtPct, fmtTime, kindLabel } from '../format'

interface QuickGroup {
  batchId: string
  batchName: string
  runs: RunRow[]
  createdAt: number
}

interface HistoryRow {
  key: string
  type: 'run' | 'group'
  run?: RunRow
  group?: QuickGroup
  createdAt: number
  /** 展开批次后嵌套展示的子测试行。 */
  inGroup?: boolean
}

type SourceFilter = 'all' | 'batch' | 'single'
type TimeRange = 'all' | 'today' | '7d' | '30d'

const KIND_OPTIONS = [
  { value: 'stress', label: '并发压测' },
  { value: 'cache_hit', label: '缓存命中' },
  { value: 'token_audit', label: 'Token 审计' },
  { value: 'authenticity', label: '模型真实性' },
  { value: 'image_detection', label: '生图检测' },
  { value: 'claude_signature', label: 'signature 签名核验' },
]

const STATUS_OPTIONS = [
  { value: 'queued', label: '排队中' },
  { value: 'running', label: '运行中' },
  { value: 'completed', label: '已完成' },
  { value: 'stopped', label: '已停止' },
  { value: 'failed', label: '失败' },
  { value: 'interrupted', label: '已中断' },
]

const TIME_OPTIONS = [
  { value: 'all', label: '全部时间' },
  { value: 'today', label: '今天' },
  { value: '7d', label: '近 7 天' },
  { value: '30d', label: '近 30 天' },
]

// 后端 /api/runs/:id/retest 目前只支持这两类测试。
const RETEST_KINDS = new Set<string>(['authenticity', 'image_detection'])

function quickGroupStatus(runs: RunRow[]): string {
  if (runs.some(r => r.status === 'running' || r.status === 'queued')) return 'running'
  if (runs.some(r => r.status === 'failed')) return 'failed'
  if (runs.some(r => r.status === 'interrupted')) return 'interrupted'
  if (runs.some(r => r.status === 'stopped')) return 'stopped'
  return 'completed'
}

function uniqueTargets(runs: RunRow[]): TargetRef[] {
  const map = new Map<string, TargetRef>()
  for (const r of runs) {
    for (const t of r.summary?.targets || []) {
      if (t.id && !map.has(t.id)) map.set(t.id, t)
    }
  }
  return [...map.values()]
}

function uniqueModels(runs: RunRow[]): string[] {
  const set = new Set<string>()
  for (const r of runs) {
    for (const m of r.summary?.models || []) set.add(m)
  }
  return [...set]
}

function uniqueKinds(runs: RunRow[]): Kind[] {
  const set = new Set<Kind>()
  for (const r of runs) set.add(r.kind)
  return [...set]
}

function timeCutoff(range: TimeRange, now: number): number {
  if (range === 'today') {
    const d = new Date(now)
    d.setHours(0, 0, 0, 0)
    return d.getTime()
  }
  if (range === '7d') return now - 7 * 24 * 3600 * 1000
  if (range === '30d') return now - 30 * 24 * 3600 * 1000
  return 0
}

export default function History() {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const [kind, setKind] = useState<string>()
  const [status, setStatus] = useState<string>()
  const [sourceFilter, setSourceFilter] = useState<SourceFilter>('all')
  const [q, setQ] = useState('')
  const [timeRange, setTimeRange] = useState<TimeRange>('all')
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(DEFAULT_PAGE_SIZE)
  const [expandedKeys, setExpandedKeys] = useState<string[]>([])
  const { data, isLoading, refetch, isFetching } = useQuery({
    queryKey: ['runs', kind, status],
    queryFn: async () => {
      // 后端单页上限 500；逐页拉取完整历史，避免截断更早记录或跨页批次。
      const items: RunRow[] = []
      let offset = 0
      for (let page = 0; page < 100; page++) {
        const res = await api.runs({ kind, status, limit: 500, offset })
        const batch = (res.items || []) as RunRow[]
        items.push(...batch)
        offset += batch.length
        if (!batch.length || items.length >= (res.total || 0)) break
      }
      return { items, total: items.length }
    },
    refetchOnMount: 'always',
    refetchInterval: (query) => {
      const items = (query.state.data as any)?.items as RunRow[] | undefined
      return items?.some(r => r.status === 'running' || r.status === 'queued') ? 4000 : false
    },
  })

  const del = useMutation({
    mutationFn: (id: string) => api.deleteRun(id),
    onSuccess: () => { message.success('已删除'); qc.invalidateQueries({ queryKey: ['runs'] }) },
    onError: (e: any) => message.error(e?.message || '删除失败'),
  })

  const retest = useMutation({
    mutationFn: async (run: RunRow) => {
      // 列表接口不返回模块报告明细，重测前读取一次配置以还原目标 + 模型组合。
      const view = await api.run(run.id)
      const cfg = (view as any).config
      const seen = new Set<string>()
      const selections: { targetId: string; model: string }[] = []
      for (const target of cfg?.targets || []) {
        const targetId = String(target?.targetId || '')
        if (!targetId) continue
        for (const model of target?.models || []) {
          const name = typeof model === 'string' ? model : String(model?.name || '')
          if (!name) continue
          const key = `${targetId}\x00${name}`
          if (seen.has(key)) continue
          seen.add(key)
          selections.push({ targetId, model: name })
        }
      }
      if (!selections.length) throw new Error('未找到可重测的模型')
      return api.retestRun(run.id, selections)
    },
    onSuccess: res => {
      message.success(`已启动重测（${res.models} 个模型）`)
      qc.invalidateQueries({ queryKey: ['runs'] })
      navigate(`/runs/${res.id}`)
    },
    onError: (e: any) => message.error(e?.message || '重测失败'),
  })

  useEffect(() => {
    setExpandedKeys([])
    setPage(1)
  }, [kind, status, sourceFilter, q, timeRange])

  const entries = useMemo<HistoryRow[]>(() => {
    const raw = (data?.items || []) as RunRow[]
    const cutoff = timeCutoff(timeRange, Date.now())
    const kw = q.trim().toLowerCase()
    const runs = raw.filter(run => {
      if (cutoff && run.createdAt < cutoff) return false
      if (!kw) return true
      const parts: (string | undefined)[] = [
        run.id, run.batchId, run.batchName, run.kind, kindLabel(run.kind),
      ]
      for (const t of run.summary?.targets || []) parts.push(t.id, t.name)
      for (const m of run.summary?.models || []) parts.push(m)
      return parts.some(v => !!v && String(v).toLowerCase().includes(kw))
    })
    const out: HistoryRow[] = []
    const groups = new Map<string, QuickGroup>()
    for (const run of runs) {
      if (run.source === 'quick_start' && run.batchId) {
        let g = groups.get(run.batchId)
        if (!g) {
          g = {
            batchId: run.batchId,
            batchName: run.batchName || `批量测试 · ${run.batchId}`,
            runs: [],
            createdAt: run.createdAt,
          }
          groups.set(run.batchId, g)
        }
        g.runs.push(run)
        g.createdAt = Math.max(g.createdAt, run.createdAt)
        if (!run.batchName) g.batchName = g.batchName
      } else {
        out.push({ key: run.id, type: 'run', run, createdAt: run.createdAt })
      }
    }
    for (const g of groups.values()) {
      g.runs.sort((a, b) => a.createdAt - b.createdAt)
      out.push({ key: `batch:${g.batchId}`, type: 'group', group: g, createdAt: g.createdAt })
    }
    out.sort((a, b) => b.createdAt - a.createdAt)
    return out
  }, [data, q, timeRange])

  const batchCount = useMemo(() => entries.filter(e => e.type === 'group').length, [entries])
  const singleCount = entries.length - batchCount
  const shownEntries = useMemo(() => {
    if (sourceFilter === 'batch') return entries.filter(e => e.type === 'group')
    if (sourceFilter === 'single') return entries.filter(e => e.type === 'run')
    return entries
  }, [entries, sourceFilter])

  const summaryCounts = useMemo(() => {
    let running = 0
    let completed = 0
    let failed = 0
    for (const row of shownEntries) {
      const s = row.type === 'group' && row.group ? quickGroupStatus(row.group.runs) : row.run?.status
      if (s === 'running' || s === 'queued') running++
      else if (s === 'completed') completed++
      else if (s === 'failed' || s === 'interrupted') failed++
    }
    return { running, completed, failed }
  }, [shownEntries])

  useEffect(() => {
    const maxPage = Math.max(1, Math.ceil(shownEntries.length / pageSize))
    if (page > maxPage) setPage(maxPage)
  }, [shownEntries.length, page, pageSize])

  const toggleGroup = (key: string) => {
    setExpandedKeys(prev => prev.includes(key) ? prev.filter(k => k !== key) : [...prev, key])
  }

  const hasFilter = !!kind || !!status || sourceFilter !== 'all' || !!q.trim() || timeRange !== 'all'
  const clearFilters = () => {
    setKind(undefined)
    setStatus(undefined)
    setSourceFilter('all')
    setQ('')
    setTimeRange('all')
  }

  const columns = useMemo(() => [
    {
      title: '名称 / 来源', key: 'identity', width: 260, autoFit: false,
      render: (_: any, row: HistoryRow) => {
        if (row.type === 'group' && row.group) {
          const g = row.group
          return (
            <div style={{ minWidth: 0 }}>
              <div className="history-cell-title">
                <span className="history-name" title={g.batchName}>{g.batchName}</span>
                <Tag color="blue" style={{ marginInlineEnd: 0 }}>批量</Tag>
              </div>
              <div className="small-mono muted">{g.batchId} · {g.runs.length} 个项目</div>
            </div>
          )
        }
        const r = row.run!
        return (
          <div className="history-cell-title" style={{ minWidth: 0 }}>
            <span className="small-mono history-name" title={r.id} style={{ fontWeight: 500 }}>{r.id}</span>
            {!row.inGroup && <Tag style={{ marginInlineEnd: 0 }}>单次</Tag>}
          </div>
        )
      },
    },
    {
      title: '测试项目 / 状态', key: 'kind', width: 190, autoFit: false,
      render: (_: any, row: HistoryRow) => {
        const isGroup = row.type === 'group' && !!row.group
        const runs = isGroup ? row.group!.runs : [row.run!]
        const kinds = isGroup ? uniqueKinds(runs) : [row.run!.kind]
        const state = isGroup ? quickGroupStatus(runs) : row.run!.status
        return (
          <Space direction="vertical" size={4}>
            <Space size={[4, 4]} wrap>{kinds.map(k => <KindTag key={k} kind={k} />)}</Space>
            <StatusTag status={state} />
          </Space>
        )
      },
    },
    {
      title: '上游 / 模型', key: 'targets', width: 220, autoFit: false,
      render: (_: any, row: HistoryRow) => {
        const isGroup = row.type === 'group' && !!row.group
        const runs = isGroup ? row.group!.runs : [row.run!]
        const targets = isGroup ? uniqueTargets(runs) : (row.run!.summary?.targets || [])
        const models = isGroup ? uniqueModels(runs) : (row.run!.summary?.models || [])
        const modelText = models.length
          ? `${models.slice(0, 2).join('、')}${models.length > 2 ? ` 等 ${models.length} 个` : ''}`
          : '-'
        return (
          <Space direction="vertical" size={2} style={{ width: '100%' }}>
            <TargetTags targets={targets} max={2} />
            <Tooltip title={models.length ? models.join('、') : undefined}>
              <span className="history-subline">{modelText}</span>
            </Tooltip>
          </Space>
        )
      },
    },
    {
      title: '结果摘要', key: 'result', width: 200, autoFit: false,
      render: (_: any, row: HistoryRow) => {
        const isGroup = row.type === 'group' && !!row.group
        let requests = 0
        let success = 0
        let duration = 0
        let rate: number | undefined
        let stress: RunRow | undefined
        if (isGroup) {
          for (const r of row.group!.runs) {
            requests += Number(r.summary?.total || 0)
            success += Number(r.summary?.success || 0)
            duration += Number(r.summary?.elapsedMs || r.durationMs || 0)
          }
          rate = requests > 0 ? (success / requests) * 100 : undefined
        } else {
          const r = row.run!
          requests = Number(r.summary?.total || 0)
          success = Number(r.summary?.success || 0)
          duration = Number(r.summary?.elapsedMs || r.durationMs || 0)
          rate = r.summary?.successRate
          if (r.kind === 'stress') stress = r
        }
        const rateClass = rate === undefined ? '' : rate >= 100 ? ' is-good' : rate < 60 ? ' is-bad' : ' is-warn'
        return (
          <div className="history-result">
            <span className={`history-rate${rateClass}`}>{fmtPct(rate)}</span>
            <span className="history-subinfo">{fmtInt(requests)} 请求 · {fmtDuration(duration)}</span>
            {stress && (
              <span className="history-subinfo">
                QPS {(stress.summary?.qps ?? 0).toFixed(2)} · RPM {(stress.summary?.rpm ?? 0).toFixed(2)}
              </span>
            )}
          </div>
        )
      },
    },
    {
      title: '创建时间', dataIndex: 'createdAt', width: 132, autoFit: false,
      render: (v: number) => {
        const full = fmtTime(v)
        return <span className="muted" title={full}>{full.length > 16 ? full.slice(2, 16) : full}</span>
      },
    },
    {
      title: '操作', key: 'actions', width: 110, autoFit: false,
      render: (_: any, row: HistoryRow) => {
        if (row.type === 'group') return <span className="muted">-</span>
        const r = row.run!
        const active = r.status === 'running' || r.status === 'queued'
        const canRetest = RETEST_KINDS.has(r.kind) && r.source !== 'quick_start' && !active
        return (
          <Space size={0} onClick={e => e.stopPropagation()}>
            <Button
              size="small"
              type="text"
              icon={<EyeOutlined />}
              title="查看详情"
              onClick={e => { e.stopPropagation(); navigate(`/runs/${r.id}`) }}
            />
            {canRetest && (
              <Popconfirm title="按原配置重测该测试的全部模型？" onConfirm={() => retest.mutate(r)}>
                <Button
                  size="small"
                  type="text"
                  icon={<ReloadOutlined />}
                  title="重测"
                  loading={retest.isPending && retest.variables?.id === r.id}
                  onClick={e => e.stopPropagation()}
                />
              </Popconfirm>
            )}
            <Popconfirm title="删除该测试记录？" description="结果明细将一并删除。" onConfirm={() => del.mutate(r.id)}>
              <Button
                size="small"
                type="text"
                danger
                icon={<DeleteOutlined />}
                title="删除"
                onClick={e => e.stopPropagation()}
              />
            </Popconfirm>
          </Space>
        )
      },
    },
  ], [navigate, del, retest])

  const pageEntries = shownEntries.slice((page - 1) * pageSize, page * pageSize)

  return (
    <>
      <PageHeader
        title="测试历史"
        extra={[
          <Button key="refresh" icon={<ReloadOutlined />} loading={isFetching} onClick={() => refetch()}>刷新</Button>,
        ]}
      />

      <div className="panel history-filter-panel">
        <div className="history-toolbar">
          <Segmented
            value={sourceFilter}
            onChange={v => setSourceFilter(v as SourceFilter)}
            options={[
              { value: 'all', label: '全部' },
              { value: 'batch', label: '批量测试' },
              { value: 'single', label: '单次测试' },
            ]}
          />
          <Input
            allowClear
            prefix={<SearchOutlined />}
            placeholder="搜索名称 / ID / 模型 / 上游"
            value={q}
            onChange={e => setQ(e.target.value)}
            style={{ width: 260 }}
          />
          <Select
            allowClear
            placeholder="全部项目"
            value={kind}
            onChange={v => setKind(v)}
            style={{ width: 150 }}
            options={KIND_OPTIONS}
          />
          <Select
            allowClear
            placeholder="全部状态"
            value={status}
            onChange={v => setStatus(v)}
            style={{ width: 130 }}
            options={STATUS_OPTIONS}
          />
          <Select
            value={timeRange}
            onChange={v => setTimeRange(v as TimeRange)}
            style={{ width: 120 }}
            options={TIME_OPTIONS}
          />
          {hasFilter && <Button type="link" onClick={clearFilters}>清空筛选</Button>}
        </div>
        <div className="history-summary">
          <span>共 <b>{shownEntries.length}</b> 条记录</span>
          {sourceFilter === 'all' ? (
            <>
              <span>批量 <b>{batchCount}</b></span>
              <span>单次 <b>{singleCount}</b></span>
            </>
          ) : (
            <span className="muted">全部 {entries.length} 条中筛选</span>
          )}
          <span>运行中 <b>{summaryCounts.running}</b></span>
          <span>已完成 <b>{summaryCounts.completed}</b></span>
          <span>失败 / 中断 <b>{summaryCounts.failed}</b></span>
        </div>
      </div>

      <div className="panel">
        <ScrollTable
          rowKey="key"
          size="small"
          loading={isLoading}
          dataSource={pageEntries}
          columns={columns as any}
          locale={{ emptyText: hasFilter ? '没有符合筛选条件的记录' : '暂无测试记录' }}
          expandable={{
            expandedRowKeys: expandedKeys,
            onExpandedRowsChange: keys => setExpandedKeys((keys as any[]).map(String)),
            rowExpandable: (row: HistoryRow) => row.type === 'group',
            expandedRowRender: (row: HistoryRow) => {
              if (!row.group) return null
              const nestedRows: HistoryRow[] = row.group.runs.map(r => ({
                key: r.id, type: 'run', run: r, createdAt: r.createdAt, inGroup: true,
              }))
              return (
                <div className="history-nested">
                  <ScrollTable
                    rowKey="key"
                    size="small"
                    pagination={false}
                    dataSource={nestedRows}
                    columns={columns as any}
                    onRow={(item: HistoryRow) => ({
                      onClick: () => item.run && navigate(`/runs/${item.run.id}`),
                      style: { cursor: 'pointer' },
                    })}
                  />
                </div>
              )
            },
          }}
          onRow={(row: HistoryRow) => ({
            onClick: () => {
              if (row.type === 'group') toggleGroup(row.key)
              else if (row.run) navigate(`/runs/${row.run.id}`)
            },
            style: { cursor: 'pointer' },
          })}
          pagination={{
            current: page, pageSize, total: shownEntries.length,
            showSizeChanger: true, pageSizeOptions: PAGE_SIZE_OPTIONS,
            onChange: (p, ps) => { setPage(p); setPageSize(ps) },
          }}
        />
      </div>
    </>
  )
}
