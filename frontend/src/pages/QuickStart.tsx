import { useEffect, useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Alert, Button, Cascader, Checkbox, Col, Form, Input, Row, Select, Space, Spin, Switch, Tag, message,
} from 'antd'
import { PlayCircleOutlined, ProjectOutlined, ReloadOutlined, RocketOutlined } from '@ant-design/icons'
import { api } from '../api'
import { PageHeader } from '../components/common'
import { useTargets } from '../components/TargetModel'
import { ScheduleModuleConfig, pruneHiddenFields, type ModuleConfigContext } from '../components/ScheduleModuleConfigs'
import { isAuthenticityHostedReady } from '../authenticity'
import { kindLabel } from '../format'
import type { Kind, QuickScheme, TokenFamilyNode } from '../types'

// 与 TargetFormModal 相同：Token 口径只选到平台/家族层，模型级由审计自动匹配。
function familyOptions(nodes?: TokenFamilyNode[], depth = 0): any[] {
  return (nodes || []).map(n => ({
    value: n.key,
    label: n.label,
    children: depth < 1 && n.children?.length ? familyOptions(n.children, depth + 1) : undefined,
  }))
}

export default function QuickStart() {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const [form] = Form.useForm()
  const [submitting, setSubmitting] = useState(false)
  const [fetchingModels, setFetchingModels] = useState(false)
  const [modelOptions, setModelOptions] = useState<{ value: string; label: string }[]>([])
  const [modelsFetchedFor, setModelsFetchedFor] = useState('')
  const [advanced, setAdvanced] = useState(false)
  const [moduleConfigs, setModuleConfigs] = useState<Record<string, any>>({})
  const [moduleErrors, setModuleErrors] = useState<Record<string, string>>({})
  const selectedSchemeId = Form.useWatch('schemeId', form)
  const watchedBaseUrl = Form.useWatch('baseUrl', form)
  const selectedModules = (Form.useWatch('modules', form) || []) as Kind[]
  const { data: meta } = useQuery({ queryKey: ['meta'], queryFn: api.meta })
  const { data: schemeData, isLoading: schemesLoading } = useQuery({ queryKey: ['quickSchemes'], queryFn: api.quickSchemes })
  const { data: targets = [] } = useTargets()
  const { data: promptData } = useQuery({ queryKey: ['prompts'], queryFn: api.prompts })
  const { data: attackData } = useQuery({ queryKey: ['attacks'], queryFn: api.attacks })
  const { data: authConfig, isLoading: authConfigLoading } = useQuery({ queryKey: ['authenticityConfig'], queryFn: api.authenticityConfig })
  const { data: imageConfig, isLoading: imageConfigLoading } = useQuery({ queryKey: ['imageDetectionConfig'], queryFn: api.imageDetectionConfig })
  const schemes = schemeData?.items || []
  const selectedScheme = useMemo(
    () => schemes.find((s: QuickScheme) => s.id === selectedSchemeId),
    [schemes, selectedSchemeId],
  )

  useEffect(() => {
    if (modelsFetchedFor && watchedBaseUrl !== modelsFetchedFor) {
      setModelOptions([])
      setModelsFetchedFor('')
      form.setFieldsValue({ models: [] })
    }
  }, [watchedBaseUrl, modelsFetchedFor, form])
  const moduleOptions = useMemo(
    () => (meta?.kinds || []).map(k => ({ value: k.kind as Kind, label: k.title || kindLabel(k.kind) })),
    [meta],
  )
  const moduleTitle = (kind: string) =>
    moduleOptions.find(m => m.value === kind)?.label || kindLabel(kind)
  const configCtx: ModuleConfigContext = useMemo(() => {
    const hosted = authConfig?.settings
    const hostedReady = isAuthenticityHostedReady(hosted)
    const adv: Record<string, any> = (authConfig?.advisorDefaults || {}) as Record<string, any>
    const authenticityDefaults: Record<string, any> = {
      'hosted.enabled': !!(hosted?.defaultEnabled && hostedReady),
    }
    for (const [key, value] of Object.entries(adv)) {
      if (key === 'advisorMaxTokens') continue
      if (value !== undefined && value !== null && value !== '') {
        authenticityDefaults[`advisor.${key}`] = value
      }
    }
    const bt = authConfig?.builtinToolDefaults
    if (bt) {
      for (const key of ['prompt', 'expected', 'maxTokens', 'thinkingLevel', 'timeoutMs'] as const) {
        const value = bt[key]
        if (value !== undefined && value !== null) authenticityDefaults[`builtinTool.${key}`] = value
      }
    }
    const st = authConfig?.streamDefaults
    if (st) {
      for (const key of ['prompt', 'maxTokens', 'timeoutMs', 'minTotalMs', 'burstWindowMs', 'count'] as const) {
        const value = st[key]
        if (value !== undefined && value !== null) authenticityDefaults[`stream.${key}`] = value
      }
    }
    return {
      prompts: promptData?.items || [],
      attacks: attackData?.items || [],
      tokenizerStrategies: meta?.tokenizerStrategies || [],
      targets: targets.map(t => ({ id: t.id, name: t.name })),
      moduleDefaults: {
        authenticity: authenticityDefaults,
        image_detection: { 'signature.online': !!imageConfig?.settings?.hasKey },
      },
    }
  }, [promptData, attackData, meta, targets, authConfig, imageConfig])

  const fetchModels = async () => {
    const v = form.getFieldsValue()
    const baseUrl = String(v.baseUrl || '').trim()
    const apiKey = String(v.apiKey || '').trim()
    if (!baseUrl) return message.error('请先输入 URL')
    if (!apiKey) return message.error('请先输入 Key')
    setFetchingModels(true)
    try {
      const res = await api.testTarget({ baseUrl, apiKey, protocol: 'auto' })
      if (!res?.ok) throw new Error(res?.error || '获取模型失败')
      const ids = Array.from(new Set((res.models || []).map((m: any) => String(m.id || '')).filter(Boolean))) as string[]
      setModelOptions(ids.map(id => ({ value: id, label: id })))
      setModelsFetchedFor(baseUrl)
      if (ids.length) message.success(`获取到 ${ids.length} 个模型`)
      else message.warning('接口未返回可用模型，可手动输入模型名')
    } catch (e: any) {
      message.error(e?.message || '获取模型失败')
    } finally {
      setFetchingModels(false)
    }
  }

  const submit = async () => {
    const v = form.getFieldsValue()
    if (!String(v.baseUrl || '').trim()) return message.error('请输入 URL')
    if (!String(v.apiKey || '').trim()) return message.error('请输入 Key')
    const models = Array.from(new Set((v.models || []).map((m: string) => String(m || '').trim()).filter(Boolean))) as string[]
    if (!models.length) return message.error('请至少选择一个测试模型')
    let modules: Kind[] = []
    let configsPayload: Record<string, any> = {}
    if (advanced) {
      modules = (v.modules || []) as Kind[]
      if (!modules.length) return message.error('请至少选择一个测试项目')
      if (modules.includes('authenticity') && authConfigLoading) return message.error('模型真实性配置加载中，请稍后重试')
      if (modules.includes('image_detection') && imageConfigLoading) return message.error('生图检测配置加载中，请稍后重试')
      if (modules.includes('authenticity') &&
        moduleConfigs.authenticity?.hosted?.enabled === true &&
        !isAuthenticityHostedReady(authConfig?.settings)) {
        return message.error('已启用工具调用，但设置中尚未配置 MCP / 证明页，请先到“设置 → 模型真实性 / 工具调用”完成配置')
      }
      for (const kind of modules) {
        if (moduleErrors[kind]) return message.error(`${moduleTitle(kind)}：${moduleErrors[kind]}`)
      }
      for (const kind of modules) {
        const cfg = moduleConfigs[kind]
        if (cfg && typeof cfg === 'object' && Object.keys(cfg).length > 0) {
          const cleaned = pruneHiddenFields(kind, cfg, configCtx)
          if (cleaned && Object.keys(cleaned).length > 0) configsPayload[kind] = cleaned
        }
      }
    } else if (!v.schemeId) {
      return message.error('请选择测试方案')
    }
    setSubmitting(true)
    try {
      const res = await api.quickStart({
        name: String(v.name || '').trim() || undefined,
        baseUrl: String(v.baseUrl || '').trim(),
        apiKey: String(v.apiKey || '').trim(),
        tokenFamily: (v.tokenFamilyPath || []).join('/'),
        schemeId: advanced ? undefined : v.schemeId,
        models,
        modules: advanced ? modules : undefined,
        moduleConfigs: advanced ? configsPayload : undefined,
      })
      // Key 只用于本次请求，提交后立即清空输入框。
      form.setFieldsValue({ apiKey: '' })
      qc.invalidateQueries({ queryKey: ['runs'] })
      message.success(`已创建 ${res.runs.length} 个测试项目，正在后台执行`)
      navigate('/runs')
    } catch (e: any) {
      message.error(e?.message || '启动失败')
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <>
      <PageHeader
        title={<Space><RocketOutlined /> 快速开始</Space>}
        extra={[
          <Button key="config" icon={<ProjectOutlined />} onClick={() => navigate('/project-configs')}>项目配置</Button>,
        ]}
      />
      <div className="panel">
        <Form form={form} layout="vertical" initialValues={{ tokenFamilyPath: [] }}>
          <Row gutter={[14, 0]}>
            <Col xs={24} lg={12}>
              <Form.Item name="name" label="测试名称（可选）">
                <Input placeholder="留空将自动生成，例如：快速测试 · 方案名 · 时间" />
              </Form.Item>
            </Col>
            <Col xs={24} lg={12}>
              <Form.Item name="tokenFamilyPath" label="Token 统计口径">
                <Cascader
                  options={familyOptions(meta?.tokenFamilies)}
                  allowClear
                  changeOnSelect
                  placeholder="未标注（按模型名匹配基准）"
                  expandTrigger="hover"
                />
              </Form.Item>
            </Col>
          </Row>
          <Row gutter={[14, 0]}>
            <Col xs={24} lg={12}>
              <Form.Item name="baseUrl" label="URL" rules={[{ required: true, message: '请输入 URL' }]}>
                <Input placeholder="https://api.example.com 或 http://127.0.0.1:3000" />
              </Form.Item>
            </Col>
            <Col xs={24} lg={12}>
              <Form.Item name="apiKey" label="Key" rules={[{ required: true, message: '请输入 Key' }]}>
                <Input.Password placeholder="sk-...（仅本次使用，不保存）" autoComplete="new-password" />
              </Form.Item>
            </Col>
          </Row>
          <Form.Item label="测试模型" required style={{ marginBottom: 18 }}>
            <Space.Compact style={{ width: '100%' }}>
              <Form.Item
                name="models"
                noStyle
                rules={[{ required: true, message: '请至少选择一个测试模型' }]}
              >
                <Select
                  mode="tags"
                  tokenSeparators={[',', ' ', '\n']}
                  options={modelOptions}
                  placeholder="点击右侧获取模型，或手动输入模型名后回车，可多选"
                  style={{ width: '100%' }}
                />
              </Form.Item>
              <Button icon={<ReloadOutlined />} loading={fetchingModels} onClick={fetchModels}>获取模型</Button>
            </Space.Compact>
          </Form.Item>
          <div className="case-card" style={{ marginBottom: 14, display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 12 }}>
            <div>
              <b>高级选项</b>
              <div className="muted" style={{ fontSize: 12, marginTop: 2 }}>直接选择并配置测试项目，无需指定测试方案</div>
            </div>
            <Switch checked={advanced} onChange={v => setAdvanced(v)} aria-label="高级选项" />
          </div>
          {!advanced && (<>
          <Form.Item name="schemeId" label="测试方案" rules={[{ required: true, message: '请选择测试方案' }]}>
            <Select
              loading={schemesLoading}
              placeholder={schemes.length ? '选择预配置的测试方案' : '还没有测试方案，请先到项目配置创建'}
              optionFilterProp="label"
              showSearch
              options={schemes.map((s: QuickScheme) => ({
                value: s.id,
                label: s.name,
                scheme: s,
              }))}
              optionRender={(option: any) => {
                const s = option.data.scheme as QuickScheme
                return (
                  <Space direction="vertical" size={2} style={{ padding: '2px 0' }}>
                    <span style={{ fontWeight: 600 }}>{s.name}</span>
                    <span className="muted" style={{ fontSize: 12 }}>
                      {(s.modules || []).map((k: Kind) => kindLabel(k)).join(' / ')}
                    </span>
                  </Space>
                )
              }}
            />
          </Form.Item>
          {!schemes.length && !schemesLoading && (
            <Alert
              type="warning"
              showIcon
              style={{ marginBottom: 14 }}
              message="暂无测试方案"
              description="请先到「项目配置」创建测试方案，配置测试项目及模块参数；测试模型在快速开始中选择。"
              action={<Button size="small" onClick={() => navigate('/project-configs')}>去项目配置</Button>}
            />
          )}
          {selectedScheme && (
            <div className="case-card" style={{ marginBottom: 14 }}>
              <div style={{ fontWeight: 600, marginBottom: 6 }}>{selectedScheme.name}</div>
              {selectedScheme.description && (
                <div className="muted" style={{ fontSize: 12, marginBottom: 8 }}>{selectedScheme.description}</div>
              )}
              <Space direction="vertical" size={6} style={{ width: '100%' }}>
                <div>
                  <span className="muted" style={{ fontSize: 12, marginRight: 8 }}>测试项目</span>
                  <Space size={4} wrap>
                    {(selectedScheme.modules || []).map(k => <Tag key={k} color="blue">{kindLabel(k)}</Tag>)}
                  </Space>
                </div>
              </Space>
            </div>
          )}
          </>)}
          {advanced && (
            <div>
              <Form.Item name="modules" label="测试项目" rules={[{ required: true, message: '请至少选择一个测试项目' }]}>
                <Checkbox.Group options={moduleOptions} />
              </Form.Item>
              {selectedModules.length > 0 && (
                <div style={{ marginTop: 8 }}>
                  <div className="field-label" style={{ marginBottom: 6 }}>项目配置（选中测试项目后自动展开）</div>
                  {selectedModules.map(kind => {
                    const configLoading = (kind === 'authenticity' && authConfigLoading) ||
                      (kind === 'image_detection' && imageConfigLoading)
                    if (configLoading) {
                      return (
                        <div className="case-card" key={kind} style={{ marginBottom: 8 }}>
                          <div style={{ fontWeight: 600, fontSize: 13, marginBottom: 8 }}>{moduleTitle(kind)}</div>
                          <Space size={6}><Spin size="small" /><span className="muted">读取设置默认值…</span></Space>
                        </div>
                      )
                    }
                    return (
                      <ScheduleModuleConfig
                        key={kind}
                        kind={kind}
                        title={moduleTitle(kind)}
                        value={moduleConfigs[kind]}
                        ctx={configCtx}
                        onChange={next => setModuleConfigs(prev => ({ ...prev, [kind]: next }))}
                        onError={msg => setModuleErrors(prev => {
                          const next = { ...prev }
                          if (msg) next[kind] = msg
                          else delete next[kind]
                          return next
                        })}
                      />
                    )
                  })}
                </div>
              )}
            </div>
          )}
          <div style={{ display: 'flex', justifyContent: 'flex-end', marginTop: 16 }}>
            <Button
              type="primary"
              size="large"
              icon={<PlayCircleOutlined />}
              loading={submitting}
              disabled={!advanced && !schemes.length}
              onClick={submit}
            >
              开始测试
            </Button>
          </div>
        </Form>
      </div>
    </>
  )
}
