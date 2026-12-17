import { useEffect, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Button, Col, Input, InputNumber, Row, Select, Space, Switch, Tag, message } from 'antd'
import { SaveOutlined, SendOutlined } from '@ant-design/icons'
import { api } from '../api'
import type { EmailConfigView } from '../types'

const defaults: EmailConfigView = {
  enabled: false, host: '', port: 465, security: 'ssl', username: '', from: '', to: [], siteUrl: '', hasPassword: false,
}

function parseRecipients(text: string): string[] {
  return text.split(/[\r\n,;，；]+/).map(s => s.trim()).filter(Boolean)
}

export default function EmailSettings() {
  const qc = useQueryClient()
  const { data } = useQuery({ queryKey: ['emailConfig'], queryFn: api.emailConfig })
  const [cfg, setCfg] = useState<EmailConfigView>(defaults)
  const [password, setPassword] = useState('')
  const [toText, setToText] = useState('')
  const [loaded, setLoaded] = useState(false)
  const [saving, setSaving] = useState(false)
  const [testing, setTesting] = useState(false)

  useEffect(() => {
    if (!data?.settings || loaded) return
    const s = { ...defaults, ...data.settings }
    setCfg(s)
    setToText((s.to || []).join('\n'))
    setLoaded(true)
  }, [data, loaded])

  const patch = (p: Partial<EmailConfigView>) => setCfg(prev => ({ ...prev, ...p }))

  const save = async () => {
    setSaving(true)
    try {
      const res = await api.saveEmailConfig({
        enabled: cfg.enabled,
        host: cfg.host,
        port: Number(cfg.port || 465),
        security: cfg.security,
        username: cfg.username,
        password: password.trim(),
        from: cfg.from,
        to: parseRecipients(toText),
        siteUrl: cfg.siteUrl,
      })
      const next = { ...defaults, ...res.settings }
      setCfg(next)
      setPassword('')
      setToText((next.to || []).join('\n'))
      qc.setQueryData(['emailConfig'], res)
      message.success('邮件服务配置已保存')
    } catch (e: any) {
      message.error(e?.message || '保存失败')
    } finally {
      setSaving(false)
    }
  }

  const sendTest = async () => {
    setTesting(true)
    try {
      const res = await api.testEmail()
      if (res.ok) message.success('测试邮件已发送')
      else message.error(res.error || '发送失败', 6)
    } catch (e: any) {
      message.error(e?.message || '发送失败')
    } finally {
      setTesting(false)
    }
  }

  return (
    <div className="panel">
      <div className="panel-title">
        邮件服务
        <Tag color={cfg.enabled ? 'green' : 'default'}>{cfg.enabled ? '已启用' : '未启用'}</Tag>
        {cfg.hasPassword && <Tag>密码已保存</Tag>}
      </div>
      <Row gutter={[14, 10]} align="bottom">
        <Col xs={12} lg={3}>
          <div className="field-label">启用</div>
          <Switch checked={cfg.enabled} onChange={v => patch({ enabled: v })} />
        </Col>
        <Col xs={24} lg={6}>
          <div className="field-label">SMTP 主机</div>
          <Input value={cfg.host} onChange={e => patch({ host: e.target.value })} placeholder="smtp.example.com" />
        </Col>
        <Col xs={12} lg={3}>
          <div className="field-label">端口</div>
          <InputNumber min={1} max={65535} value={cfg.port} onChange={v => patch({ port: Number(v || 465) })} style={{ width: '100%' }} />
        </Col>
        <Col xs={12} lg={4}>
          <div className="field-label">加密方式</div>
          <Select
            value={cfg.security}
            onChange={v => patch({
              security: v,
              port: v === 'starttls' ? 587 : v === 'none' ? 25 : 465,
            })}
            style={{ width: '100%' }}
            options={[
              { value: 'ssl', label: 'SSL/TLS（465）' },
              { value: 'starttls', label: 'STARTTLS（587）' },
              { value: 'none', label: '不加密' },
            ]}
          />
        </Col>
        <Col xs={24} lg={8}>
          <div className="field-label">发件人</div>
          <Input value={cfg.from} onChange={e => patch({ from: e.target.value })} placeholder="API Unit <noreply@example.com>" />
        </Col>
      </Row>
      <Row gutter={[14, 10]} align="bottom" style={{ marginTop: 4 }}>
        <Col xs={24} lg={10}>
          <div className="field-label">站点访问地址（邮件报告链接）</div>
          <Space.Compact style={{ width: '100%' }}>
            <Input
              value={cfg.siteUrl}
              onChange={e => patch({ siteUrl: e.target.value })}
              placeholder={window.location.origin}
            />
            <Button onClick={() => patch({ siteUrl: window.location.origin })}>填入当前地址</Button>
          </Space.Compact>
        </Col>
        <Col xs={24} lg={7}>
          <div className="field-label">用户名</div>
          <Input value={cfg.username} onChange={e => patch({ username: e.target.value })} placeholder="SMTP 登录用户名" autoComplete="off" />
        </Col>
        <Col xs={24} lg={7}>
          <div className="field-label">密码 / 授权码</div>
          <Input.Password
            value={password}
            onChange={e => setPassword(e.target.value)}
            placeholder={cfg.hasPassword ? '已保存，留空保持不变' : 'SMTP 密码或授权码'}
            autoComplete="new-password"
          />
        </Col>
        <Col xs={24} lg={10}>
          <div className="field-label">收件人</div>
          <Input.TextArea
            autoSize={{ minRows: 1, maxRows: 3 }}
            value={toText}
            onChange={e => setToText(e.target.value)}
            placeholder="每行或用逗号分隔多个邮箱"
          />
        </Col>
      </Row>
      <Space style={{ marginTop: 12 }}>
        <Button type="primary" icon={<SaveOutlined />} loading={saving} onClick={save}>保存邮件配置</Button>
        <Button icon={<SendOutlined />} loading={testing} onClick={sendTest}>发送测试邮件</Button>
      </Space>
    </div>
  )
}
