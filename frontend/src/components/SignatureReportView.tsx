import ScrollTable from './ScrollTable'
import { Alert, Descriptions, Space, Tag, Tooltip } from 'antd'
import type {
  Live, SignatureCheck, SignatureReport, SignatureRequest, SignatureVerdict,
} from '../types'
import { fmtCost, fmtDuration, fmtInt, fmtMs, fmtShortId, fmtTime } from '../format'
import {
  addSignatureTimeToSummary, emptySignatureTimeSummary, formatUtc8, signatureTimeInfo,
  summarizeSignatureTime, timestampAbsText, timestampDiffText, timestampStatusColor, timestampStatusText,
} from '../signatureTime'
import type { SignatureTimeSummary } from '../signatureTime'
import { CopyButton, EmptyPanel, EvidenceText, Kpi, NotesCollapse } from './common'
import { SignatureDetails, layoutText } from './SignatureDetails'

const verdictColor: Record<SignatureVerdict, string> = {
  pass: 'green',
  suspicious: 'gold',
  inconclusive: 'default',
  error: 'red',
}

const verdictText: Record<SignatureVerdict, string> = {
  pass: '通过',
  suspicious: '可疑',
  inconclusive: '证据不足',
  error: '执行错误',
}

const checkColor: Record<string, string> = { pass: 'green', fail: 'red', warn: 'gold', na: 'default' }
const checkText: Record<string, string> = { pass: '通过', fail: '失败', warn: '警告', na: 'N/A' }

function VerdictTag({ verdict }: { verdict: SignatureVerdict }) {
  return <Tag color={verdictColor[verdict] || 'default'}>{verdictText[verdict] || verdict}</Tag>
}

function CheckTag({ check }: { check: SignatureCheck }) {
  return <Tag color={checkColor[check.status] || 'default'}>{checkText[check.status] || check.status}</Tag>
}

function RequestId({ value }: { value?: string }) {
  if (!value) return <span className="muted">-</span>
  return (
    <Tooltip title={value}>
      <span className="small-mono" style={{ display: 'inline-block', maxWidth: 180, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', verticalAlign: 'bottom' }}>
        {value}
      </span>
    </Tooltip>
  )
}

function blockSummary(req: SignatureRequest) {
  const counts = new Map<string, number>()
  for (const b of req.blocks || []) counts.set(b.type, (counts.get(b.type) || 0) + 1)
  if (!counts.size) return <span className="muted">-</span>
  return (
    <Space size={4} wrap>
      {Array.from(counts.entries()).map(([type, n]) => (
        <Tag key={type} color={type === 'thinking' ? 'geekblue' : type === 'redacted_thinking' ? 'purple' : undefined}>
          {type}{n > 1 ? `×${n}` : ''}
        </Tag>
      ))}
    </Space>
  )
}

function parsedSummary(req: SignatureRequest) {
  const parsed = (req.signatures || []).filter(s => !s.opaque && !s.parseError)
  if (!parsed.length) {
    if ((req.signatures || []).some(s => s.opaque)) return <Tag color="purple">redacted（不透明）</Tag>
    return <span className="muted">-</span>
  }
  return (
    <Space size={4} wrap>
      {parsed.slice(0, 2).map((s, i) => (
        <Space key={i} size={4} wrap>
          <Tag color={s.layout === 'full' ? 'green' : s.layout === 'minimal' ? 'gold' : 'default'}>
            {layoutText[s.layout] || s.layout}
          </Tag>
          {s.embeddedBlockType && <Tag>{s.embeddedBlockType}</Tag>}
          {s.model && <span className="small-mono">{s.model}</span>}
        </Space>
      ))}
      {parsed.length > 2 && <Tag>+{parsed.length - 2}</Tag>}
    </Space>
  )
}

function RequestDetail({ req }: { req: SignatureRequest }) {
  const usage = req.usage || { inputTokens: 0, outputTokens: 0, totalTokens: 0, cacheReadTokens: 0, cacheWriteTokens: 0 }
  const ts = signatureTimeInfo(req)
  return (
    // 展开行位于横向可滚动的宽表内，限制宽度避免描述列表被撑到 1900px 后裁切。
    <div style={{ maxWidth: 'calc(100vw - 340px)' }}>
      <div style={{ border: '1px solid #e5e6eb', borderRadius: 10, padding: '10px 12px', marginBottom: 12, background: '#fafbfc' }}>
        <Space wrap size={[18, 6]}>
          <Space size={6}>
            <b>签名时间</b>
            <Tag color={timestampStatusColor(ts.status)}>{timestampStatusText(ts.status)}</Tag>
          </Space>
          <span>签名（UTC+8）：{ts.present ? <b className="small-mono">{ts.signedAt || '-'}</b> : <span className="muted">-</span>}</span>
          <span>请求（UTC+8）：{formatUtc8(req.requestTime)}</span>
          <span>差异：{ts.present ? <b className="small-mono">{timestampDiffText(ts.deltaMs)}</b> : <span className="muted">-</span>}</span>
        </Space>
      </div>
      <Descriptions size="small" bordered column={2} style={{ marginBottom: 12 }}>
        <Descriptions.Item label="请求 ID" span={2}>
          <Space size={6}>
            <span className="small-mono">{req.requestId || '-'}</span>
            {req.requestId && <CopyButton text={req.requestId} />}
          </Space>
        </Descriptions.Item>
        <Descriptions.Item label="响应 ID"><span className="small-mono">{req.responseId || '-'}</span></Descriptions.Item>
        <Descriptions.Item label="HTTP / 延迟">
          <Tag color={req.httpStatus >= 200 && req.httpStatus < 300 ? 'green' : 'red'}>{req.httpStatus || '无响应'}</Tag>
          {fmtMs(req.latencyMs)}
        </Descriptions.Item>
        <Descriptions.Item label="请求时间">{fmtTime(req.requestTime)}</Descriptions.Item>
        <Descriptions.Item label="尝试次数">{req.attempts}</Descriptions.Item>
        <Descriptions.Item label="响应模型">
          {req.responseModel ? <span className="small-mono">{req.responseModel}</span> : '-'}
        </Descriptions.Item>
        <Descriptions.Item label="结束原因">{req.stopReason || '-'}</Descriptions.Item>
        <Descriptions.Item label="输入 / 输出 Token">{fmtInt(usage.inputTokens)} / {fmtInt(usage.outputTokens)}</Descriptions.Item>
        <Descriptions.Item label="缓存读 / 写">{fmtInt(usage.cacheReadTokens)} / {fmtInt(usage.cacheWriteTokens)}</Descriptions.Item>
        <Descriptions.Item label="成本">{fmtCost(req.cost)}</Descriptions.Item>
        <Descriptions.Item label="目标">{req.targetName || '-'}</Descriptions.Item>
      </Descriptions>

      {req.error && <Alert type="error" showIcon style={{ marginBottom: 12 }} message={req.error} />}
      {req.duplicate && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 12 }}
          message="签名与另一条请求完全相同"
          description="不同提示词返回同一个签名，通常意味着缓存回放或固定响应。"
        />
      )}

      <div className="panel-title" style={{ marginBottom: 8 }}>检查项</div>
      <ScrollTable
        size="small"
        rowKey="id"
        pagination={false}
        dataSource={req.checks || []}
        columns={[
          { title: '检查', dataIndex: 'name', width: 150 },
          { title: '结果', dataIndex: 'status', width: 90, render: (v: string, c: SignatureCheck) => <CheckTag check={c} /> },
          { title: '证据', dataIndex: 'evidence', render: (v: string) => v ? <EvidenceText text={v} className="small-mono" plain /> : <span className="muted">-</span> },
        ]}
      />

      <div className="panel-title" style={{ margin: '14px 0 8px' }}>签名解析</div>
      {(req.signatures || []).length === 0
        ? <EmptyPanel text="本次没有签名块" />
        : (req.signatures || []).map((s, i) => <SignatureDetails key={i} sig={s} index={i} />)}
    </div>
  )
}

function Running({ live }: { live?: Live }) {
  const extra = live?.extra || {}
  const total = Number(extra.claudeSignatureTotal || live?.planned || 0)
  const done = Number(extra.claudeSignatureDone || live?.completed || 0)
  return (
    <>
      <div className="kpi-grid" style={{ marginBottom: 14 }}>
        <Kpi label="进度" value={`${done} / ${total}`} />
        <Kpi label="当前模型" value={live?.currentModel || '-'} />
      </div>
      <EmptyPanel text="测试运行中，完成后显示逐条签名解析结果。" />
    </>
  )
}

export default function SignatureReportView({ report, live }: { report?: SignatureReport; live?: Live }) {
  if (!report?.summary) return <Running live={live} />
  const s = report.summary
  const models = report.models || []
  const requests = report.requests || []
  const tsSummary = typeof s.withTimestamp === 'number'
    ? {
      total: requests.length,
      present: s.withTimestamp,
      current: s.timestampCurrent || 0,
      drift: s.timestampDrift || 0,
      stale: s.timestampStale || 0,
      missing: s.timestampMissing || 0,
      none: s.timestampNone || 0,
      maxAbsDeltaMs: s.maxTimestampDeltaMs || undefined,
    }
    : summarizeSignatureTime(requests)
  const modelTs = new Map<string, SignatureTimeSummary>()
  for (const m of models) modelTs.set(`${m.targetId}:${m.model}`, emptySignatureTimeSummary())
  // 一次遍历同时累加各模型的时间统计，避免每个模型重复过滤全量请求。
  for (const r of requests) {
    const c = modelTs.get(`${r.targetId}:${r.model}`)
    if (c) addSignatureTimeToSummary(c, r)
  }

  return (
    <>
      <div className="panel" style={{ marginBottom: 14 }}>
        <div className="panel-title">签名时间</div>
        <div className="kpi-grid">
          <Kpi label="有时间戳" value={`${tsSummary.present} / ${tsSummary.total}`} color={tsSummary.present === tsSummary.total && tsSummary.total > 0 ? '#16a34a' : undefined} />
          <Kpi label="当前时间（±5 分钟）" value={tsSummary.current} color={tsSummary.current ? '#16a34a' : undefined} />
          <Kpi label="有偏差（5 分钟–24 小时）" value={tsSummary.drift} color={tsSummary.drift ? '#d97706' : undefined} />
          <Kpi label="时间异常（>24 小时）" value={tsSummary.stale} color={tsSummary.stale ? '#dc2626' : undefined} />
          <Kpi label="无时间戳（有签名）" value={tsSummary.missing} color={tsSummary.missing ? '#d97706' : undefined} />
          <Kpi label="无签名" value={tsSummary.none} />
          <Kpi
            label="最大偏差"
            value={tsSummary.maxAbsDeltaMs !== undefined ? timestampAbsText(tsSummary.maxAbsDeltaMs) : '-'}
            color={tsSummary.maxAbsDeltaMs !== undefined && tsSummary.maxAbsDeltaMs > 86_400_000 ? '#dc2626' : undefined}
          />
        </div>
      </div>

      <div className="panel" style={{ marginBottom: 14 }}>
        <div className="panel-title">
          模型汇总
          <span className="muted" style={{ fontSize: 12, fontWeight: 400, marginLeft: 10 }}>
            full {s.full} · minimal {s.minimal} · unknown {s.unknown} · opaque {s.opaque}
          </span>
        </div>
        <ScrollTable
          size="small"
          rowKey={m => `${m.targetId}:${m.model}`}
          pagination={false}
          dataSource={models}
          scroll={{ x: 1480 }}
          columns={[
            { title: '上游', dataIndex: 'targetName', width: 160, ellipsis: true },
            { title: '模型', dataIndex: 'model', width: 200, render: (v: string) => <span className="mono">{v}</span> },
            {
              title: '时间戳（有/无）', key: 'tsPresent', width: 130,
              render: (_: any, m: any) => {
                const c = modelTs.get(`${m.targetId}:${m.model}`)
                if (!c || !c.total) return <span className="muted">-</span>
                return (
                  <Space size={4}>
                    <span>{c.present} / {c.total}</span>
                    {c.total - c.present > 0 && <Tag color="orange">无 {c.total - c.present}</Tag>}
                  </Space>
                )
              },
            },
            {
              title: '时间状态（当前/偏差/异常）', key: 'tsState', width: 190,
              render: (_: any, m: any) => {
                const c = modelTs.get(`${m.targetId}:${m.model}`)
                if (!c || !c.total) return <span className="muted">-</span>
                return (
                  <Space size={4} wrap>
                    <span style={{ color: c.current ? '#16a34a' : undefined }}>{c.current}</span>
                    <span className="muted">/</span>
                    <span style={{ color: c.drift ? '#d97706' : undefined }}>{c.drift}</span>
                    <span className="muted">/</span>
                    <span style={{ color: c.stale ? '#dc2626' : undefined }}>{c.stale}</span>
                  </Space>
                )
              },
            },
            { title: '请求', dataIndex: 'requests', width: 70 },
            { title: '通过', dataIndex: 'passed', width: 70, render: (v: number) => <span style={{ color: v ? '#16a34a' : undefined }}>{v}</span> },
            { title: '可疑', dataIndex: 'suspicious', width: 70, render: (v: number) => <span style={{ color: v ? '#d97706' : undefined }}>{v}</span> },
            { title: '证据不足', dataIndex: 'inconclusive', width: 90 },
            { title: '错误', dataIndex: 'errors', width: 70, render: (v: number) => <span style={{ color: v ? '#dc2626' : undefined }}>{v}</span> },
            { title: '签名 / 解析', width: 105, render: (_: any, m: any) => `${m.signatures} / ${m.parsed}` },
            { title: '重复', dataIndex: 'duplicates', width: 70, render: (v: number) => <span style={{ color: v ? '#d97706' : undefined }}>{v}</span> },
            { title: '成本', dataIndex: 'cost', width: 95, render: (v: number) => fmtCost(v) },
            { title: '耗时', dataIndex: 'durationMs', width: 90, render: (v: number) => fmtDuration(v) },
            { title: '错误', dataIndex: 'error', ellipsis: true, render: (v: string) => v ? <span style={{ color: '#dc2626' }}>{v}</span> : '-' },
          ]}
        />
      </div>

      <div className="panel" style={{ marginBottom: 14 }}>
        <div className="panel-title">逐条结果</div>
        <ScrollTable
          size="small"
          rowKey={r => String(r.globalIndex)}
          dataSource={requests}
          scroll={{ x: 2120 }}
          pagination={{ pageSize: 20, showSizeChanger: true }}
          expandable={{
            expandedRowRender: (r: SignatureRequest) => <RequestDetail req={r} />,
            rowExpandable: () => true,
          }}
          columns={[
            { title: '#', dataIndex: 'globalIndex', width: 58, render: (v: number) => <span className="muted">{v}</span> },
            { title: '目标', dataIndex: 'targetName', width: 130, ellipsis: true },
            { title: '模型', dataIndex: 'model', width: 190, ellipsis: true, render: (v: string) => <span className="mono">{v}</span> },
            {
              title: <Tooltip title="优先 X-Oneapi-Request-Id，缺失时回退 X-Request-Id / Request-Id 等响应头">请求 ID（oneapi-request-id）</Tooltip>,
              dataIndex: 'requestId', width: 210,
              render: (v: string) => <RequestId value={v} />,
            },
            {
              title: '判定', dataIndex: 'verdict', width: 105,
              render: (v: SignatureVerdict, r: SignatureRequest) => (
                <Space size={4} wrap>
                  <VerdictTag verdict={v} />
                  {r.duplicate && <Tag color="gold">重复</Tag>}
                </Space>
              ),
            },
            {
              title: '签名时间（UTC+8）', key: 'signedAt', width: 165,
              render: (_: any, r: SignatureRequest) => {
                const ts = signatureTimeInfo(r)
                if (ts.present) return <span className="small-mono">{ts.signedAt || '-'}</span>
                return <Tag color={timestampStatusColor(ts.status)}>{timestampStatusText(ts.status)}</Tag>
              },
            },
            {
              title: <Tooltip title="签名内嵌时间 - 请求开始时间；±5 分钟内视为当前时间">与请求时间差</Tooltip>,
              key: 'tsDiff', width: 185,
              render: (_: any, r: SignatureRequest) => {
                const ts = signatureTimeInfo(r)
                if (!ts.present) return <span className="muted">-</span>
                return (
                  <Space size={4}>
                    <Tag color={timestampStatusColor(ts.status)}>{timestampStatusText(ts.status)}</Tag>
                    <span className="small-mono">{timestampDiffText(ts.deltaMs)}</span>
                  </Space>
                )
              },
            },
            { title: '响应块', key: 'blocks', width: 170, render: (_: any, r: SignatureRequest) => blockSummary(r) },
            { title: '解析内容', key: 'parsed', width: 300, render: (_: any, r: SignatureRequest) => parsedSummary(r) },
            {
              title: 'UUID', key: 'uuid', width: 130,
              render: (_: any, r: SignatureRequest) => {
                const u = (r.signatures || []).find(s => s.uuid)?.uuid
                return u ? <span className="small-mono" title={u}>{fmtShortId(u)}</span> : <span className="muted">-</span>
              },
            },
            {
              title: '签名大小', key: 'size', width: 120,
              render: (_: any, r: SignatureRequest) => {
                const parsed = (r.signatures || []).filter(s => !s.opaque && !s.parseError)
                if (!parsed.length) return <span className="muted">-</span>
                return <span className="muted">{fmtInt(parsed.reduce((n, s) => n + s.signatureChars, 0))} 字符</span>
              },
            },
            {
              title: 'HTTP / 延迟', key: 'http', width: 120,
              render: (_: any, r: SignatureRequest) => (
                <Space size={4}>
                  <Tag color={r.httpStatus >= 200 && r.httpStatus < 300 ? 'green' : 'red'}>{r.httpStatus || '无响应'}</Tag>
                  <span className="muted">{fmtMs(r.latencyMs)}</span>
                </Space>
              ),
            },
            {
              title: '错误 / 证据', key: 'error', width: 260, ellipsis: { showTitle: false },
              render: (_: any, r: SignatureRequest) => {
                const checks = r.checks || []
                const failed = checks.filter(c => c.status === 'fail')
                // 没有失败项时展示警告或“证据不足”的原因，避免空行看不出所以然。
                const notable = failed.length ? failed : checks.filter(c => c.status === 'warn' || (c.status === 'na' && c.evidence))
                const text = r.error || notable.map(c => `${c.name}: ${c.evidence}`).join('；')
                if (!text) return <span className="muted">-</span>
                return (
                  <Tooltip title={<div style={{ maxWidth: 720 }}><EvidenceText text={text} plain /></div>}>
                    <span style={{ color: r.verdict === 'error' ? '#dc2626' : '#d97706' }}>{text}</span>
                  </Tooltip>
                )
              },
            },
          ]}
        />
      </div>

      <NotesCollapse notes={report.notes} title="解析口径与边界" />
    </>
  )
}
