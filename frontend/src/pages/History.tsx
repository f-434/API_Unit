import ScrollTable from '../components/ScrollTable'
import { DEFAULT_PAGE_SIZE, PAGE_SIZE_OPTIONS } from '../pagination'
import { useEffect, useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Button, Popconfirm, Select, Space, Tag, message } from 'antd'
import { DeleteOutlined, EyeOutlined, ReloadOutlined } from '@ant-design/icons'
import { api } from '../api'
import type { Kind, RunRow, TargetRef } from '../types'
import { KindTag, PageHeader, StatusTag, TargetTags } from '../components/common'
import { fmtDuration, fmtPct, fmtTime, kindLabel } from '../format'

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
}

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

export default function History() {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const [kind, setKind] = useState<string>()
  const [status, setStatus] = useState<string>()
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

  useEffect(() => {
    setExpandedKeys([])
    setPage(1)
  }, [kind, status])

  const entries = useMemo<HistoryRow[]>(() => {
    const runs = (data?.items || []) as RunRow[]
    const out: HistoryRow[] = []
    const groups = new Map<string, QuickGroup>()
    for (const run of runs) {
      if (run.source === 'quick_start' && run.batchId) {
        let g = groups.get(run.batchId)
        if (!g) {
          g = {
            batchId: run.batchId,
            batchName: run.batchName || `快速测试 · ${run.batchId}`,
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
  }, [data])

  useEffect(() => {
    const maxPage = Math.max(1, Math.ceil(entries.length / pageSize))
    if (page > maxPage) setPage(maxPage)
  }, [entries.length, page, pageSize])

  const toggleGroup = (key: string) => {
    setExpandedKeys(prev => prev.includes(key) ? prev.filter(k => k !== key) : [...prev, key])
  }

  const sourceTag = (r: RunRow) => r.source === 'quick_start'
    ? <Tag color="blue" style={{ marginInlineEnd: 0 }}>快速开始</Tag>
    : <Tag style={{ marginInlineEnd: 0 }}>普通测试</Tag>

  const columns = useMemo(() => [
    {
      title: '测试名称 / ID', key: 'identity', width: 250,
      render: (_: any, row: HistoryRow) => {
        if (row.type === 'group' && row.group) {
          return (
            <Space direction="vertical" size={0}>
              <b>{row.group.batchName}</b>
              <span className="small-mono muted">{row.group.batchId} · {row.group.runs.length} 个项目</span>
            </Space>
          )
        }
        const r = row.run!
        return <span className="small-mono">{r.id}</span>
      },
    },
    {
      title: '测试类型', key: 'source', width: 110,
      render: (_: any, row: HistoryRow) => row.type === 'group'
        ? <Tag color="blue" style={{ marginInlineEnd: 0 }}>快速开始</Tag>
        : sourceTag(row.run!),
    },
    {
      title: '测试项目', key: 'kind', width: 160,
      render: (_: any, row: HistoryRow) => row.type === 'group' && row.group
        ? <Space size={4} wrap>{uniqueKinds(row.group.runs).map(k => <Tag key={k}>{kindLabel(k)}</Tag>)}</Space>
        : <KindTag kind={row.run!.kind} />,
    },
    {
      title: '上游', key: 'targets', width: 200,
      render: (_: any, row: HistoryRow) => <TargetTags targets={row.type === 'group' && row.group ? uniqueTargets(row.group.runs) : (row.run!.summary?.targets || [])} />,
    },
    {
      title: '状态', key: 'status', width: 95,
      render: (_: any, row: HistoryRow) => row.type === 'group' && row.group
        ? <StatusTag status={quickGroupStatus(row.group.runs)} />
        : <StatusTag status={row.run!.status} />,
    },
    {
      title: '模型', key: 'models', width: 220,
      render: (_: any, row: HistoryRow) => {
        const models = row.type === 'group' && row.group ? uniqueModels(row.group.runs) : (row.run!.summary?.models || [])
        return <>{models.slice(0, 3).map(m => <Tag key={m}>{m}</Tag>)}{models.length > 3 && <span className="muted">等 {models.length} 个</span>}</>
      },
    },
    {
      title: '请求', key: 'total', width: 85,
      render: (_: any, row: HistoryRow) => row.type === 'group' && row.group
        ? row.group.runs.reduce((n, r) => n + Number(r.summary?.total || 0), 0)
        : (row.run!.summary?.total ?? 0),
    },
    {
      title: '成功率', key: 'successRate', width: 95,
      render: (_: any, row: HistoryRow) => {
        if (row.type === 'group' && row.group) {
          let total = 0
          let success = 0
          for (const r of row.group.runs) {
            total += Number(r.summary?.total || 0)
            success += Number(r.summary?.success || 0)
          }
          return fmtPct(total > 0 ? (success / total) * 100 : undefined)
        }
        return fmtPct(row.run!.summary?.successRate)
      },
    },
    {
      title: 'QPS / ASR', key: 'qps', width: 100,
      render: (_: any, row: HistoryRow) => {
        if (row.type === 'group') return '-'
        const r = row.run!
        return r.kind === 'injection' ? fmtPct(r.summary?.asr) : (r.summary?.qps ?? 0).toFixed(2)
      },
    },
    {
      title: 'RPM', key: 'rpm', width: 85,
      render: (_: any, row: HistoryRow) => {
        if (row.type === 'group') return '-'
        return row.run!.kind === 'stress' ? (row.run!.summary?.rpm ?? 0).toFixed(2) : '-'
      },
    },
    {
      title: '耗时', key: 'duration', width: 100,
      render: (_: any, row: HistoryRow) => {
        if (row.type === 'group' && row.group) {
          return fmtDuration(row.group.runs.reduce((n, r) => n + Number(r.summary?.elapsedMs || r.durationMs || 0), 0))
        }
        return fmtDuration(row.run!.summary?.elapsedMs || row.run!.durationMs)
      },
    },
    {
      title: '创建时间', dataIndex: 'createdAt', width: 170,
      render: (v: number) => <span className="muted">{fmtTime(v)}</span>,
    },
    {
      title: '操作', key: 'actions', width: 130,
      render: (_: any, row: HistoryRow) => {
        if (row.type === 'group' && row.group) {
          const open = expandedKeys.includes(row.key)
          return (
            <Button size="small" type="link" onClick={e => { e.stopPropagation(); toggleGroup(row.key) }}>
              {open ? '收起' : '展开'}
            </Button>
          )
        }
        const r = row.run!
        return (
          <Space size={2}>
            <Button size="small" type="text" icon={<EyeOutlined />} onClick={e => { e.stopPropagation(); navigate(`/runs/${r.id}`) }} />
            <Popconfirm title="删除该测试记录？" description="结果明细与请求快照将一并删除。" onConfirm={() => del.mutate(r.id)}>
              <Button size="small" type="text" danger icon={<DeleteOutlined />} onClick={e => e.stopPropagation()} />
            </Popconfirm>
          </Space>
        )
      },
    },
  ], [expandedKeys, navigate, del])

  const nestedColumns = useMemo(() => columns.filter(c => c.key !== 'source'), [columns])
  const pageEntries = entries.slice((page - 1) * pageSize, page * pageSize)

  return (
    <>
      <PageHeader
        title="测试历史"
        extra={[
          <Select key="kind" allowClear placeholder="全部项目" value={kind} onChange={v => { setKind(v); setPage(1) }} style={{ width: 160 }}
            options={[
              { value: 'stress', label: '并发压测' },
              { value: 'cache_hit', label: '缓存命中' },
              { value: 'token_audit', label: 'Token 审计' },
              { value: 'request_diff', label: '请求差异审计' },
              { value: 'injection', label: '提示词注入' },
              { value: 'authenticity', label: '模型真实性' },
              { value: 'image_detection', label: '生图检测' },
              { value: 'claude_signature', label: 'signature 签名核验' },
            ]} />,
          <Select key="status" allowClear placeholder="全部状态" value={status} onChange={v => { setStatus(v); setPage(1) }} style={{ width: 130 }}
            options={['running', 'completed', 'stopped', 'failed', 'interrupted'].map(s => ({ value: s, label: s }))} />,
          <Button key="refresh" icon={<ReloadOutlined />} loading={isFetching} onClick={() => refetch()}>刷新</Button>,
        ]}
      />
      <div className="panel">
        <ScrollTable
          rowKey="key"
          size="small"
          loading={isLoading}
          dataSource={pageEntries}
          columns={columns as any}
          scroll={{ x: 1780 }}
          expandable={{
            expandedRowKeys: expandedKeys,
            onExpandedRowsChange: keys => setExpandedKeys((keys as any[]).map(String)),
            rowExpandable: (row: HistoryRow) => row.type === 'group',
            expandedRowRender: (row: HistoryRow) => {
              if (!row.group) return null
              const nestedRows: HistoryRow[] = row.group.runs.map(r => ({
                key: r.id, type: 'run', run: r, createdAt: r.createdAt,
              }))
              return (
                <div style={{ padding: '4px 0 8px' }}>
                  <ScrollTable
                    rowKey="key"
                    size="small"
                    pagination={false}
                    dataSource={nestedRows}
                    columns={nestedColumns as any}
                    scroll={{ x: 1620 }}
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
            current: page, pageSize, total: entries.length,
            showSizeChanger: true, pageSizeOptions: PAGE_SIZE_OPTIONS,
            onChange: (p, ps) => { setPage(p); setPageSize(ps) },
          }}
        />
      </div>
    </>
  )
}
