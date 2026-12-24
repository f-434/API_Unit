import { useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Alert, Button, Cascader, Col, Form, Input, Row, Select, Space, Tag, message,
} from 'antd'
import { PlayCircleOutlined, ProjectOutlined, RocketOutlined } from '@ant-design/icons'
import { api } from '../api'
import { PageHeader } from '../components/common'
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
  const selectedSchemeId = Form.useWatch('schemeId', form)
  const { data: meta } = useQuery({ queryKey: ['meta'], queryFn: api.meta })
  const { data: schemeData, isLoading: schemesLoading } = useQuery({ queryKey: ['quickSchemes'], queryFn: api.quickSchemes })
  const schemes = schemeData?.items || []
  const selectedScheme = useMemo(
    () => schemes.find((s: QuickScheme) => s.id === selectedSchemeId),
    [schemes, selectedSchemeId],
  )

  const submit = async () => {
    const v = form.getFieldsValue()
    if (!String(v.baseUrl || '').trim()) return message.error('请输入 URL')
    if (!String(v.apiKey || '').trim()) return message.error('请输入 Key')
    if (!v.schemeId) return message.error('请选择测试方案')
    setSubmitting(true)
    try {
      const res = await api.quickStart({
        name: String(v.name || '').trim() || undefined,
        baseUrl: String(v.baseUrl || '').trim(),
        apiKey: String(v.apiKey || '').trim(),
        tokenFamily: (v.tokenFamilyPath || []).join('/'),
        schemeId: v.schemeId,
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
      <div className="panel" style={{ maxWidth: 920 }}>
        <div className="panel-title">一站式测试</div>
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 16 }}
          message="URL 和 Key 仅在本次测试请求中使用，不会保存到上游列表或数据库。"
        />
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
                      {s.models?.length ? ` · 模型：${s.models.slice(0, 3).join('、')}${s.models.length > 3 ? ` 等 ${s.models.length} 个` : ''}` : ''}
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
              description="请先到「项目配置」创建测试方案，选择模型、测试项目及模块参数。"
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
                <div>
                  <span className="muted" style={{ fontSize: 12, marginRight: 8 }}>模型</span>
                  <Space size={4} wrap>
                    {(selectedScheme.models || []).map(m => <Tag key={m}>{m}</Tag>)}
                  </Space>
                </div>
              </Space>
            </div>
          )}
          <Button
            type="primary"
            size="large"
            icon={<PlayCircleOutlined />}
            loading={submitting}
            disabled={!schemes.length}
            onClick={submit}
          >
            开始测试
          </Button>
        </Form>
      </div>
    </>
  )
}
