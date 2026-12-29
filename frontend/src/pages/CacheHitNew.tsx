import { useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useQueryClient } from '@tanstack/react-query'
import {
  Alert, Button, Col, Collapse, Form, Input, InputNumber, Row, Select, Space, Switch, message,
} from 'antd'
import { DatabaseOutlined, PlayCircleOutlined } from '@ant-design/icons'
import { api } from '../api'
import { PageHeader, SummaryLine } from '../components/common'
import { TargetRowsEditor, useTargets, type TargetRow } from '../components/TargetModel'
import { modelFamily } from '../tokenmeta'
import { expandTargetLabel } from '../format'
import { buildRetryConfig } from '../retry'
import type { Target } from '../types'

type ExpandedTarget = {
  targetId: string
  model: string
  protocol: string
  label?: string
}

// 与后端 model.InferProtocol 保持一致，提前提示 auto 渠道实际会走哪种协议。
function inferProtocol(protocol: string, model: string): string {
  if (protocol && protocol !== 'auto') return protocol
  const fam = modelFamily(model)
  if (fam === 'claude') return 'claude'
  if (fam === 'gemini') return 'gemini'
  return 'openai'
}

export default function CacheHitNew() {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const [form] = Form.useForm()
  const [submitting, setSubmitting] = useState(false)
  const { data: channels = [] } = useTargets()
  const channelMap = useMemo(() => {
    const map: Record<string, Target> = {}
    for (const c of channels) map[c.id] = c
    return map
  }, [channels])

  const targets = (Form.useWatch('targets', form) || []) as TargetRow[]
  const count = Form.useWatch('count', form) || 5
  const concurrency = Form.useWatch('concurrency', form) || 5
  const warmup = Form.useWatch('warmup', form) ?? true
  const autoPrompt = Form.useWatch('autoPrompt', form) ?? true

  const expanded = useMemo<ExpandedTarget[]>(() => {
    const out: ExpandedTarget[] = []
    for (const t of targets) {
      if (!t.targetId) continue
      const channel = channelMap[t.targetId]
      const models = (t.models || []).map(m => m.trim()).filter(Boolean)
      for (const model of models) {
        out.push({
          targetId: t.targetId,
          model,
          protocol: inferProtocol(channel?.protocol || t.protocol || 'auto', model),
          label: expandTargetLabel(t.label, models.length, model),
        })
      }
    }
    return out
  }, [targets, channelMap])

  const unsupported = useMemo(
    () => expanded.filter(t => t.protocol !== 'auto' && t.protocol !== 'openai' && t.protocol !== 'gemini'),
    [expanded],
  )
  const planned = expanded.length * Number(count || 0) + (warmup ? expanded.length : 0)

  const submit = async (v: any) => {
    if (!expanded.length) return message.error('请至少配置一个上游和模型')
    if (unsupported.length === expanded.length) return message.error('缓存命中测试仅支持 OpenAI（Chat Completions / Responses）与 Gemini（generateContent）协议')
    setSubmitting(true)
    try {
      const config = {
        targets: expanded,
        apiStyle: v.apiStyle || 'chat',
        count: Number(v.count),
        concurrency: Number(v.concurrency),
        warmup: !!v.warmup,
        warmupWaitMs: Number(v.warmupWaitMs ?? 1000),
        cacheKey: (v.cacheKey || '').trim(),
        systemPrompt: v.autoPrompt ? '' : (v.systemPrompt || '').trim(),
        prefixRepeat: Number(v.prefixRepeat || 80),
        userPrompt: (v.userPrompt || '').trim(),
        maxOutputTokens: Number(v.maxOutputTokens || 256),
        timeoutMs: Number(v.timeoutSec || 120) * 1000,
        retry: buildRetryConfig(v, { maxRetries: 0, backoffMs: 800 }),
        capture: !!v.capture,
        regionHeaderRegex: (v.regionHeaderRegex || '').trim(),
        regionValueRegex: (v.regionValueRegex || '').trim(),
        varyInput: v.varyInput !== false,
        anomaly: {
          enabled: v.anomalyEnabled !== false,
          minSamples: Number(v.anomalyMinSamples || 10),
          ratioPrecision: Number(v.anomalyRatioPrecision || 3),
          concentrationThresholdPct: Number(v.anomalyConcentrationPct || 50),
          minDistinctInputs: Number(v.anomalyMinDistinctInputs || 2),
          maxSimpleDenominator: Number(v.anomalyMaxSimpleDenominator || 20),
          zeroThinkingMinPromptTokens: Number(v.anomalyZeroThinkingMinTokens ?? 30000),
        },
      }
      const res = await api.createRun('cache_hit', config)
      message.success('缓存命中测试已启动')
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
      <PageHeader title={<Space><DatabaseOutlined /> 新建缓存命中测试</Space>} />
      <Form
        form={form}
        layout="vertical"
        onFinish={submit}
        initialValues={{
          targets: [{ targetId: '', model: '', models: [], label: '', tokenizer: 'auto', protocol: 'auto' }],
          apiStyle: 'chat',
          count: 5, concurrency: 5, warmup: true, warmupWaitMs: 1000,
          cacheKey: '', autoPrompt: true, prefixRepeat: 80, systemPrompt: '',
          userPrompt: 'Reply with only: OK', maxOutputTokens: 256, timeoutSec: 120,
          capture: false, regionHeaderRegex: '', regionValueRegex: '',
          varyInput: true, anomalyEnabled: true, anomalyMinSamples: 10,
          anomalyRatioPrecision: 3, anomalyConcentrationPct: 50,
          anomalyMinDistinctInputs: 2, anomalyMaxSimpleDenominator: 20,
          anomalyZeroThinkingMinTokens: 30000,
          maxRetries: 0, backoffMs: 800, maxBackoffMs: 5000, retryOn429: true, retryOn5xx: true, retryOnNetwork: true,
        }}
      >
        <div className="panel">
          <div className="panel-title">1. 目标与模型</div>
          <Form.Item name="targets" rules={[{ required: true }]}>
            <TargetRowsEditor autoFromTarget multiModel />
          </Form.Item>
          {!!unsupported.length && (
            <Alert
              type="warning"
              showIcon
              message="这些目标协议暂不支持缓存命中测试，启动后会被跳过"
              description={unsupported.map(t => `${t.label || t.model}（${t.protocol}）`).join('、')}
            />
          )}
        </div>

        <div className="panel">
          <div className="panel-title">2. 缓存场景</div>
          <Row gutter={[14, 6]}>
            <Col xs={12} lg={4}>
              <Form.Item name="apiStyle" label="接口（OpenAI）">
                <Select options={[{ value: 'chat', label: 'Chat Completions' }, { value: 'responses', label: 'Responses' }]} />
              </Form.Item>
            </Col>
            <Col xs={12} lg={4}><Form.Item name="count" label="每模型请求数"><InputNumber min={1} max={200} style={{ width: '100%' }} /></Form.Item></Col>
            <Col xs={12} lg={4}><Form.Item name="concurrency" label="并发"><InputNumber min={1} max={64} style={{ width: '100%' }} /></Form.Item></Col>
            <Col xs={12} lg={4}><Form.Item name="warmup" label="预热" valuePropName="checked"><Switch /></Form.Item></Col>
            <Col xs={12} lg={4}><Form.Item name="warmupWaitMs" label="预热后等待 ms"><InputNumber min={0} max={60000} style={{ width: '100%' }} /></Form.Item></Col>
            <Col xs={24} lg={8}><Form.Item name="cacheKey" label="prompt_cache_key（仅 OpenAI，可选）"><Input placeholder="留空不发送" /></Form.Item></Col>
            <Col xs={12} lg={4}><Form.Item name="varyInput" label="变长输入对照" valuePropName="checked"><Switch /></Form.Item></Col>
          </Row>
        </div>

        <div className="panel">
          <div className="panel-title">3. 共享前缀与提示词</div>
          <Row gutter={[14, 6]} align="middle">
            <Col xs={12} lg={4}><Form.Item name="autoPrompt" label="自动长前缀" valuePropName="checked"><Switch /></Form.Item></Col>
            {autoPrompt ? (
              <Col xs={12} lg={4}><Form.Item name="prefixRepeat" label="前缀重复次数"><InputNumber min={1} max={500} style={{ width: '100%' }} /></Form.Item></Col>
            ) : null}
          </Row>
          {!autoPrompt && (
            <Form.Item name="systemPrompt" label="System Prompt" rules={[{ required: true, message: '请填写 System Prompt，或开启自动长前缀' }]}>
              <Input.TextArea rows={5} placeholder="所有实测请求共用这段前缀" />
            </Form.Item>
          )}
          <Form.Item name="userPrompt" label="User Prompt">
            <Input.TextArea rows={2} placeholder="每次请求会追加序号与随机 nonce" />
          </Form.Item>
        </div>

        <div className="panel">
          <Collapse
            ghost
            items={[{
              key: 'advanced',
              label: '高级：超时、重试与 Region 正则',
              children: (
                <>
                  <Row gutter={[14, 6]}>
                    <Col xs={12} lg={4}><Form.Item name="maxOutputTokens" label="输出上限"><InputNumber min={1} max={4096} style={{ width: '100%' }} /></Form.Item></Col>
                    <Col xs={12} lg={4}><Form.Item name="timeoutSec" label="单请求超时（秒）"><InputNumber min={5} max={900} style={{ width: '100%' }} /></Form.Item></Col>
                    <Col xs={12} lg={4}><Form.Item name="capture" label="保存正文" valuePropName="checked"><Switch /></Form.Item></Col>
                    <Col xs={12} lg={4}><Form.Item name="maxRetries" label="最大重试"><InputNumber min={0} max={5} style={{ width: '100%' }} /></Form.Item></Col>
                    <Col xs={12} lg={4}><Form.Item name="backoffMs" label="退避基数 ms"><InputNumber min={0} max={60000} style={{ width: '100%' }} /></Form.Item></Col>
                    <Col xs={12} lg={4}><Form.Item name="maxBackoffMs" label="最大退避 ms"><InputNumber min={0} max={120000} style={{ width: '100%' }} /></Form.Item></Col>
                  </Row>
                  <Row gutter={[14, 6]}>
                    <Col xs={8} lg={3}><Form.Item name="retryOn429" label="429" valuePropName="checked"><Switch /></Form.Item></Col>
                    <Col xs={8} lg={3}><Form.Item name="retryOn5xx" label="5xx" valuePropName="checked"><Switch /></Form.Item></Col>
                    <Col xs={8} lg={3}><Form.Item name="retryOnNetwork" label="网络" valuePropName="checked"><Switch /></Form.Item></Col>
                  </Row>
                  <Row gutter={[14, 6]}>
                    <Col xs={12} lg={3}><Form.Item name="anomalyEnabled" label="异常检测" valuePropName="checked"><Switch /></Form.Item></Col>
                    <Col xs={12} lg={4}><Form.Item name="anomalyMinSamples" label="异常最小样本数"><InputNumber min={2} max={200} style={{ width: '100%' }} /></Form.Item></Col>
                    <Col xs={12} lg={4}><Form.Item name="anomalyRatioPrecision" label="比例分桶小数位"><InputNumber min={1} max={8} style={{ width: '100%' }} /></Form.Item></Col>
                    <Col xs={12} lg={4}><Form.Item name="anomalyConcentrationPct" label="集中度阈值 %"><InputNumber min={1} max={100} style={{ width: '100%' }} /></Form.Item></Col>
                    <Col xs={12} lg={4}><Form.Item name="anomalyMinDistinctInputs" label="最小不同输入数"><InputNumber min={1} max={20} style={{ width: '100%' }} /></Form.Item></Col>
                    <Col xs={12} lg={4}><Form.Item name="anomalyMaxSimpleDenominator" label="约分分母上限"><InputNumber min={1} max={1000} style={{ width: '100%' }} /></Form.Item></Col>
                    <Col xs={12} lg={4}><Form.Item name="anomalyZeroThinkingMinTokens" label="零思考最小 prompt Token"><InputNumber min={0} max={1000000} step={1000} style={{ width: '100%' }} /></Form.Item></Col>
                  </Row>
                  <Row gutter={[14, 6]}>
                    <Col xs={24} lg={12}>
                      <Form.Item name="regionHeaderRegex" label="Region 头名正则">
                        <Input className="code-input" placeholder="留空使用默认（region/location/zone/area/geo/colo）" />
                      </Form.Item>
                    </Col>
                    <Col xs={24} lg={12}>
                      <Form.Item name="regionValueRegex" label="Region 值正则（每行一条）">
                        <Input.TextArea className="code-input" rows={3} placeholder="留空使用内置 AWS/GCP/Azure/阿里云规则" />
                      </Form.Item>
                    </Col>
                  </Row>
                </>
              ),
            }]}
          />
        </div>

        <div className="panel" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 12 }}>
          <SummaryLine items={[
            { label: '模型', value: expanded.length },
            { label: '计划请求', value: planned },
            { label: '并发', value: concurrency },
          ]} />
          <Button type="primary" size="large" icon={<PlayCircleOutlined />} htmlType="submit" loading={submitting}>
            启动缓存测试
          </Button>
        </div>
      </Form>
    </>
  )
}
