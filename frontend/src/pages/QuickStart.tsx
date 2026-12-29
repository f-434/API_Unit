import { useEffect, useMemo, useRef, useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  AutoComplete, Button, Cascader, Col, Collapse, Form, Input, Row, Select, Space, message,
} from 'antd'
import { PlayCircleOutlined, ReloadOutlined } from '@ant-design/icons'
import { api } from '../api'
import { PageHeader } from '../components/common'
import TestProjectCard from '../components/TestProjectCard'
import { useModels } from '../components/TargetModel'
import { pruneHiddenFields, validateModuleConfig, type ModuleConfigContext } from '../components/ScheduleModuleConfigs'
import { isAuthenticityHostedReady } from '../authenticity'
import { kindLabel } from '../format'
import { useModuleRegistry } from '../moduleCatalog'
import type { Kind, TokenFamilyNode } from '../types'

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
  const [searchParams] = useSearchParams()
  const initialTargetId = searchParams.get('target') || undefined
  const [form] = Form.useForm()
  const [savedTargetId, setSavedTargetId] = useState<string | undefined>(initialTargetId)
  const pendingSelect = useRef<string | null>(null)
  const appliedTargetRef = useRef<string | undefined>()
  const [submitting, setSubmitting] = useState(false)
  const [fetchingModels, setFetchingModels] = useState(false)
  const [modelOptions, setModelOptions] = useState<{ value: string; label: string }[]>([])
  const [modelsFetchedFor, setModelsFetchedFor] = useState('')
  const [enabledKinds, setEnabledKinds] = useState<Kind[]>([])
  const [moduleConfigs, setModuleConfigs] = useState<Record<string, any>>({})
  const [moduleErrors, setModuleErrors] = useState<Record<string, string>>({})
  const watchedBaseUrl = Form.useWatch('baseUrl', form)
  const watchedModels = (Form.useWatch('models', form) || []) as string[]
  const { data: targets = [], isLoading: targetsLoading } = useQuery({
    queryKey: ['targets'],
    queryFn: api.targets,
    select: d => d.items,
  })
  const savedModelsQuery = useModels(savedTargetId)
  const { items: moduleKinds, meta } = useModuleRegistry()
  const { data: promptData } = useQuery({ queryKey: ['prompts'], queryFn: api.prompts })
  const { data: authConfig, isLoading: authConfigLoading } = useQuery({ queryKey: ['authenticityConfig'], queryFn: api.authenticityConfig })
  const { data: imageConfig, isLoading: imageConfigLoading } = useQuery({ queryKey: ['imageDetectionConfig'], queryFn: api.imageDetectionConfig })

  const enabledSet = useMemo(() => new Set<string>(enabledKinds), [enabledKinds])
  const modules = useMemo(
    () => moduleKinds.map(m => m.kind).filter(k => enabledSet.has(k)),
    [moduleKinds, enabledSet],
  )
  const modelsCount = useMemo(
    () => new Set(watchedModels.map(m => String(m || '').trim()).filter(Boolean)).size,
    [watchedModels],
  )
  const selectedSavedTarget = useMemo(
    () => targets.find(t => t.id === savedTargetId),
    [targets, savedTargetId],
  )
  const savedModelOptions = useMemo(() => {
    const list = (savedModelsQuery.data?.models || []) as any[]
    return list.map(m => {
      const id = String(m?.id || '')
      return { value: id, label: `${id}${m?.ownedBy ? ` · ${m.ownedBy}` : ''}` }
    }).filter(o => o.value)
  }, [savedModelsQuery.data])
  // value 使用上游 ID（而非 baseUrl），避免多个已保存上游共用同一 Base URL 时
  // 选项键冲突导致选中身份错乱、误用其他上游的 Key 取模型。
  const savedTargetOptions = useMemo(
    () => targets.map(t => ({
      value: t.id,
      key: t.id,
      label: `${t.name} · ${t.baseUrl}`,
      targetId: t.id,
      baseUrl: t.baseUrl,
    })),
    [targets],
  )
  const activeModelOptions = savedTargetId ? savedModelOptions : modelOptions
  const modelLoading = savedTargetId ? savedModelsQuery.isFetching : fetchingModels
  const canStart = modules.length > 0 && modelsCount > 0
  const moduleTitle = (kind: string) =>
    moduleKinds.find(m => m.kind === kind)?.title || kindLabel(kind)

  // 直接通过 ?target= 进入但目标已不存在时，清空失效选择。
  useEffect(() => {
    if (savedTargetId && !targetsLoading && !targets.some(t => t.id === savedTargetId)) {
      setSavedTargetId(undefined)
    }
  }, [savedTargetId, targets, targetsLoading])

  // 选中已保存上游时把 URL 输入框回填为该上游的 URL。
  useEffect(() => {
    if (!savedTargetId) {
      appliedTargetRef.current = undefined
      return
    }
    if (appliedTargetRef.current === savedTargetId) return
    const t = targets.find(x => x.id === savedTargetId)
    if (!t) return
    appliedTargetRef.current = savedTargetId
    pendingSelect.current = t.baseUrl
    form.setFieldsValue({
      baseUrl: t.baseUrl,
      tokenFamilyPath: t.tokenFamily ? t.tokenFamily.split('/') : [],
      models: [],
    })
  }, [savedTargetId, targets, form])

  // 切换上游/清空已保存选择时清空模型，避免把上一个上游的模型带到新目标。
  useEffect(() => {
    form.setFieldsValue({ models: [] })
  }, [savedTargetId, form])

  useEffect(() => {
    if (modelsFetchedFor && watchedBaseUrl !== modelsFetchedFor) {
      setModelOptions([])
      setModelsFetchedFor('')
      if (!savedTargetId) form.setFieldsValue({ models: [] })
    }
  }, [watchedBaseUrl, modelsFetchedFor, savedTargetId, form])

  const handleValuesChange = (changed: Record<string, any>) => {
    if (!('baseUrl' in changed)) return
    const next = String(changed.baseUrl || '')
    // 下拉选中已保存上游时，onSelect 会设置 pendingSelect；只有手动改 URL 才切回临时测试。
    if (pendingSelect.current !== null && next === pendingSelect.current) return
    pendingSelect.current = null
    if (savedTargetId) {
      setSavedTargetId(undefined)
      form.setFieldsValue({ tokenFamilyPath: [] })
    }
  }

  const handleSelectSaved = (value: string, option: any) => {
    const target = targets.find(t => t.id === (option?.targetId || value)) ||
      targets.find(t => t.baseUrl === (option?.baseUrl || value))
    if (!target) return
    pendingSelect.current = target.baseUrl
    setSavedTargetId(target.id)
    form.setFieldsValue({
      baseUrl: target.baseUrl,
      tokenFamilyPath: target.tokenFamily ? target.tokenFamily.split('/') : [],
      apiKey: '',
      models: [],
    })
  }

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
    const itg = authConfig?.integrityDefaults
    if (itg) {
      for (const key of [
        'promptIds', 'anomalyThresholdPct', 'fileUri', 'fileSamples',
        'longContextTokens', 'thinkingSamples', 'signatureCharsPerThoughtToken',
        'maxOutputTokens', 'tokenScalingProbe', 'tokenScalingPadTokens', 'fixedReplyPatterns',
      ] as const) {
        const value = itg[key]
        if (value !== undefined && value !== null) authenticityDefaults[`integrity.${key}`] = value
      }
    }
    return {
      prompts: promptData?.items || [],
      attacks: [],
      tokenizerStrategies: meta?.tokenizerStrategies || [],
      mathTasks: authConfig?.mathTasks || [],
      moduleDefaults: {
        authenticity: authenticityDefaults,
        image_detection: { 'signature.online': !!imageConfig?.settings?.hasKey },
      },
    }
  }, [promptData, meta, authConfig, imageConfig])

  const fetchModels = async () => {
    if (savedTargetId) {
      setFetchingModels(true)
      try {
        const res = await savedModelsQuery.refetch()
        if (res.error) throw res.error
        const list = (res.data?.models || []) as any[]
        if (list.length) message.success(`获取到 ${list.length} 个模型`)
        else message.warning('接口未返回可用模型，可手动输入模型名')
      } catch (e: any) {
        message.error(e?.message || '获取模型失败')
      } finally {
        setFetchingModels(false)
      }
      return
    }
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

  const toggleKind = (kind: Kind, enabled: boolean) => {
    setEnabledKinds(prev => (
      enabled
        ? (prev.includes(kind) ? prev : [...prev, kind])
        : prev.filter(k => k !== kind)
    ))
    if (!enabled) {
      setModuleErrors(prev => {
        if (!(kind in prev)) return prev
        const next = { ...prev }
        delete next[kind]
        return next
      })
    }
  }

  const scrollToCard = (kind: string) => {
    document.getElementById(`module-card-${kind}`)?.scrollIntoView({ behavior: 'smooth', block: 'center' })
  }

  const submit = async () => {
    const v = form.getFieldsValue()
    let baseUrl = ''
    let apiKey = ''
    const targetId = savedTargetId
    if (!targetId) {
      baseUrl = String(v.baseUrl || '').trim()
      apiKey = String(v.apiKey || '').trim()
      if (!baseUrl) return message.error('请输入 URL 或从下拉选择已保存上游')
      if (!apiKey) return message.error('请输入 Key')
    }
    const models = Array.from(new Set((v.models || []).map((m: string) => String(m || '').trim()).filter(Boolean))) as string[]
    if (!models.length) return message.error('请至少选择一个测试模型')
    const tokenFamily = (v.tokenFamilyPath || []).join('/')
    if (!tokenFamily) return message.error('请选择 Token 统计口径')
    if (!modules.length) return message.error('请至少启用一个测试项目')
    if (modules.includes('authenticity') && authConfigLoading) return message.error('模型真实性配置加载中，请稍后重试')
    if (modules.includes('image_detection') && imageConfigLoading) return message.error('生图检测配置加载中，请稍后重试')
    if (modules.includes('authenticity') &&
      moduleConfigs.authenticity?.hosted?.enabled === true &&
      !isAuthenticityHostedReady(authConfig?.settings)) {
      scrollToCard('authenticity')
      return message.error('已启用工具调用，但设置中尚未配置 MCP / 证明页，请先到“设置 → 模型真实性 / 工具调用”完成配置')
    }
    const firstErrorKind = modules.find(kind => moduleErrors[kind] || validateModuleConfig(kind, moduleConfigs[kind]))
    if (firstErrorKind) {
      scrollToCard(firstErrorKind)
      const msg = moduleErrors[firstErrorKind] || validateModuleConfig(firstErrorKind, moduleConfigs[firstErrorKind])
      return message.error(`${moduleTitle(firstErrorKind)}：${msg}`)
    }
    const configsPayload: Record<string, any> = {}
    for (const kind of modules) {
      const cleaned = pruneHiddenFields(kind, moduleConfigs[kind], configCtx)
      if (cleaned && Object.keys(cleaned).length > 0) configsPayload[kind] = cleaned
    }
    setSubmitting(true)
    try {
      const res = await api.quickStart({
        name: String(v.name || '').trim() || undefined,
        targetId,
        tokenFamily,
        ...(!targetId ? { baseUrl, apiKey } : {}),
        models,
        modules,
        moduleConfigs: configsPayload,
      })
      // Key 只用于本次请求，提交后立即清空输入框。
      if (!targetId) form.setFieldsValue({ apiKey: '' })
      qc.invalidateQueries({ queryKey: ['runs'] })
      // 已保存上游的 Token 口径可能随本次测试更新，同步刷新上游列表。
      if (targetId) qc.invalidateQueries({ queryKey: ['targets'] })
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
      <PageHeader title="新建测试" />
      <div className="panel home-connection">
        <div className="panel-title" style={{ justifyContent: 'space-between' }}>
          <span>上游连接</span>
          <Button
            type="link"
            size="small"
            style={{ padding: 0, height: 'auto', fontWeight: 400 }}
            onClick={() => navigate('/targets')}
          >
            管理上游
          </Button>
        </div>
        <Form
          form={form}
          layout="vertical"
          initialValues={{ tokenFamilyPath: [] }}
          onValuesChange={handleValuesChange}
        >
          <Row gutter={[14, 0]}>
            <Col xs={24} lg={selectedSavedTarget ? 24 : 12}>
              <Form.Item
                name="baseUrl"
                label="URL / 已保存上游"
                rules={[{ required: true, message: '请输入 URL 或选择已保存上游' }]}
                style={{ marginBottom: 12 }}
              >
                <AutoComplete
                  allowClear
                  virtual={false}
                  options={savedTargetOptions}
                  onSelect={handleSelectSaved}
                  filterOption={(input: string, option: any) => {
                    const text = `${option?.label || ''} ${option?.baseUrl || ''}`.toLowerCase()
                    return text.includes(input.toLowerCase())
                  }}
                  placeholder="https://api.example.com 或选择已保存上游"
                  notFoundContent={targetsLoading ? '正在读取已保存上游…' : '无匹配的已保存上游'}
                  style={{ width: '100%' }}
                />
              </Form.Item>
            </Col>
            {!selectedSavedTarget && (
              <Col xs={24} lg={12}>
                <Form.Item
                  name="apiKey"
                  label="Key"
                  rules={[{ required: true, message: '请输入 Key' }]}
                  style={{ marginBottom: 12 }}
                >
                  <Input.Password placeholder="sk-..." autoComplete="new-password" />
                </Form.Item>
              </Col>
            )}
          </Row>
          <Row gutter={[14, 0]}>
            <Col xs={24} lg={12}>
              <Form.Item label="测试模型" required style={{ marginBottom: 12 }}>
                <Space.Compact style={{ width: '100%' }}>
                  <Form.Item
                    name="models"
                    noStyle
                    rules={[{ required: true, message: '请至少选择一个测试模型' }]}
                  >
                    <Select
                      mode="tags"
                      allowClear
                      maxTagCount="responsive"
                      tokenSeparators={[',', ' ', '\n']}
                      options={activeModelOptions}
                      placeholder="选择或手动输入模型，可多选"
                      style={{ width: '100%' }}
                    />
                  </Form.Item>
                  <Button
                    icon={<ReloadOutlined />}
                    loading={modelLoading}
                    onClick={fetchModels}
                  >
                    {savedTargetId ? '刷新模型' : '获取模型'}
                  </Button>
                </Space.Compact>
                {savedTargetId && savedModelsQuery.isError && (
                  <div className="module-error">
                    模型列表获取失败：{(savedModelsQuery.error as any)?.message || '请检查上游配置'}
                  </div>
                )}
              </Form.Item>
            </Col>
            <Col xs={24} lg={12}>
              <Form.Item
                name="tokenFamilyPath"
                label="Token 统计口径"
                rules={[{ required: true, message: '请选择 Token 统计口径' }]}
                style={{ marginBottom: 12 }}
              >
                <Cascader
                  options={familyOptions(meta?.tokenFamilies)}
                  allowClear
                  changeOnSelect
                  placeholder="请选择 Token 统计口径"
                  expandTrigger="hover"
                  style={{ width: '100%' }}
                />
              </Form.Item>
            </Col>
          </Row>
          <Collapse
            ghost
            size="small"
            className="home-more-collapse"
            items={[{
              key: 'more',
              label: '更多选项',
              children: (
                <Row gutter={[14, 0]}>
                  <Col xs={24} lg={12}>
                    <Form.Item name="name" label="测试名称（可选）">
                      <Input placeholder="留空将自动生成，例如：测试 · 时间" />
                    </Form.Item>
                  </Col>
                </Row>
              ),
            }]}
          />
        </Form>
      </div>

      <div className="home-section-head">
        <h2>测试项目</h2>
      </div>
      <div className="module-grid">
        {moduleKinds.map(m => {
          const kind = m.kind
          const loading = (kind === 'authenticity' && authConfigLoading) ||
            (kind === 'image_detection' && imageConfigLoading)
          return (
            <TestProjectCard
              key={kind}
              kind={kind}
              title={m.title || kindLabel(kind)}
              enabled={enabledSet.has(kind)}
              onToggle={on => toggleKind(kind, on)}
              value={moduleConfigs[kind]}
              ctx={configCtx}
              loading={loading}
              error={moduleErrors[kind]}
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

      <div className="start-bar">
        <div className="start-bar-summary">
          {modules.length === 0 ? (
            <span className="muted">请启用至少一个测试项目</span>
          ) : modelsCount === 0 ? (
            <span className="muted">
              {savedTargetId ? '请选择测试模型' : '请输入 URL 或选择上游，并选择测试模型'}
            </span>
          ) : (
            <>
              <b>已启用 {modules.length} 个测试项目</b>
              <span className="muted"> · {modelsCount} 个测试模型</span>
            </>
          )}
        </div>
        <Button
          type="primary"
          size="large"
          icon={<PlayCircleOutlined />}
          loading={submitting}
          disabled={!canStart}
          onClick={submit}
        >
          开始测试
        </Button>
      </div>
    </>
  )
}
