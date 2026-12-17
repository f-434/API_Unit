import { useMemo, useRef, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useQueryClient } from '@tanstack/react-query'
import {
  Alert, Button, Col, Collapse, Drawer, Form, Input, InputNumber, Row, Select, Space, Switch, Tag, Tooltip, Upload, message,
} from 'antd'
import {
  DeleteOutlined, FileSearchOutlined, PlayCircleOutlined, PlusOutlined, SafetyCertificateOutlined, UploadOutlined,
} from '@ant-design/icons'
import { api } from '../api'
import { PageHeader, SummaryLine } from '../components/common'
import { SignatureDetails } from '../components/SignatureDetails'
import { ModelMultiSelect, TargetSelect, autoTargetLabel, useTargets } from '../components/TargetModel'
import type { ClaudeSignatureParseResponse } from '../types'

interface Row {
  targetId: string
  models: string[]
  authMode: 'auto' | 'api-key' | 'bearer'
  label: string
}

const emptyRow = (): Row => ({ targetId: '', models: [], authMode: 'auto', label: '' })

const THINKING_OPTIONS = [
  { value: 'auto', label: '自动（推荐）' },
  { value: 'adaptive', label: 'adaptive' },
  { value: 'budget', label: 'budget' },
  { value: 'off', label: '关闭' },
]

const EFFORT_OPTIONS = [
  { value: '', label: '不设置' },
  { value: 'low', label: 'low' },
  { value: 'medium', label: 'medium' },
  { value: 'high', label: 'high' },
  { value: 'xhigh', label: 'xhigh' },
  { value: 'max', label: 'max' },
]

// 文本大小与后端 /api/claude-signature/parse 保持一致；条数由后端统一校验。
const MAX_PARSE_BYTES = 2 * 1024 * 1024

export default function ClaudeSignatureNew() {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const [form] = Form.useForm()
  const { data: targets = [] } = useTargets()
  const [rows, setRows] = useState<Row[]>([emptyRow()])
  const [submitting, setSubmitting] = useState(false)
  const count = Form.useWatch('count', form) || 5
  const concurrency = Form.useWatch('concurrency', form) || 2
  const thinking = Form.useWatch('thinking', form) || 'auto'
  const [parseOpen, setParseOpen] = useState(false)
  const [parseText, setParseText] = useState('')
  const [parseResult, setParseResult] = useState<ClaudeSignatureParseResponse>()
  const [parsing, setParsing] = useState(false)
  const parseSeq = useRef(0)

  // 离线解析与采样共用同一套 protobuf 解析器，结果不写入测试历史。
  const runParse = async () => {
    const text = parseText.trim()
    if (!text) return message.error('请粘贴至少一个签名')
    if (text.length > MAX_PARSE_BYTES) return message.error('文本过大（上限 2MB）')
    const seq = ++parseSeq.current
    setParsing(true)
    setParseResult(undefined)
    try {
      // 文本按行交给后端解析，避免前后端各维护一套行拆分逻辑。
      const res = await api.parseClaudeSignatures({ text })
      if (seq === parseSeq.current) setParseResult(res)
    } catch (e: any) {
      if (seq === parseSeq.current) message.error(e?.message || '解析失败')
    } finally {
      if (seq === parseSeq.current) setParsing(false)
    }
  }

  // 文本变化后立即作废旧结果，避免展示与输入不一致的解析卡片。
  const editParseText = (value: string | ((prev: string) => string)) => {
    parseSeq.current++
    setParseText(value)
    setParseResult(undefined)
    setParsing(false)
  }

  const importFile = async (file: File) => {
    if (file.size > MAX_PARSE_BYTES) {
      message.error('文件过大（上限 2MB）')
      return false
    }
    try {
      const text = await file.text()
      if (text.length > MAX_PARSE_BYTES) {
        message.error('文件过大（上限 2MB）')
        return false
      }
      editParseText(prev => (prev.trim() ? `${prev.replace(/\s*$/, '')}\n${text}` : text))
    } catch {
      message.error('读取文件失败')
    }
    return false
  }

  const clearParse = () => editParseText('')

  const validRows = useMemo(
    () => rows.filter(r => r.targetId && r.models.length > 0),
    [rows],
  )
  const modelCount = validRows.reduce((n, r) => n + r.models.length, 0)
  const planned = modelCount * Number(count)
  const wrongProtocol = useMemo(() => validRows.filter(r => {
    const t = targets.find(x => x.id === r.targetId)
    return !!t && t.protocol !== 'auto' && t.protocol !== 'claude'
  }), [validRows, targets])
  const parseTsCounts = useMemo(() => {
    const counts = { withTs: 0, withoutTs: 0 }
    for (const item of parseResult?.items || []) {
      if (!item.signature) continue
      if (item.signature.signedAtUtc8) counts.withTs++
      else counts.withoutTs++
    }
    return counts
  }, [parseResult])

  const setRow = (i: number, patch: Partial<Row>) => {
    setRows(prev => prev.map((r, idx) => idx === i ? { ...r, ...patch } : r))
  }

  const submit = async () => {
    if (!validRows.length) return message.error('请至少选择一个上游和模型')
    // 高级参数折叠后字段可能未挂载，读取完整 store 保留填写的值。
    const v = form.getFieldsValue(true)
    const maxTokens = Number(v.maxTokens || 16000)
    if (v.thinking !== 'off' && maxTokens < 1025) {
      return message.error('启用 thinking 时 max_tokens 不能小于 1025')
    }
    setSubmitting(true)
    try {
      const res = await api.createRun('claude_signature', {
        targets: validRows.map(r => ({
          targetId: r.targetId,
          models: r.models,
          authMode: r.authMode,
          label: r.label || undefined,
        })),
        count: Number(v.count || 5),
        concurrency: Number(v.concurrency || 2),
        delayMs: Number(v.delayMs ?? 1000),
        timeoutMs: Number(v.timeoutSec || 180) * 1000,
        maxTokens,
        thinking: v.thinking || 'auto',
        budgetTokens: Number(v.budgetTokens || 4096),
        effort: v.effort || '',
        prompts: String(v.prompts || '').split(/\r?\n/).map((s: string) => s.trim()).filter(Boolean),
        retry: {
          maxRetries: Number(v.maxRetries ?? 2),
          backoffMs: Number(v.backoffMs ?? 800),
          maxBackoffMs: Number(v.maxBackoffMs ?? 5000),
          retryOn429: !!v.retryOn429,
          retryOn5xx: !!v.retryOn5xx,
          retryOnNetwork: !!v.retryOnNetwork,
        },
      })
      message.success('签名核验已启动')
      qc.invalidateQueries({ queryKey: ['runs'] })
      navigate(`/runs/${res.id}`)
    } catch (e: any) {
      message.error(e?.message || '启动失败')
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <>
      <PageHeader
        title={<Space><SafetyCertificateOutlined /> 新建 signature 签名核验</Space>}
        extra={<Button icon={<FileSearchOutlined />} onClick={() => setParseOpen(true)}>解析已有签名</Button>}
      />

      <Form
        form={form}
        layout="vertical"
        initialValues={{
          count: 5,
          concurrency: 2,
          delayMs: 1000,
          timeoutSec: 180,
          maxTokens: 16000,
          thinking: 'auto',
          budgetTokens: 4096,
          effort: '',
          maxRetries: 2,
          backoffMs: 800,
          maxBackoffMs: 5000,
          retryOn429: true,
          retryOn5xx: true,
          retryOnNetwork: true,
        }}
      >
        <div className="panel">
          <div className="panel-title">1. 测试目标</div>
          {rows.map((row, i) => {
            const target = targets.find(x => x.id === row.targetId)
            const wrong = !!target && target.protocol !== 'auto' && target.protocol !== 'claude'
            return (
              <div className="case-card" key={i}>
                <Row gutter={[10, 10]} align="middle">
                  <Col xs={24} lg={8}>
                    <TargetSelect
                      value={row.targetId}
                      targets={targets}
                      placeholder={`目标 ${i + 1}`}
                      onChange={v => {
                        const t = targets.find(x => x.id === v)
                        setRow(i, { targetId: v, models: [], label: autoTargetLabel(row, t, targets) })
                      }}
                    />
                  </Col>
                  <Col xs={24} lg={8}>
                    <ModelMultiSelect
                      targetId={row.targetId}
                      value={row.models}
                      onChange={v => setRow(i, { models: v || [] })}
                    />
                  </Col>
                  <Col xs={12} lg={3}>
                    <Select
                      value={row.authMode}
                      onChange={v => setRow(i, { authMode: v })}
                      options={[
                        { value: 'auto', label: '认证 auto' },
                        { value: 'api-key', label: 'x-api-key' },
                        { value: 'bearer', label: 'Bearer' },
                      ]}
                      style={{ width: '100%' }}
                    />
                  </Col>
                  <Col xs={12} lg={3}>
                    <Input value={row.label} onChange={e => setRow(i, { label: e.target.value })} placeholder="标签（可选）" />
                  </Col>
                  <Col flex="auto" style={{ textAlign: 'right' }}>
                    {wrong && <Tag color="orange">非 Claude 协议将被跳过</Tag>}
                    <Button
                      danger
                      type="text"
                      icon={<DeleteOutlined />}
                      disabled={rows.length === 1}
                      onClick={() => setRows(prev => prev.filter((_, idx) => idx !== i))}
                    />
                  </Col>
                </Row>
              </div>
            )
          })}
          <Button type="dashed" block icon={<PlusOutlined />} onClick={() => setRows(prev => [...prev, emptyRow()])}>
            添加上游
          </Button>
          {wrongProtocol.length > 0 && (
            <Alert
              style={{ marginTop: 10 }}
              type="warning"
              showIcon
              message="部分上游不是 Claude Messages 协议"
              description="这些模型启动后会被标记为未执行；请在「上游」中改为 Claude 协议，或使用 claude-* 模型名配合 auto 协议。"
            />
          )}
        </div>

        <div className="panel">
          <div className="panel-title">2. 请求参数</div>
          <Row gutter={[16, 10]}>
            <Col xs={12} lg={4}><Form.Item name="count" label="每模型请求次数" style={{ marginBottom: 0 }}><InputNumber min={1} max={100} style={{ width: '100%' }} /></Form.Item></Col>
            <Col xs={12} lg={4}><Form.Item name="concurrency" label="模型并发" style={{ marginBottom: 0 }}><InputNumber min={1} max={16} style={{ width: '100%' }} /></Form.Item></Col>
          </Row>
          <Collapse
            ghost
            style={{ marginTop: 6 }}
            items={[{
              key: 'advanced',
              label: '高级参数',
              forceRender: true,
              children: (
                <>
                  <Row gutter={[16, 10]}>
                    <Col xs={12} lg={4}><Form.Item name="delayMs" label="请求间隔 ms"><InputNumber min={0} max={60000} style={{ width: '100%' }} /></Form.Item></Col>
                    <Col xs={12} lg={4}><Form.Item name="timeoutSec" label="单请求超时（秒）"><InputNumber min={5} max={900} style={{ width: '100%' }} /></Form.Item></Col>
                    <Col xs={12} lg={4}><Form.Item name="maxTokens" label="max_tokens"><InputNumber min={256} max={128000} style={{ width: '100%' }} /></Form.Item></Col>
                    <Col xs={12} lg={4}>
                      <Form.Item name="thinking" label="thinking 模式">
                        <Select options={THINKING_OPTIONS} />
                      </Form.Item>
                    </Col>
                    <Col xs={12} lg={4}>
                      <Form.Item name="budgetTokens" label="budget_tokens">
                        <InputNumber min={1024} max={128000} style={{ width: '100%' }} disabled={thinking === 'adaptive' || thinking === 'off'} />
                      </Form.Item>
                    </Col>
                    <Col xs={12} lg={4}>
                      <Form.Item name="effort" label="output_config.effort">
                        <Select options={EFFORT_OPTIONS} />
                      </Form.Item>
                    </Col>
                  </Row>
                  <Row gutter={[16, 10]}>
                    <Col xs={12} lg={4}><Form.Item name="maxRetries" label="最大重试"><InputNumber min={0} max={5} style={{ width: '100%' }} /></Form.Item></Col>
                    <Col xs={12} lg={4}><Form.Item name="backoffMs" label="退避基数 ms"><InputNumber min={0} max={60000} style={{ width: '100%' }} /></Form.Item></Col>
                    <Col xs={12} lg={4}><Form.Item name="maxBackoffMs" label="最大退避 ms"><InputNumber min={0} max={120000} style={{ width: '100%' }} /></Form.Item></Col>
                    <Col xs={8} lg={3}><Form.Item name="retryOn429" label="重试 429" valuePropName="checked"><Switch /></Form.Item></Col>
                    <Col xs={8} lg={3}><Form.Item name="retryOn5xx" label="重试 5xx" valuePropName="checked"><Switch /></Form.Item></Col>
                    <Col xs={8} lg={3}><Form.Item name="retryOnNetwork" label="重试网络错误" valuePropName="checked"><Switch /></Form.Item></Col>
                  </Row>
                  <Row gutter={[16, 10]}>
                    <Col xs={24} lg={15}>
                      <Form.Item name="prompts" label="基础提示词（每行一条，可选）">
                        <Input.TextArea autoSize={{ minRows: 1, maxRows: 4 }} placeholder="留空自动生成；每行一个基础提示词，按请求轮换" />
                      </Form.Item>
                    </Col>
                  </Row>
                  {thinking === 'off' && (
                    <Alert
                      type="warning"
                      showIcon
                      message="thinking 已关闭"
                      description="关闭 thinking 后模型不会返回签名，本次结果会以“证据不足”为主。"
                    />
                  )}
                </>
              ),
            }]}
          />
        </div>

        <div className="panel" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 12 }}>
          <SummaryLine items={[
            { label: '模型', value: modelCount },
            { label: '预计请求', value: planned },
            { label: '模型并发', value: concurrency },
          ]} />
          <Tooltip title={!modelCount ? '请先选择上游和模型' : ''}>
            <Button
              type="primary"
              size="large"
              icon={<PlayCircleOutlined />}
              loading={submitting}
              disabled={!modelCount}
              onClick={submit}
            >
              启动签名核验
            </Button>
          </Tooltip>
        </div>
      </Form>

      <Drawer
        open={parseOpen}
        onClose={() => setParseOpen(false)}
        width={860}
        title="离线解析签名"
      >
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          <Input.TextArea
            className="code-input"
            autoSize={{ minRows: 6, maxRows: 14 }}
            value={parseText}
            onChange={e => editParseText(e.target.value)}
            placeholder="每行一个签名；空行和以 # 开头的行会被忽略，也可以导入 txt。"
          />
          <Space wrap>
            <Upload accept=".txt,.sig,text/plain" showUploadList={false} beforeUpload={importFile}>
              <Button icon={<UploadOutlined />}>导入 txt</Button>
            </Upload>
            <Button type="primary" loading={parsing} onClick={runParse}>解析</Button>
            <Button onClick={clearParse}>清空</Button>
            {parseResult && (
              <Space size={6}>
                <Tag>共 {parseResult.summary.total}</Tag>
                <Tag color="green">成功 {parseResult.summary.ok}</Tag>
                {!!parseResult.summary.failed && <Tag color="red">失败 {parseResult.summary.failed}</Tag>}
                {parseTsCounts.withTs > 0 && (
                  <Tag color="green">有时间戳 {parseTsCounts.withTs}</Tag>
                )}
                {parseTsCounts.withoutTs > 0 && (
                  <Tag color="orange">无时间戳 {parseTsCounts.withoutTs}</Tag>
                )}
              </Space>
            )}
          </Space>
          {parseResult?.items.map((item, i) => (
            item.error ? (
              <Alert
                key={`${item.label}-${i}`}
                type="error"
                showIcon
                message={`${item.label} 解析失败`}
                description={item.error}
              />
            ) : item.signature ? (
              <div key={`${item.label}-${i}`}>
                <div className="field-label">{item.label}</div>
                <SignatureDetails sig={item.signature} index={i} />
              </div>
            ) : null
          ))}
        </Space>
      </Drawer>
    </>
  )
}
