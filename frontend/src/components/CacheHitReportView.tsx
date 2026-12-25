import ScrollTable from './ScrollTable'
import { useState } from 'react'
import { Alert, Space, Switch, Tag, Tooltip } from 'antd'
import type { CacheHitReport, CacheHitRequest, CacheHitStatus, Live } from '../types'
import { fmtCost, fmtDuration, fmtInt, fmtMs, fmtPct, fmtTime } from '../format'
import { EmptyPanel, Kpi, NotesCollapse } from './common'

const statusColor: Record<CacheHitStatus, string> = { hit: 'green', miss: 'gold', error: 'red' }
const statusText: Record<CacheHitStatus, string> = { hit: '命中', miss: '未命中', error: '失败' }

function StatusTag({ status }: { status: CacheHitStatus }) {
  return <Tag color={statusColor[status] || 'default'}>{statusText[status] || status}</Tag>
}

function RegionTags({ regions }: { regions?: Record<string, number> }) {
  const entries = Object.entries(regions || {}).sort((a, b) => b[1] - a[1])
  if (!entries.length) return <span className="muted">-</span>
  return (
    <Space size={4} wrap>
      {entries.map(([region, count]) => <Tag key={region} color="magenta">{region} ×{count}</Tag>)}
    </Space>
  )
}

function livePanel(live: Live) {
  return (
    <div>
      <div className="kpi-grid" style={{ marginBottom: 14 }}>
        <Kpi label="已完成" value={fmtInt(live.completed)} />
        <Kpi label="成功" value={fmtInt(live.success)} color="#16a34a" />
        <Kpi label="失败" value={fmtInt(live.failed)} color={live.failed ? '#dc2626' : undefined} />
        <Kpi label="QPS" value={(live.qps || 0).toFixed(2)} />
        <Kpi label="当前模型" value={live.currentModel || '-'} />
        <Kpi label="耗时" value={fmtDuration(live.elapsedMs)} />
      </div>
      <EmptyPanel text="运行中" />
    </div>
  )
}

export default function CacheHitReportView({ report, live }: { report?: CacheHitReport; live?: Live }) {
  const [showWarmup, setShowWarmup] = useState(false)
  if (!report) return live ? livePanel(live) : <EmptyPanel text="等待数据" />

  const s = report.summary
  const requests: CacheHitRequest[] = showWarmup ? (report.requests || []) : (report.requests || []).filter(r => !r.warmup)

  return (
    <div>
      <div className="kpi-grid" style={{ marginBottom: 14 }}>
        <Kpi label="模型数" value={fmtInt(s.models)} />
        <Kpi label="实测 / 计划" value={`${fmtInt(s.requests)} / ${fmtInt(s.planned)}`} />
        <Kpi
          label="命中率"
          value={s.succeeded ? fmtPct(s.hitRate) : '-'}
          color={!s.succeeded ? undefined : s.hitRate >= 80 ? '#16a34a' : s.hitRate >= 50 ? '#d97706' : '#dc2626'}
        />
        <Kpi label="缓存 Token 占比" value={s.succeeded ? fmtPct(s.cacheRate) : '-'} />
        <Kpi label="输入 / 缓存" value={`${fmtInt(s.inputTokens)} / ${fmtInt(s.cachedTokens)}`} />
        <Kpi label="平均耗时" value={fmtDuration(s.avgLatencyMs)} />
        <Kpi label="失败" value={fmtInt(s.failed)} color={s.failed ? '#dc2626' : undefined} />
        <Kpi label="成本" value={fmtCost(s.cost)} />
        <Kpi label="预热" value={fmtInt(s.warmups)} />
      </div>

      <Space wrap style={{ marginBottom: 12 }}>
        <RegionTags regions={s.regions} />
      </Space>

      {!!s.failed && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 12 }}
          message={`${s.failed} 条实测请求失败，未计入命中率与缓存占比分母`}
        />
      )}

      <div className="panel">
        <div className="panel-title">模型汇总</div>
        <ScrollTable
          size="small"
          rowKey={r => `${r.targetId}:${r.model}`}
          pagination={false}
          dataSource={report.models || []}
          scroll={{ x: 1320 }}
          columns={[
            { title: '上游', dataIndex: 'targetName', width: 160 },
            { title: '模型', dataIndex: 'model', width: 190, render: (v: string) => <span className="small-mono">{v}</span> },
            { title: '请求', dataIndex: 'requests', width: 80, align: 'right' as const },
            {
              title: '成功 / 失败', width: 110, align: 'right' as const,
              render: (_: any, r: any) => <span><span style={{ color: '#16a34a' }}>{r.succeeded}</span> / <span style={{ color: r.failed ? '#dc2626' : undefined }}>{r.failed}</span></span>,
            },
            {
              title: '命中率', dataIndex: 'hitRate', width: 90, align: 'right' as const,
              render: (v: number, r: any) => r.succeeded
                ? <span style={{ color: v >= 80 ? '#16a34a' : v >= 50 ? '#d97706' : '#dc2626' }}>{fmtPct(v)}</span>
                : <span className="muted">-</span>,
            },
            {
              title: '缓存占比', dataIndex: 'cacheRate', width: 95, align: 'right' as const,
              render: (v: number, r: any) => r.succeeded ? fmtPct(v) : <span className="muted">-</span>,
            },
            {
              title: '输入 / 缓存 Token', width: 160, align: 'right' as const,
              render: (_: any, r: any) => `${fmtInt(r.inputTokens)} / ${fmtInt(r.cachedTokens)}`,
            },
            { title: '平均耗时', dataIndex: 'avgLatencyMs', width: 105, align: 'right' as const, render: (v: number) => fmtMs(v) },
            { title: 'Region', width: 220, render: (_: any, r: any) => <RegionTags regions={r.regions} /> },
            {
              title: '错误', dataIndex: 'error', width: 260,
              render: (v: string) => v ? <Tooltip title={v}><span style={{ color: '#dc2626' }}>{v.length > 60 ? `${v.slice(0, 60)}…` : v}</span></Tooltip> : <span className="muted">-</span>,
            },
          ]}
        />
      </div>

      <div className="panel">
        <div className="panel-title" style={{ justifyContent: 'space-between', alignItems: 'center' }}>
          <span>请求明细</span>
          <Space size={6}>
            <Switch size="small" checked={showWarmup} onChange={setShowWarmup} />
            <span>显示预热</span>
          </Space>
        </div>
        <ScrollTable
          size="small"
          rowKey="index"
          dataSource={requests}
          scroll={{ x: 1500 }}
          pagination={{ pageSize: 50, showSizeChanger: true, pageSizeOptions: ['20', '50', '100', '200'] }}
          columns={[
            { title: '#', dataIndex: 'index', width: 60, align: 'right' as const },
            { title: '时间', dataIndex: 'requestTime', width: 165, render: (v: number) => <span className="muted">{fmtTime(v)}</span> },
            { title: '上游', dataIndex: 'targetName', width: 140 },
            { title: '模型', dataIndex: 'model', width: 180, render: (v: string) => <span className="small-mono">{v}</span> },
            { title: '类型', dataIndex: 'warmup', width: 75, render: (v: boolean) => v ? <Tag>预热</Tag> : <span className="muted">实测</span> },
            { title: '状态', dataIndex: 'status', width: 85, render: (v: CacheHitStatus) => <StatusTag status={v} /> },
            { title: 'HTTP', dataIndex: 'httpStatus', width: 70, align: 'right' as const },
            {
              title: '输入 / 缓存 Token', width: 150, align: 'right' as const,
              render: (_: any, r: CacheHitRequest) => `${fmtInt(r.promptTokens)} / ${fmtInt(r.cachedTokens)}`,
            },
            { title: '占比', dataIndex: 'cacheRatio', width: 75, align: 'right' as const, render: (v: number) => fmtPct(v) },
            { title: '延迟', dataIndex: 'latencyMs', width: 80, align: 'right' as const, render: (v: number) => fmtMs(v) },
            {
              title: 'Region', dataIndex: 'region', width: 120,
              render: (v: string, r: CacheHitRequest) => v && v !== '-'
                ? <Tooltip title={r.regionHeader ? `来源头：${r.regionHeader}` : ''}><Tag color="magenta">{v}</Tag></Tooltip>
                : <span className="muted">-</span>,
            },
            { title: '请求 ID', dataIndex: 'requestId', width: 190, render: (v: string) => v ? <span className="small-mono">{v}</span> : <span className="muted">-</span> },
            {
              title: '错误', dataIndex: 'error', width: 240,
              render: (v: string) => v ? <Tooltip title={v}><span style={{ color: '#dc2626' }}>{v.length > 60 ? `${v.slice(0, 60)}…` : v}</span></Tooltip> : <span className="muted">-</span>,
            },
          ]}
        />
      </div>

      <NotesCollapse notes={report.notes} title="判定口径" />
    </div>
  )
}
