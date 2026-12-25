import ScrollTable from '../components/ScrollTable'
import { DEFAULT_PAGE_SIZE, PAGE_SIZE_OPTIONS } from '../pagination'
import { useEffect, useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Button, Input, Popconfirm, Segmented, Select, Space, Tag, Tooltip, message } from 'antd'
import { DeleteOutlined, EyeOutlined, ReloadOutlined, SearchOutlined } from '@ant-design/icons'
import { api } from '../api'
import type { RunRow } from '../types'
import { KindTag, PageHeader, StatusTag, TargetTags } from '../components/common'
import { fmtDuration, fmtInt, fmtPct, fmtTime, kindLabel } from '../format'
import { useModuleRegistry } from '../moduleCatalog'

type SourceFilter = 'all' | 'batch' | 'single'
type TimeRange = 'all' | 'today' | '7d' | '30d'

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
  const { items: moduleItems } = useModuleRegistry()
  const [kind, setKind] = useState<string>()
  const [status, setStatus] = useState<string>()
  const [sourceFilter, setSourceFilter] = useState<SourceFilter>('all')
  const [q, setQ] = useState('')
  const [timeRange, setTimeRange] = useState<TimeRange>('all')
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(DEFAULT_PAGE_SIZE)
  const { data, isLoading, refetch, isFetching } = useQuery({
    queryKey: ['runs', kind, status],
    queryFn: async () => {
      // 后端单页上限 500；逐页拉取完整历史，避免截断更早记录。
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

  // 当前注册模块 + 历史记录里仍存在的已下线类型，保证旧记录也能筛选。
  const kindOptions = useMemo(() => {
    const opts = moduleItems.map(item => ({ value: item.kind as string, label: item.title }))
    const seen = new Set(opts.map(o => o.value))
    for (const run of (data?.items || []) as RunRow[]) {
      if (!seen.has(run.kind)) {
        seen.add(run.kind)
        opts.push({ value: run.kind, label: kindLabel(run.kind) })
      }
    }
    return opts
  }, [moduleItems, data])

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
    setPage(1)
  }, [kind, status, sourceFilter, q, timeRange])

  const baseRuns = useMemo(() => {
    const raw = (data?.items || []) as RunRow[]
    const cutoff = timeCutoff(timeRange, Date.now())
    const kw = q.trim().toLowerCase()
    return raw
      .filter(run => {
        if (cutoff && run.createdAt < cutoff) return false
        if (!kw) return true
        const parts: (string | undefined)[] = [
          run.id, run.batchId, run.batchName, run.kind, kindLabel(run.kind),
        ]
        for (const t of run.summary?.targets || []) parts.push(t.id, t.name)
        for (const m of run.summary?.models || []) parts.push(m)
        return parts.some(v => !!v && String(v).toLowerCase().includes(kw))
      })
      .sort((a, b) => b.createdAt - a.createdAt)
  }, [data, q, timeRange])

  const batchCount = useMemo(() => baseRuns.filter(r => r.source === 'quick_start').length, [baseRuns])
  const singleCount = baseRuns.length - batchCount
  const filteredRuns = useMemo(() => {
    if (sourceFilter === 'batch') return baseRuns.filter(r => r.source === 'quick_start')
    if (sourceFilter === 'single') return baseRuns.filter(r => r.source !== 'quick_start')
    return baseRuns
  }, [baseRuns, sourceFilter])

  const summaryCounts = useMemo(() => {
    let running = 0
    let completed = 0
    let failed = 0
    for (const r of filteredRuns) {
      if (r.status === 'running' || r.status === 'queued') running++
      else if (r.status === 'completed') completed++
      else if (r.status === 'failed' || r.status === 'interrupted') failed++
    }
    return { running, completed, failed }
  }, [filteredRuns])

  useEffect(() => {
    const maxPage = Math.max(1, Math.ceil(filteredRuns.length / pageSize))
    if (page > maxPage) setPage(maxPage)
  }, [filteredRuns.length, page, pageSize])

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
      title: '名称', key: 'identity', width: 260, autoFit: false,
      render: (_: any, r: RunRow) => {
        const isBatch = r.source === 'quick_start'
        const displayName = isBatch ? (r.batchName || '快速测试') : r.id
        const title = r.batchId ? `${r.batchName || '快速测试'} · ${r.batchId}` : r.id
        return (
          <div className="history-cell-title" style={{ minWidth: 0 }}>
            <span
              className={`history-name${isBatch ? '' : ' small-mono'}`}
              title={title}
              style={{ fontWeight: 500 }}
            >
              {displayName}
            </span>
            {isBatch && <Tag color="blue" style={{ marginInlineEnd: 0 }}>快速</Tag>}
          </div>
        )
      },
    },
    {
      title: '测试项目 / 状态', key: 'kind', width: 190, autoFit: false,
      render: (_: any, r: RunRow) => (
        <Space size={[4, 4]} wrap>
          <KindTag kind={r.kind} />
          <StatusTag status={r.status} />
        </Space>
      ),
    },
    {
      title: '上游 / 模型', key: 'targets', width: 220, autoFit: false,
      render: (_: any, r: RunRow) => {
        const targets = r.summary?.targets || []
        const models = r.summary?.models || []
        const modelText = models.length
          ? `${models.slice(0, 2).join('、')}${models.length > 2 ? ` 等 ${models.length} 个` : ''}`
          : '-'
        const isBatch = r.source === 'quick_start'
        return (
          <Space direction="vertical" size={2} style={{ width: '100%' }}>
            {!isBatch && <TargetTags targets={targets} max={2} />}
            <Tooltip title={models.length ? models.join('、') : undefined}>
              <span className="history-subline">{modelText}</span>
            </Tooltip>
          </Space>
        )
      },
    },
    {
      title: '结果摘要', key: 'result', width: 200, autoFit: false,
      render: (_: any, r: RunRow) => {
        const requests = Number(r.summary?.total || 0)
        const duration = Number(r.summary?.elapsedMs || r.durationMs || 0)
        const rate = r.summary?.successRate
        const rateClass = rate === undefined ? '' : rate >= 100 ? ' is-good' : rate < 60 ? ' is-bad' : ' is-warn'
        return (
          <div className="history-result">
            <span className={`history-rate${rateClass}`}>{fmtPct(rate)}</span>
            <span className="history-subinfo">{fmtInt(requests)} 请求 · {fmtDuration(duration)}</span>
            {r.kind === 'stress' && (
              <span className="history-subinfo">
                QPS {(r.summary?.qps ?? 0).toFixed(2)} · RPM {(r.summary?.rpm ?? 0).toFixed(2)}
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
      render: (_: any, r: RunRow) => {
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

  const pageEntries = filteredRuns.slice((page - 1) * pageSize, page * pageSize)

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
              { value: 'batch', label: '快速测试' },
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
            options={kindOptions}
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
          <span>共 <b>{filteredRuns.length}</b> 条记录</span>
          {sourceFilter === 'all' ? (
            <>
              <span>快速 <b>{batchCount}</b></span>
              <span>单次 <b>{singleCount}</b></span>
            </>
          ) : (
            <span className="muted">全部 {baseRuns.length} 条中筛选</span>
          )}
          <span>运行中 <b>{summaryCounts.running}</b></span>
          <span>已完成 <b>{summaryCounts.completed}</b></span>
          <span>失败 / 中断 <b>{summaryCounts.failed}</b></span>
        </div>
      </div>

      <div className="panel">
        <ScrollTable
          rowKey="id"
          size="small"
          loading={isLoading}
          dataSource={pageEntries}
          columns={columns as any}
          locale={{ emptyText: hasFilter ? '没有符合筛选条件的记录' : '暂无测试记录' }}
          onRow={(r: RunRow) => ({
            onClick: () => navigate(`/runs/${r.id}`),
            style: { cursor: 'pointer' },
          })}
          pagination={{
            current: page, pageSize, total: filteredRuns.length,
            showSizeChanger: true, pageSizeOptions: PAGE_SIZE_OPTIONS,
            onChange: (p, ps) => { setPage(p); setPageSize(ps) },
          }}
        />
      </div>
    </>
  )
}
