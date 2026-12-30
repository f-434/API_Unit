import React, { useState } from 'react'
import { Button, Collapse, Empty, Space, Tag, Tooltip, Typography, message } from 'antd'
import { CopyOutlined, CheckOutlined, DownloadOutlined } from '@ant-design/icons'
import type { Kind, TargetRef } from '../types'
import {
  kindColor, kindLabel, protocolLabel, severityColor, severityLabel, statusColor,
  statusLabel, verdictColor, verdictLabel,
} from '../format'

export function PageHeader({ title, extra }: { title: React.ReactNode; extra?: React.ReactNode }) {
  return (
    <div className="page-header">
      <h1>{title}</h1>
      {extra && <Space wrap>{extra}</Space>}
    </div>
  )
}

/** 页脚一行摘要：替代一排只读 Tag，保持可扫描且不占视觉重量。 */
export function SummaryLine({ items }: { items: { label: string; value: React.ReactNode }[] }) {
  return (
    <div className="summary-line">
      {items.map(it => (
        <span key={it.label} className="summary-item">{it.label} <b>{it.value}</b></span>
      ))}
    </div>
  )
}

/** 判定口径等长文本默认折叠，需要时再展开，避免每个页面常驻说明块。 */
export function NotesCollapse({ notes, title = '判定口径' }: { notes?: string[]; title?: string }) {
  if (!notes?.length) return null
  return (
    <Collapse
      ghost
      className="notes-collapse"
      items={[{
        key: 'notes',
        label: title,
        children: <ul className="notes-list">{notes.map((n, i) => <li key={i}>{n}</li>)}</ul>,
      }]}
    />
  )
}

interface EvidenceSegment {
  prefix?: string
  label?: string
  text: string
  code?: boolean
}

/** 将用“；”拼接的证据拆成顶层片段，忽略引号与括号内部的“；”。 */
function splitEvidenceSegments(text: string): string[] {
  const input = (text || '').replace(/\r\n?/g, '\n').trim()
  if (!input) return []
  const out: string[] = []
  let buf = ''
  let depth = 0
  let inQuote = false
  let escaped = false
  const flush = () => {
    const s = buf.trim()
    if (s) out.push(s)
    buf = ''
  }
  for (const ch of input) {
    if (inQuote) {
      buf += ch
      if (escaped) escaped = false
      else if (ch === '\\') escaped = true
      else if (ch === '"') inQuote = false
      continue
    }
    if (ch === '"') { inQuote = true; buf += ch; continue }
    if (ch === '[' || ch === '{' || ch === '(') { depth++; buf += ch; continue }
    if (ch === ']' || ch === '}' || ch === ')') { if (depth > 0) depth--; buf += ch; continue }
    if (ch === '；' && depth === 0) { flush(); continue }
    buf += ch
  }
  flush()
  return out
}

function parseEvidenceSegment(segment: string): EvidenceSegment {
  if (/^(\{|\[|HTTP\s+\d+\s*\{)/.test(segment)) return { text: segment, code: true }
  const item = segment.match(/^(#\d+|\d+\/\d+\s*次)\s*([\s\S]+)$/)
  if (item) return { prefix: item[1], text: item[2] }
  const label = segment.match(/^([^\d:：\n/][^:：\n/]{0,39})[:：]\s*([\s\S]*)$/)
  if (label && label[2].trim() && !label[2].startsWith('//') && !/[={}[\]"]/.test(label[1])) {
    return { label: label[1].trim(), text: label[2].trim() }
  }
  return { text: segment }
}

/**
 * 证据/告警文本的统一排版：按分号拆成独立条目，识别 #序号/次数前缀与
 * “标签：内容”，JSON 片段以可滚动代码块展示，避免长文本挤成一大段。
 */
export function EvidenceText({ text, className, tone, plain }: {
  text?: string
  className?: string
  tone?: string
  plain?: boolean
}) {
  const raw = splitEvidenceSegments(text || '')
  if (!raw.length) return null
  const segments = raw.map(parseEvidenceSegment)
  const single = segments.length === 1 && !segments[0].code
  const classes = [
    'evidence-lines',
    plain || single ? 'is-plain' : '',
    tone ? `tone-${tone}` : '',
    className || '',
  ].filter(Boolean).join(' ')
  return (
    <div className={classes}>
      {segments.map((seg, i) => seg.code ? (
        <pre className="evidence-row is-code" key={i}><code>{seg.text}</code></pre>
      ) : (
        <div className="evidence-row" key={i}>
          {seg.prefix && <span className="evidence-prefix">{seg.prefix}</span>}
          {seg.label && <span className="evidence-label">{seg.label}：</span>}
          <span className="evidence-text">{seg.text}</span>
        </div>
      ))}
    </div>
  )
}

export function Kpi({ label, value, suffix, color }: { label: string; value: React.ReactNode; suffix?: string; color?: string }) {
  return (
    <div className="kpi">
      <div className="label">{label}</div>
      <div className="value" style={color ? { color } : undefined}>
        {value}
        {suffix && <span className="suffix">{suffix}</span>}
      </div>
    </div>
  )
}

export function KindTag({ kind }: { kind?: Kind | string }) {
  return <Tag color={kindColor(kind)}>{kindLabel(kind)}</Tag>
}
export function StatusTag({ status }: { status?: string }) {
  return <Tag color={statusColor(status)}>{statusLabel(status)}</Tag>
}
export function ProtocolTag({ protocol }: { protocol?: string }) {
  const color = protocol === 'claude' ? 'orange' : protocol === 'gemini' ? 'purple' : protocol === 'openai' ? 'blue' : 'default'
  return <Tag color={color}>{protocolLabel(protocol)}</Tag>
}

/**
 * Shows the model name(s) the upstream reported in its response. When the
 * upstream maps the requested model to another one (e.g. Gemini modelVersion
 * or a gateway redirect) the tags turn orange and explain the mismatch.
 */
export function ResponseModelCell({ requested, models, max = 3 }: {
  requested?: string
  models?: (string | null | undefined)[]
  max?: number
}) {
  const list = Array.from(new Set((models || []).filter((m): m is string => !!m)))
  if (!list.length) return <span className="muted">-</span>
  const differs = !!requested && list.some(m => m !== requested)
  const shown = list.slice(0, max)
  return (
    <Space size={4} wrap>
      {shown.map(m => {
        const tag = <Tag key={m} color={differs ? 'orange' : undefined} className="small-mono">{m}</Tag>
        return differs ? (
          <Tooltip key={m} title={`上游实际返回 ${m}，与请求模型 ${requested} 不一致`}>{tag}</Tooltip>
        ) : tag
      })}
      {list.length > shown.length && (
        <Tooltip title={list.join('、')}><Tag>+{list.length - shown.length}</Tag></Tooltip>
      )}
    </Space>
  )
}

export function VerdictTag({ verdict }: { verdict?: string }) {
  if (!verdict) return <span className="muted">-</span>
  return <Tag color={verdictColor(verdict)}>{verdictLabel(verdict)}</Tag>
}
export function SeverityTag({ severity }: { severity?: string }) {
  if (!severity) return <span className="muted">-</span>
  return <Tag color={severityColor(severity)}>{severityLabel(severity)}</Tag>
}

export function TargetTags({ targets, max = 3 }: { targets?: TargetRef[]; max?: number }) {
  const names = Array.from(new Set((targets || []).map(t => t.name).filter(Boolean)))
  if (!names.length) return <span className="muted">-</span>
  const shown = names.slice(0, max)
  const rest = names.slice(max)
  return (
    <Space size={4} wrap>
      {shown.map(name => <Tag key={name}>{name}</Tag>)}
      {rest.length > 0 && (
        <Tooltip title={names.join('、')}>
          <Tag>+{rest.length}</Tag>
        </Tooltip>
      )}
    </Space>
  )
}

export function CopyButton({ text, label }: { text?: string; label?: string }) {
  const [done, setDone] = useState(false)
  const copy = async () => {
    if (!text) return
    try {
      await navigator.clipboard.writeText(text)
      setDone(true)
      setTimeout(() => setDone(false), 1200)
    } catch {
      message.error('复制失败')
    }
  }
  return (
    <Button size="small" type="text" icon={done ? <CheckOutlined /> : <CopyOutlined />} onClick={copy}>
      {label || (done ? '已复制' : '复制')}
    </Button>
  )
}

/** Pretty-print plain JSON or an SSE stream (one JSON object per data: line). */
function prettyBody(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed) return ''
  try {
    return JSON.stringify(JSON.parse(trimmed), null, 2)
  } catch {
    // Fall through to SSE handling.
  }
  // The backend stores streaming payloads as newline-delimited JSON (without
  // the SSE "data:" prefix), and hand-written SSE bodies may keep the prefix.
  const lines = raw.split(/\r?\n/)
  const nonEmpty = lines.filter(l => l.trim() !== '').length
  let parsedCount = 0
  const out = lines.map(line => {
    const trimmedLine = line.trim()
    if (!trimmedLine) return line
    const m = /^data:\s*(.*)$/.exec(trimmedLine)
    const payload = m ? m[1] : trimmedLine
    if (!payload || payload === '[DONE]') return line
    try {
      const pretty = JSON.stringify(JSON.parse(payload), null, 2)
      parsedCount++
      return m ? 'data: ' + pretty : pretty
    } catch {
      return line
    }
  })
  if (parsedCount > 0 && parsedCount >= Math.max(1, nonEmpty * 0.5)) {
    return out.join('\n')
  }
  return raw
}

export function JsonBlock({ value, title, maxHeight = 420 }: { value: any; title?: string; maxHeight?: number }) {
  let text = ''
  if (typeof value === 'string') {
    text = prettyBody(value)
  } else {
    try { text = JSON.stringify(value, null, 2) } catch { text = String(value) }
  }
  return (
    <div className="json-block">
      {title ? (
        <div className="panel-title" style={{ marginBottom: 6 }}>{title}<CopyButton text={text} /></div>
      ) : (
        <div className="json-toolbar"><CopyButton text={text} /></div>
      )}
      <pre style={{ maxHeight }}>{text || '-'}</pre>
    </div>
  )
}

export function EmptyPanel({ text = '暂无数据' }: { text?: string }) {
  return (
    <div style={{ padding: 30 }}>
      <Empty description={<span className="muted">{text}</span>} />
    </div>
  )
}

export function LinkText({ children, href }: { children: React.ReactNode; href: string }) {
  return <Typography.Link href={href} target="_blank" rel="noopener">{children}</Typography.Link>
}

export function EllipsisText({ text, width = 260 }: { text?: string; width?: number }) {
  if (!text) return <span className="muted">-</span>
  return (
    <Tooltip title={<div style={{ whiteSpace: 'pre-wrap', maxWidth: 520 }}>{text}</div>}>
      <span style={{ display: 'inline-block', maxWidth: width, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', verticalAlign: 'bottom' }}>
        {text}
      </span>
    </Tooltip>
  )
}

function intelDownloadName(name: string): string {
  return (name.replace(/[\\/:*?"<>|\s]+/g, '-').replace(/-+/g, '-').replace(/^-|-$/g, '') || 'intel').slice(0, 100)
}

function triggerDownload(filename: string, content: string, mime: string) {
  const blob = new Blob([content], { type: mime })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  a.style.display = 'none'
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

// 从预览 HTML 中提取独立 SVG，并把页面里 SVG 之前的 <style> 合并进去，
// 让下载后的 .svg 仍能播放 CSS 动画。
function extractStandaloneSvg(html: string): string {
  const doc = new DOMParser().parseFromString(html, 'text/html')
  const svg = doc.querySelector('svg')
  if (!svg) return ''
  const styles = Array.from(doc.querySelectorAll('style'))
    .filter(s => !svg.contains(s))
    .map(s => s.textContent || '')
    .filter(Boolean)
  if (styles.length) {
    const style = doc.createElementNS('http://www.w3.org/2000/svg', 'style')
    style.textContent = styles.join('\n')
    svg.insertBefore(style, svg.firstChild)
  }
  if (!svg.getAttribute('xmlns')) svg.setAttribute('xmlns', 'http://www.w3.org/2000/svg')
  return '<?xml version="1.0" encoding="UTF-8"?>\n' + new XMLSerializer().serializeToString(svg)
}

/** 数学逻辑测试判定结果：比较模型回答与内置题库答案。 */
export function IntelMathResult({ meta, output }: { meta?: any; output?: string }) {
  if (!meta || meta.intelExpected === undefined || meta.intelExpected === null) return null
  const correct = !!meta.intelCorrect
  const hasAnswer = meta.intelAnswer !== undefined && meta.intelAnswer !== null
  return (
    <div>
      <Space size={8} wrap style={{ marginBottom: 6 }}>
        <Tag color={correct ? 'green' : 'red'}>
          {correct ? '答对' : meta.intelError ? '请求失败' : '答错'}
        </Tag>
        <span className="muted">期望 <b style={{ color: '#1d2129' }}>{String(meta.intelExpected)}</b></span>
        <span className="muted">回答 <b style={{ color: '#1d2129' }}>{hasAnswer ? String(meta.intelAnswer) : '未解析'}</b></span>
        {hasAnswer && meta.intelStrictFormat === false && <Tag>含额外内容</Tag>}
      </Space>
      {output && (
        <pre style={{
          margin: 0, padding: '8px 10px', borderRadius: 8, background: '#f7f8fa',
          border: '1px solid #eef0f3', maxHeight: 220, overflow: 'auto',
          whiteSpace: 'pre-wrap', wordBreak: 'break-word', fontSize: 12, lineHeight: 1.5,
        }}>{output}</pre>
      )}
    </div>
  )
}

/** 智力测试场景的下载按钮：完整网页 + 可独立打开的 SVG。 */
export function IntelDownloadButtons({
  html, name, runId, itemId, size = 'small',
}: {
  html?: string
  name: string
  runId?: string
  itemId?: number
  size?: 'small' | 'middle'
}) {
  if (!html) return null
  const base = intelDownloadName(name)
  const canSvg = !!extractStandaloneSvg(html)
  // 有落库 ID 时走后端下载接口：由 Content-Disposition 触发下载，不受
  // 页面 CSP 对 blob: 的限制，也更适合大文件。
  const serverBase = runId && itemId ? `/api/runs/${encodeURIComponent(runId)}/items/${itemId}/intel` : ''
  return (
    <Space size={4} wrap>
      {serverBase ? (
        <Button size={size} icon={<DownloadOutlined />} href={`${serverBase}?format=html`}>下载 HTML</Button>
      ) : (
        <Button size={size} icon={<DownloadOutlined />} onClick={() => triggerDownload(`${base}.html`, html, 'text/html;charset=utf-8')}>
          下载 HTML
        </Button>
      )}
      {canSvg && (serverBase ? (
        <Button size={size} icon={<DownloadOutlined />} href={`${serverBase}?format=svg`}>下载 SVG</Button>
      ) : (
        <Button
          size={size}
          icon={<DownloadOutlined />}
          onClick={() => {
            const svg = extractStandaloneSvg(html)
            if (!svg) {
              message.warning('没有可导出的 SVG 元素')
              return
            }
            triggerDownload(`${base}.svg`, svg, 'image/svg+xml;charset=utf-8')
          }}
        >
          下载 SVG
        </Button>
      ))}
    </Space>
  )
}
