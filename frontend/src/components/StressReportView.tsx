import ScrollTable from './ScrollTable'
import { Alert, Progress, Space, Tag, Tooltip } from 'antd'
import type { Aggregate, HistBucket, Live, ModelAggregate, ModelLive, SeriesPoint } from '../types'
import { EmptyPanel, Kpi, ProtocolTag, ResponseModelCell } from './common'
import { BarChart, DonutChart, SeriesCharts } from './charts'
import { fmtCost, fmtDuration, fmtInt, fmtMs, fmtNum, fmtPct, fmtTime, statusLabel, truncate } from '../format'
import { stressPlan } from '../progress'

function statusColor(status: number) {
  if (status === 0) return '#94a3b8'
  if (status < 300) return '#16a34a'
  if (status < 400) return '#0ea5e9'
  if (status < 500) return '#d97706'
  return '#dc2626'
}

export default function StressReportView({ aggregate, models, live, config }: {
  aggregate?: Aggregate
  models?: ModelAggregate[]
  live?: Live
  config?: any
}) {
  const plan = stressPlan(config, live)
  const series: SeriesPoint[] = aggregate?.series || live?.series || []
  const hasData = !!aggregate || !!live
  if (!hasData) return <EmptyPanel text="暂无压测数据。" />

  const canceled = aggregate?.canceled ?? live?.canceled ?? 0
  const latency = aggregate?.latency || live?.latency
  const ttft = aggregate?.ttft || live?.ttft
  const tpot = aggregate?.tpot || live?.tpot
  const tokens = aggregate?.tokens || live?.tokens
  const statusCodes = aggregate?.statusCodes || live?.statusCodes || []
  const errors = aggregate?.errors || live?.errors || []
  const histogram: HistBucket[] = aggregate?.histogram || live?.histogram || []
  const modelLive: ModelLive[] = live?.models || []

  const modelRows = models && models.length ? models : modelLive.map(m => ({
    model: m.model, targetName: m.targetName, protocol: m.protocol, responseModels: m.responseModels,
    total: m.completed, success: m.success, failed: m.failed, successRate: m.successRate,
    qps: m.qps, rpm: m.rpm, latency: { avg: m.avgLatencyMs, p95: 0 }, ttft: { avg: m.ttftMs },
    tokens: { prompt: 0, completion: 0, cost: 0 },
  })) as any[]

  return (
    <div>
      <div className="kpi-grid" style={{ marginBottom: 14 }}>
        <Kpi label="取消" value={fmtInt(canceled)} />
        <Kpi label="平均延迟" value={fmtMs(latency?.avg)} />
        <Kpi label="P95 延迟" value={fmtMs(latency?.p95)} />
        <Kpi label="平均 TTFT" value={fmtMs(ttft?.avg)} />
        <Kpi label="平均 TPOT" value={fmtMs(tpot?.avg)} />
        <Kpi label="平均输出速度" value={fmtNum(tokens?.avgTokensPerSec, 1)} suffix="tok/s" />
        <Kpi label="输出 Token" value={fmtInt(tokens?.completion)} />
        <Kpi label="实际并发" value={live ? fmtInt(live.activeConcurrency) : '-'} />
        {live?.status === 'running' && plan && (
          <Kpi
            label="进度"
            value={`${plan.percent.toFixed(0)}%`}
            suffix={plan.remainingMs > 0 ? `${plan.estimated ? '预计剩' : '剩'} ${fmtDuration(plan.remainingMs)}` : undefined}
          />
        )}
      </div>

      {live && live.status === 'running' && (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 14 }}
          message={live.phase || '压测运行中'}
          description={plan ? (
            <div>
              <Progress
                percent={Number(plan.percent.toFixed(1))}
                size="small"
                status="active"
                style={{ maxWidth: 560, marginBottom: 6 }}
              />
              <Space wrap>
                <span>
                  {plan.mode === 'fixed'
                    ? `已完成 ${live.completed} / ${plan.plannedRequests || live.planned || '—'}`
                    : `已运行 ${fmtDuration(live.elapsedMs)} / ${fmtDuration(plan.plannedMs)}`}
                </span>
                {plan.remainingMs > 0 && <span>{plan.estimated ? '预计剩余' : '剩余'} {fmtDuration(plan.remainingMs)}</span>}
                <span>当前模型 {live.currentModel || '-'}</span>
                <Tag color="processing">{statusLabel(live.status)}</Tag>
              </Space>
            </div>
          ) : (
            <Space wrap><span>已完成 {live.completed} / {live.planned || '—'}</span><span>当前模型 {live.currentModel || '-'}</span><Tag color="processing">{statusLabel(live.status)}</Tag></Space>
          )}
        />
      )}

      <div style={{ marginBottom: 14 }}>
        <SeriesCharts series={series} />
      </div>

      <div className="panel" style={{ marginBottom: 14 }}>
        <div className="panel-title">模型对比</div>
        <ScrollTable
          rowKey="model"
          size="small"
          pagination={false}
          dataSource={modelRows}
          columns={[
            { title: '模型', dataIndex: 'model', width: 150, ellipsis: true, render: (v: string) => <span className="mono">{v}</span> },
            {
              title: '响应模型', width: 140,
              render: (_: any, r: any) => <ResponseModelCell requested={r.model} models={r.responseModels} />,
            },
            { title: '上游', dataIndex: 'targetName', width: 110, ellipsis: true },
            { title: '协议', dataIndex: 'protocol', width: 70, render: (v: string) => <ProtocolTag protocol={v} /> },
            { title: '请求', dataIndex: 'total', width: 56 },
            { title: '成功率', dataIndex: 'successRate', width: 74, render: (v: number) => fmtPct(v) },
            { title: '平均延迟', width: 80, render: (_: any, r: any) => fmtMs(r.latency?.avg) },
            { title: 'P95', width: 60, render: (_: any, r: any) => r.latency?.p95 ? fmtMs(r.latency.p95) : '-' },
            { title: 'TTFT', width: 60, render: (_: any, r: any) => fmtMs(r.ttft?.avg) },
            { title: 'QPS', dataIndex: 'qps', width: 54, render: (v: number) => fmtNum(v, 2) },
            { title: 'RPM', dataIndex: 'rpm', width: 60, render: (v: number) => fmtNum(v, 2) },
            { title: 'Prompt', width: 56, render: (_: any, r: any) => fmtInt(r.tokens?.prompt) },
            { title: 'Completion', width: 70, render: (_: any, r: any) => fmtInt(r.tokens?.completion) },
            { title: '成本', width: 60, render: (_: any, r: any) => fmtCost(r.tokens?.cost) },
          ] as any}
        />
      </div>

      <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(340px, 1fr))', gap: 14, marginBottom: 14 }}>
        <div className="panel">
          <div className="panel-title">状态码分布</div>
          <DonutChart
            title=""
            height={230}
            data={statusCodes.map(s => ({ name: s.status === 0 ? '网络/无响应' : `HTTP ${s.status}`, value: s.count, color: statusColor(s.status) }))}
          />
        </div>
        <div className="panel">
          <div className="panel-title">延迟直方图</div>
          {histogram.length ? (
            <BarChart title="" categories={histogram.map(b => b.label)} series={[{ name: '请求数', data: histogram.map(b => b.count), color: '#7c3aed' }]} height={230} />
          ) : <span className="muted">暂无数据</span>}
        </div>
      </div>

      <div className="panel" style={{ marginBottom: 14 }}>
        <div className="panel-title">错误分组</div>
        {errors.length ? (
          <ScrollTable
            rowKey={(r, i) => `${r.count}-${i}`}
            size="small"
            dataSource={errors}
            pagination={false}
            columns={[
              { title: '次数', dataIndex: 'count', width: 80 },
              { title: '状态码', dataIndex: 'statuses', width: 150, render: (v: number[]) => (v || []).map(s => <Tag key={s} color={s === 200 ? 'orange' : 'red'}>{s === 0 ? '网络' : s}</Tag>) },
              { title: '模型', dataIndex: 'models', width: 180, render: (v: string[]) => <Space size={[4, 4]} wrap>{(v || []).map(m => <Tag key={m}>{m}</Tag>)}</Space> },
              { title: '消息', dataIndex: 'message', width: 420, autoFit: false, render: (v: string) => <Tooltip title={v}><span className="small-mono">{truncate(v, 160)}</span></Tooltip> },
            ] as any}
          />
        ) : <span className="muted">无错误</span>}
      </div>

      {!!live?.recent?.length && (
        <div className="panel">
          <div className="panel-title">最近请求</div>
          <ScrollTable
            rowKey="index"
            size="small"
            pagination={false}
            dataSource={live.recent}
            columns={[
              { title: '模型', dataIndex: 'model', width: 170, ellipsis: true },
              {
                title: '响应模型', width: 170,
                render: (_: any, r: any) => <ResponseModelCell requested={r.model} models={[r.responseModel]} />,
              },
              {
                title: '状态', width: 100,
                render: (_: any, r: any) => {
                  const color = r.status === 0 ? 'default' : (r.status < 200 || r.status >= 300 ? 'red' : (r.ok ? 'green' : 'orange'))
                  return <Tag color={color}>{r.status === 0 ? '网络' : r.status}</Tag>
                },
              },
              { title: '延迟', width: 90, render: (_: any, r: any) => fmtMs(r.latencyMs) },
              { title: 'TTFT', width: 90, render: (_: any, r: any) => fmtMs(r.ttftMs) },
              { title: 'Token', width: 100, render: (_: any, r: any) => `${r.promptTokens}/${r.completionTokens}` },
              { title: '开始', width: 100, render: (_: any, r: any) => fmtTime(r.startedAt) },
              { title: '错误/预览', width: 350, autoFit: false, render: (_: any, r: any) => r.ok ? <span className="muted">{truncate(r.outputPreview, 80)}</span> : <span style={{ color: '#dc2626' }}>{truncate(r.errorMessage, 100)}</span> },
            ] as any}
          />
        </div>
      )}
    </div>
  )
}
