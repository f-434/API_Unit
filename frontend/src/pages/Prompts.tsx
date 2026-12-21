import ScrollTable from '../components/ScrollTable'
import { DEFAULT_PAGE_SIZE, PAGE_SIZE_OPTIONS } from '../pagination'
import { Fragment, useEffect, useMemo, useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Button, Checkbox, Form, Input, InputNumber, Modal, Popconfirm, Space, Tag, Tooltip, message,
} from 'antd'
import { DeleteOutlined, DownloadOutlined, EditOutlined, ExperimentOutlined, ImportOutlined, PlusOutlined, SearchOutlined } from '@ant-design/icons'
import { api } from '../api'
import type { Prompt, TokenFamilyNode } from '../types'
import { PageHeader, EllipsisText } from '../components/common'
import PromptCalibrateModal from '../components/PromptCalibrateModal'
import { fmtTime } from '../format'
import { sanitizeModelKey } from '../tokenmeta'

type FamilyRow = { path: string; label: string; depth: number; extra?: boolean }

// 校准时临时新增的模型行：保存提示词时并入 tokenOverrides，
// 后端会把模型级路径登记到口径树，无需先去设置页添加。
type ModelDraft = { id: number; parent: string; key: string; tokens?: number }

// 把口径树拍平为“缩进 + 路径”，一级节点本身也可维护默认值。
function flattenFamilies(nodes: TokenFamilyNode[], prefix = '', depth = 0): FamilyRow[] {
  const out: FamilyRow[] = []
  for (const n of nodes) {
    const path = prefix ? `${prefix}/${n.key}` : n.key
    out.push({ path, label: n.label, depth })
    out.push(...flattenFamilies(n.children || [], path, depth + 1))
  }
  return out
}

function cleanOverrides(raw: any): Record<string, number> {
  const out: Record<string, number> = {}
  for (const [key, value] of Object.entries(raw || {})) {
    const n = Number(value)
    if (Number.isFinite(n) && n > 0) out[key] = Math.round(n)
  }
  return out
}

export default function Prompts() {
  const qc = useQueryClient()
  const { data = [], isLoading } = useQuery({ queryKey: ['prompts'], queryFn: api.prompts, select: d => d.items })
  const { data: meta } = useQuery({ queryKey: ['meta'], queryFn: api.meta })
  const [open, setOpen] = useState(false)
  const [editing, setEditing] = useState<Prompt | null>(null)
  const [importOpen, setImportOpen] = useState(false)
  const [calibrateOpen, setCalibrateOpen] = useState(false)
  const [importText, setImportText] = useState('')
  const [q, setQ] = useState('')
  const [form] = Form.useForm()
  const content = Form.useWatch('content', form) as string | undefined
  const hasOverrides = Form.useWatch('tokenOverrides', form) as Record<string, number> | undefined
  const [tokenCount, setTokenCount] = useState<number>()
  const [counting, setCounting] = useState(false)
  const [modelDrafts, setModelDrafts] = useState<ModelDraft[]>([])
  const draftSeq = useRef(0)

  const addModelDraft = (parent: string) => {
    draftSeq.current += 1
    setModelDrafts(prev => [...prev, { id: draftSeq.current, parent, key: '' }])
  }
  const patchModelDraft = (id: number, patch: Partial<ModelDraft>) =>
    setModelDrafts(prev => prev.map(d => d.id === id ? { ...d, ...patch } : d))
  const removeModelDraft = (id: number) =>
    setModelDrafts(prev => prev.filter(d => d.id !== id))

  const familyRows = useMemo(() => flattenFamilies(meta?.tokenFamilies || []), [meta])
  const familyLabels = useMemo(() => {
    const out: Record<string, string> = {}
    for (const row of familyRows) out[row.path] = row.label
    return out
  }, [familyRows])
  // 已有基准可能指向口径树里尚未登记的模型（如审计报告直接回填），
  // 这些路径也要列出，否则无法查看或修改。
  const overrideRows = useMemo(() => {
    const known = new Set(familyRows.map(r => r.path))
    const extras: FamilyRow[] = []
    for (const path of Object.keys(cleanOverrides(hasOverrides))) {
      if (known.has(path)) continue
      const segments = path.split('/').filter(Boolean)
      extras.push({
        path, depth: Math.max(0, segments.length - 1), extra: true,
        label: segments[segments.length - 1] || path,
      })
    }
    extras.sort((a, b) => a.path.localeCompare(b.path))
    return [...familyRows, ...extras]
  }, [familyRows, hasOverrides])

  useEffect(() => {
    if (!open) { setTokenCount(undefined); setCounting(false); return }
    const text = (content || '').trim()
    if (!text) { setTokenCount(0); setCounting(false); return }
    let cancelled = false
    setCounting(true)
    const timer = setTimeout(() => {
      api.tokenizerCount({
        model: 'gpt-4o', strategy: 'tiktoken',
        messages: [{ role: 'user', content: text }],
      }).then((r: any) => {
        if (!cancelled) setTokenCount(Number(r?.tokens || 0))
      }).catch(() => {
        if (!cancelled) setTokenCount(undefined)
      }).finally(() => {
        if (!cancelled) setCounting(false)
      })
    }, 300)
    return () => { cancelled = true; clearTimeout(timer) }
  }, [open, content])

  const filtered = useMemo(() => {
    if (!q.trim()) return data
    const s = q.toLowerCase()
    return data.filter(p => p.name.toLowerCase().includes(s) || p.content.toLowerCase().includes(s) || p.category.toLowerCase().includes(s))
  }, [data, q])

  // 表单常驻挂载（forceRender）：打开时先清空再回填，
  // 避免不同提示词的校准路径与数值互相残留。
  useEffect(() => {
    if (!open) return
    form.resetFields()
    setModelDrafts([])
    if (editing) {
      form.setFieldsValue({
        name: editing.name, category: editing.category, content: editing.content,
        tokenOverrides: { ...(editing.tokenOverrides || {}) }, recalibrate: false,
      })
    } else {
      form.setFieldsValue({ category: 'custom', tokenOverrides: {}, recalibrate: false })
    }
  }, [open, editing, form])

  const openCreate = () => {
    setEditing(null)
    setOpen(true)
  }
  const openEdit = (p: Prompt) => {
    setEditing(p)
    setOpen(true)
  }

  const save = useMutation({
    mutationFn: (v: any) => {
      const overrides = cleanOverrides(v.tokenOverrides)
      // 校准面板里新增的模型与提示词同一次保存，不再先跑设置页登记口径。
      for (const draft of modelDrafts) {
        const key = sanitizeModelKey(draft.key)
        const tokens = Number(draft.tokens)
        if (!key) {
          if (Number.isFinite(tokens) && tokens > 0) throw new Error('请填写新增模型的模型 ID')
          continue
        }
        if (!Number.isFinite(tokens) || tokens <= 0) throw new Error(`请填写模型 ${key} 的 Token 数`)
        overrides[`${draft.parent}/${key}`] = Math.round(tokens)
      }
      const body = {
        name: v.name, category: v.category, content: v.content,
        tokenOverrides: overrides,
        recalibrate: !!v.recalibrate,
      }
      return editing ? api.updatePrompt(editing.id, body) : api.createPrompt(body)
    },
    onSuccess: () => {
      message.success(editing ? '已更新' : '已创建')
      setOpen(false)
      qc.invalidateQueries({ queryKey: ['prompts'] })
      // 新增模型已登记到口径树，刷新设置页与下次打开弹窗的数据。
      qc.invalidateQueries({ queryKey: ['meta'] })
      qc.invalidateQueries({ queryKey: ['tokenFamilies'] })
    },
    onError: (e: any) => message.error(e?.message || '保存失败'),
  })
  const del = useMutation({
    mutationFn: (id: string) => api.deletePrompt(id),
    onSuccess: () => { message.success('已删除'); qc.invalidateQueries({ queryKey: ['prompts'] }) },
    onError: (e: any) => message.error(e?.message || '删除失败'),
  })
  const doImport = useMutation({
    mutationFn: async () => {
      const parsed = JSON.parse(importText)
      const prompts = Array.isArray(parsed) ? parsed : parsed.prompts
      if (!Array.isArray(prompts)) throw new Error('JSON 需要是数组，或包含 prompts 数组')
      return api.importPrompts(prompts)
    },
    onSuccess: (r: any) => {
      message.success(`已导入 ${r.created} 个提示词`)
      setImportOpen(false)
      setImportText('')
      qc.invalidateQueries({ queryKey: ['prompts'] })
    },
    onError: (e: any) => message.error(e?.message || '导入失败'),
  })

  const exportData = () => {
    const blob = new Blob([JSON.stringify({ prompts: data }, null, 2)], { type: 'application/json' })
    const a = document.createElement('a')
    a.href = URL.createObjectURL(blob)
    a.download = 'apiunit-prompts.json'
    a.click()
    URL.revokeObjectURL(a.href)
  }

  const contentChanged = !!editing && content !== undefined && content !== editing.content
  const existingOverrides = Object.keys(cleanOverrides(hasOverrides)).length > 0

  const overrideCell = (p: Prompt) => {
    // 末级（模型）基准更能代表实际结果，列表优先展示。
    const entries = Object.entries(p.tokenOverrides || {})
      .sort((a, b) => b[0].split('/').length - a[0].split('/').length)
    if (!entries.length) return <span className="muted">按分词器</span>
    const [path, tokens] = entries[0]
    return (
      <Tooltip title={(
        <div style={{ lineHeight: 1.7 }}>
          {entries.map(([key, value]) => (
            <div key={key}>{familyLabels[key] || key}：{value} tok</div>
          ))}
        </div>
      )}>
        <Space size={4} wrap>
          <Tag color={p.tokenOverridesStale ? 'default' : 'green'}>{familyLabels[path] || path} · {tokens}</Tag>
          {entries.length > 1 && <span className="muted">+{entries.length - 1}</span>}
          {p.tokenOverridesStale && <Tag color="orange">已失效</Tag>}
        </Space>
      </Tooltip>
    )
  }

  const columns = [
    { title: '名称', dataIndex: 'name', width: 190, render: (v: string, r: Prompt) => <Space><b>{v}</b>{r.builtin && <Tag color="blue">内置</Tag>}</Space> },
    { title: '分类', dataIndex: 'category', width: 110, render: (v: string) => <Tag>{v}</Tag> },
    { title: '内容', dataIndex: 'content', render: (v: string) => <EllipsisText text={v} width={380} /> },
    { title: '本地 Token', key: 'overrides', width: 210, render: (_: any, r: Prompt) => overrideCell(r) },
    { title: '更新', dataIndex: 'updatedAt', width: 170, render: (v: number) => <span className="muted">{fmtTime(v)}</span> },
    {
      title: '操作', width: 100,
      render: (_: any, r: Prompt) => (
        <Space size={2}>
          <Button size="small" type="text" icon={<EditOutlined />} title="编辑提示词" onClick={() => openEdit(r)} />
          {!r.builtin && (
            <Popconfirm title="删除该提示词？" onConfirm={() => del.mutate(r.id)}>
              <Button size="small" type="text" danger icon={<DeleteOutlined />} title="删除提示词" />
            </Popconfirm>
          )}
        </Space>
      ),
    },
  ]

  return (
    <>
      <PageHeader
        title="提示词库"
        extra={[
          <Input key="q" allowClear prefix={<SearchOutlined />} placeholder="搜索名称/内容" value={q} onChange={e => setQ(e.target.value)} style={{ width: 220 }} />,
          <Button key="import" icon={<ImportOutlined />} onClick={() => setImportOpen(true)}>导入</Button>,
          <Button key="export" icon={<DownloadOutlined />} onClick={exportData}>导出</Button>,
          <Button key="calibrate" icon={<ExperimentOutlined />} onClick={() => setCalibrateOpen(true)}>校准提示词</Button>,
          <Button key="add" type="primary" icon={<PlusOutlined />} onClick={openCreate}>新建提示词</Button>,
        ]}
      />
      <div className="panel">
        <ScrollTable rowKey="id" loading={isLoading} dataSource={filtered} columns={columns as any} pagination={{ pageSize: DEFAULT_PAGE_SIZE, pageSizeOptions: PAGE_SIZE_OPTIONS, showSizeChanger: true }} />
      </div>

      {/* 保持表单常驻挂载：destroyOnClose 会在打开前销毁字段，开发模式下
          与 StrictMode/effect 时序叠加时 setFieldsValue 会丢失。 */}
      <Modal
        open={open}
        title={editing ? '编辑提示词' : '新建提示词'}
        onCancel={() => setOpen(false)}
        onOk={() => form.submit()}
        confirmLoading={save.isPending}
        width={760}
        forceRender
        styles={{ body: { maxHeight: '62vh', overflowY: 'auto', paddingRight: 8 } }}
      >
        <Form form={form} layout="vertical" preserve={false} onFinish={v => save.mutate(v)}>
          <Form.Item name="name" label="名称" rules={[{ required: true, message: '请输入名称' }]}><Input placeholder="例如：长中文审计" /></Form.Item>
          <Form.Item name="category" label="分类"><Input placeholder="custom / builtin" /></Form.Item>
          <Form.Item
            name="content"
            label="提示词内容"
            rules={[{ required: true, message: '请输入内容' }]}
            extra={<span className="muted">tiktoken / gpt-4o 参考 ≈ {counting ? '计算中…' : tokenCount === undefined ? '-' : tokenCount.toLocaleString('zh-CN')} tok</span>}
          >
            <Input.TextArea rows={8} className="code-input" />
          </Form.Item>

          <div className="panel-title" style={{ marginTop: 4 }}>本地 Token 校准</div>
          {!!editing?.tokenOverridesStale && !contentChanged && (
            <div style={{ marginBottom: 6 }}><Tag color="orange">内容曾变更，校准值已失效；修改任一数值可重新校准</Tag></div>
          )}
          {contentChanged && existingOverrides && (
            <>
              <div style={{ marginBottom: 4 }}><Tag color="orange">内容已变更，未重新校准将回退本地分词器</Tag></div>
              <Form.Item name="recalibrate" valuePropName="checked" style={{ marginBottom: 6 }}>
                <Checkbox>沿用现有校准值，并按新内容重新校准</Checkbox>
              </Form.Item>
            </>
          )}
          <div style={{ border: '1px solid #f0f0f0', borderRadius: 6, padding: '6px 10px' }}>
            {overrideRows.length === 0 && <span className="muted">加载口径中…</span>}
            {overrideRows.map(row => (
              <Fragment key={row.path}>
                <div style={{ display: 'flex', alignItems: 'center', gap: 10, padding: '3px 0', paddingLeft: row.depth * 16 }}>
                  <span style={{ flex: 1 }}>
                    {row.label}
                    {(row.depth > 0 || row.extra) && <span className="muted small-mono" style={{ marginLeft: 8 }}>{row.path}</span>}
                  </span>
                  {/* 平台节点下直接新增模型：保存提示词时一并登记口径并写入 Token 数。 */}
                  {row.depth === 1 && !row.extra && (
                    <Button size="small" type="text" icon={<PlusOutlined />} title="新增模型校准" onClick={() => addModelDraft(row.path)} />
                  )}
                  <Form.Item name={['tokenOverrides', row.path]} noStyle>
                    <InputNumber min={1} precision={0} placeholder="按分词器" style={{ width: 150 }} />
                  </Form.Item>
                </div>
                {modelDrafts.filter(d => d.parent === row.path).map(draft => (
                  <div key={draft.id} style={{ display: 'flex', alignItems: 'center', gap: 10, padding: '3px 0', paddingLeft: (row.depth + 1) * 16 }}>
                    <Input
                      size="small"
                      value={draft.key}
                      placeholder="模型 ID"
                      style={{ flex: 1 }}
                      onChange={e => patchModelDraft(draft.id, { key: sanitizeModelKey(e.target.value) })}
                    />
                    <InputNumber
                      min={1}
                      precision={0}
                      placeholder="Token 数"
                      style={{ width: 150 }}
                      value={draft.tokens}
                      onChange={v => patchModelDraft(draft.id, { tokens: v === null || v === undefined ? undefined : Number(v) })}
                    />
                    <Button size="small" type="text" danger icon={<DeleteOutlined />} title="移除新增模型" onClick={() => removeModelDraft(draft.id)} />
                  </div>
                ))}
              </Fragment>
            ))}
          </div>
        </Form>
      </Modal>

      <PromptCalibrateModal open={calibrateOpen} onClose={() => setCalibrateOpen(false)} />

      <Modal open={importOpen} title="导入提示词" onCancel={() => setImportOpen(false)} onOk={() => doImport.mutate()} confirmLoading={doImport.isPending} width={720}>
        <Input.TextArea rows={14} className="code-input" value={importText} onChange={e => setImportText(e.target.value)} placeholder='[{"name":"示例","category":"custom","content":"...", "tokenOverrides": {"gemini/vt": 32}}]' />
      </Modal>
    </>
  )
}
