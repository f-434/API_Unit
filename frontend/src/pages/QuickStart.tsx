import { useEffect, useMemo, useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Alert, Button, Cascader, Col, Collapse, Form, Input, Row, Segmented, Select, Space, message,
} from 'antd'
import { PlayCircleOutlined, ReloadOutlined } from '@ant-design/icons'
import { api } from '../api'
import { PageHeader } from '../components/common'
import TestProjectCard from '../components/TestProjectCard'
import { useModels } from '../components/TargetModel'
import { pruneHiddenFields, validateModuleConfig, type ModuleConfigContext } from '../components/ScheduleModuleConfigs'
import { isAuthenticityHostedReady } from '../authenticity'
import { kindLabel } from '../format'
import { visibleModuleKinds } from '../moduleCatalog'
import type { Kind, Target, TokenFamilyNode } from '../types'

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
  const [connMode, setConnMode] = useState<'saved' | 'temp'>(initialTargetId ? 'saved' : 'temp')
  const [savedTargetId, setSavedTargetId] = useState<string | undefined>(initialTargetId)
  const [modeTouched, setModeTouched] = useState(!!initialTargetId)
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
  const savedModelsQuery = useModels(connMode === 'saved' ? savedTargetId : undefined)
  const { data: meta } = useQuery({ queryKey: ['meta'], queryFn: api.meta })
  const { data: promptData } = useQuery({ queryKey: ['prompts'], queryFn: api.prompts })
  const { data: authConfig, isLoading: authConfigLoading } = useQuery({ queryKey: ['authenticityConfig'], queryFn: api.authenticityConfig })
  const { data: imageConfig, isLoading: imageConfigLoading } = useQuery({ queryKey: ['imageDetectionConfig'], queryFn: api.imageDetectionConfig })

  const moduleKinds = useMemo(() => visibleModuleKinds(meta?.kinds), [meta])
  const enabledSet = useMemo(() => new Set<string>(enabledKinds), [enabledKinds])
  const modules = useMemo(
    () => moduleKinds.map(m => m.kind).filter(k => enabledSet.has(k)),
    [moduleKinds, enabledSet],
  )
  const modelsCount = useMemo(
    () => new Set(watchedModels.map(m => String(m || '').trim()).filter(Boolean)).size,
    [watchedModels],
  )
  const savedModelOptions = useMemo(() => {
    const list = (savedModelsQuery.data?.models || []) as any[]
    return list.map(m => {
      const id = String(m?.id || '')
      return { value: id, label: `${id}${m?.ownedBy ? ` · ${m.ownedBy}` : ''}` }
    }).filter(o => o.value)
  }, [savedModelsQuery.data])
  const activeModelOptions = connMode === 'saved' ? savedModelOptions : modelOptions
  const modelLoading = connMode === 'saved' ? savedModelsQuery.isFetching : fetchingModels
  const connected = connMode === 'temp' || !!savedTargetId
  const canStart = modules.length > 0 && modelsCount > 0 && connected
  const moduleTitle = (kind: string) =>
    moduleKinds.find(m => m.kind === kind)?.title || kindLabel(kind)

  // 没有指定 ?target= 且已有保存的上游时，默认使用“已保存上游”模式。
  useEffect(() => {
    if (!modeTouched && connMode === 'temp' && targets.length > 0) {
      setConnMode('saved')
    }
  }, [targets.length, modeTouched, connMode])

  // 直接通过 ?target= 进入但目标已不存在时，清空失效选择。
  useEffect(() => {
    if (connMode === 'saved' && savedTargetId && targets.length > 0 &&
      !targets.some(t => t.id === savedTargetId)) {
      setSavedTargetId(undefined)
    }
  }, [connMode, savedTargetId, targets])

  // 切换上游后清空已选模型，避免把上一个上游的模型带到新目标。
  useEffect(() => {
    if (connMode === 'saved') {
      form.setFieldsValue({ models: [] })
    }
  }, [connMode, savedTargetId, form])

  useEffect(() => {
    if (connMode === 'temp' && modelsFetchedFor && watchedBaseUrl !== modelsFetchedFor) {
      setModelOptions([])
      setModelsFetchedFor('')
      form.setFieldsValue({ models: [] })
    }
  }, [connMode, watchedBaseUrl, modelsFetchedFor, form])

  const switchMode = (next: 'saved' | 'temp') => {
    setModeTouched(true)
    if (next === connMode) return
    setConnMode(next)
    form.setFieldsValue({ models: [] })
    setModelOptions([])
    setModelsFetchedFor('')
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
    if (connMode === 'saved') {
      if (!savedTargetId) return message.error('请先选择已保存的上游')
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
    let targetId: string | undefined
    if (connMode === 'saved') {
      if (!savedTargetId) return message.error('请先选择已保存的上游')
      targetId = savedTargetId
    } else {
      baseUrl = String(v.baseUrl || '').trim()
      apiKey = String(v.apiKey || '').trim()
      if (!baseUrl) return message.error('请输入 URL')
      if (!apiKey) return message.error('请输入 Key')
    }
    const models = Array.from(new Set((v.models || []).map((m: string) => String(m || '').trim()).filter(Boolean))) as string[]
    if (!models.length) return message.error('请至少选择一个测试模型')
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
        ...(connMode === 'temp' ? {
          baseUrl,
          apiKey,
          tokenFamily: (v.tokenFamilyPath || []).join('/'),
        } : {}),
        models,
        modules,
        moduleConfigs: configsPayload,
      })
      // Key 只用于本次请求，提交后立即清空输入框。
      if (connMode === 'temp') form.setFieldsValue({ apiKey: '' })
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
      <PageHeader title="新建测试" />
      <div className="panel home-connection">
        <div className="panel-title">上游连接</div>
        <div className="connection-mode-row">
          <Segmented
            value={connMode}
            onChange={v => switchMode(v as 'saved' | 'temp')}
            options={[
              { value: 'saved', label: '已保存上游' },
              { value: 'temp', label: '临时 URL / Key' },
            ]}
          />
          {connMode === 'saved' && targets.length > 0 && (
            <Button type="link" size="small" onClick={() => navigate('/targets')}>管理上游</Button>
          )}
        </div>
        <Form form={form} layout="vertical" initialValues={{ tokenFamilyPath: [] }}>
          {connMode === 'saved' ? (
            targetsLoading ? (
              <Form.Item label="选择上游" style={{ marginBottom: 14 }}>
                <Select loading disabled placeholder="正在读取已保存上游…" style={{ width: '100%' }} />
              </Form.Item>
            ) : targets.length === 0 ? (
              <Alert
                type="info"
                showIcon
                style={{ marginBottom: 12 }}
                message="还没有已保存的上游"
                description="请先到“上游”页面添加并保存上游，再回来选择它发起测试。"
                action={<Button size="small" onClick={() => navigate('/targets')}>去添加上游</Button>}
              />
            ) : (
              <Form.Item label="选择上游" required style={{ marginBottom: 14 }}>
                <Select
                  showSearch
                  optionFilterProp="label"
                  value={savedTargetId}
                  onChange={v => setSavedTargetId(v)}
                  placeholder="选择已保存的上游"
                  style={{ width: '100%' }}
                  options={targets.map(t => ({ value: t.id, label: `${t.name} · ${t.baseUrl}`, target: t }))}
                  optionRender={(opt: any) => {
                    const t = opt.data.target as Target
                    return (
                      <Space direction="vertical" size={0}>
                        <span style={{ fontWeight: 600 }}>{t.name}</span>
                        <span className="muted small-mono" style={{ fontSize: 12 }}>{t.baseUrl} · {t.protocol}</span>
                      </Space>
                    )
                  }}
                />
              </Form.Item>
            )
          ) : (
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
          )}
          <Form.Item label="测试模型" required style={{ marginBottom: 8 }}>
            <Space.Compact style={{ width: '100%' }}>
              <Form.Item
                name="models"
                noStyle
                rules={[{ required: true, message: '请至少选择一个测试模型' }]}
              >
                <Select
                  mode="tags"
                  tokenSeparators={[',', ' ', '\n']}
                  options={activeModelOptions}
                  disabled={connMode === 'saved' && !savedTargetId}
                  placeholder={connMode === 'saved'
                    ? (savedTargetId ? '选择或手动输入模型，可多选' : '请先选择上游')
                    : '点击右侧获取模型，或手动输入模型名后回车，可多选'}
                  style={{ width: '100%' }}
                />
              </Form.Item>
              <Button
                icon={<ReloadOutlined />}
                loading={modelLoading}
                disabled={connMode === 'saved' && !savedTargetId}
                onClick={fetchModels}
              >
                {connMode === 'saved' ? '刷新模型' : '获取模型'}
              </Button>
            </Space.Compact>
            {connMode === 'saved' && savedModelsQuery.isError && (
              <div className="module-error">
                模型列表获取失败：{(savedModelsQuery.error as any)?.message || '请检查上游配置'}
              </div>
            )}
          </Form.Item>
          <Collapse
            ghost
            size="small"
            className="home-more-collapse"
            items={[{
              key: 'more',
              label: connMode === 'saved' ? '更多选项（测试名称）' : '更多选项（测试名称、Token 统计口径）',
              children: (
                <Row gutter={[14, 0]}>
                  <Col xs={24} lg={connMode === 'saved' ? 24 : 12}>
                    <Form.Item name="name" label="测试名称（可选）">
                      <Input placeholder="留空将自动生成，例如：测试 · 时间" />
                    </Form.Item>
                  </Col>
                  {connMode === 'temp' && (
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
                  )}
                </Row>
              ),
            }]}
          />
        </Form>
      </div>

      <div className="home-section-head">
        <div>
          <h2>测试项目</h2>
          <div className="muted">启用需要运行的项目后展开配置，未修改的参数沿用默认值。</div>
        </div>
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
          ) : connMode === 'saved' && !savedTargetId ? (
            <span className="muted">请选择已保存的上游</span>
          ) : modelsCount === 0 ? (
            <span className="muted">{connMode === 'saved' ? '请选择测试模型' : '请填写连接信息并选择测试模型'}</span>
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
