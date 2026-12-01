import { useEffect, useMemo, useState } from 'react'
import { AutoComplete, Button, InputNumber, Modal, Select, Space, Tag, message } from 'antd'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from '../api'
import type { TokenFamilyNode } from '../types'
import { fmtNum } from '../format'

// 与后端 tokenmeta.ModelKey 保持一致：小写、去掉 models/ 前缀、非法字符折叠为短横线。
function modelKey(raw: string): string {
  return raw
    .toLowerCase()
    .replace(/^models\//, '')
    .replace(/[^a-z0-9._:@-]+/g, '-')
    .replace(/^[^a-z0-9]+/, '')
    .replace(/-+$/, '')
}

// 目标未绑定口径时，按协议预选常见家族根节点；仍需用户确认路径。
const PROTOCOL_FAMILY: Record<string, string> = {
  openai: 'gpt',
  claude: 'claude',
  gemini: 'gemini',
}

function familyOptions(families?: TokenFamilyNode[]) {
  return (families || []).map(n => ({ value: n.key, label: n.label }))
}

function platformOptions(families: TokenFamilyNode[] | undefined, family?: string) {
  const node = (families || []).find(n => n.key === family)
  return (node?.children || []).map(n => ({ value: n.key, label: n.label }))
}

// 模型候选 = 口径树 | 本次报告目标 | 提示词库已有基准，便于直接复用。
function modelCandidates(
  families: TokenFamilyNode[] | undefined,
  family: string | undefined,
  platform: string | undefined,
  targets: { tokenFamily?: string; model: string }[],
  overrides: Record<string, number> | undefined,
): string[] {
  const out = new Set<string>()
  const fam = (families || []).find(n => n.key === family)
  const plat = (fam?.children || []).find(n => n.key === platform)
  for (const n of plat?.children || []) out.add(n.key)
  for (const t of targets) {
    const parts = (t.tokenFamily || '').split('/').filter(Boolean)
    if (parts[0] !== family || parts[1] !== platform) continue
    const key = parts[2] || modelKey(t.model)
    if (key) out.add(key)
  }
  for (const path of Object.keys(overrides || {})) {
    const parts = path.split('/').filter(Boolean)
    if (parts.length === 3 && parts[0] === family && parts[1] === platform) out.add(parts[2])
  }
  return [...out].sort()
}

export default function SaveBaselineModal({ open, promptId, promptName, tokens, targetCaliber, targetModel, protocol, reportTargets, onClose }: {
  open: boolean
  promptId: string
  promptName: string
  tokens: number
  /** 本目标审计时实际匹配的口径，用于提示所选路径是否会生效。 */
  targetCaliber?: string
  /** 该列对应的模型；口径未到模型级时用它兜底填充。 */
  targetModel?: string
  protocol?: string
  reportTargets: { tokenFamily?: string; model: string }[]
  onClose: () => void
}) {
  const qc = useQueryClient()
  const { data: meta } = useQuery({ queryKey: ['meta'], queryFn: api.meta })
  const { data: prompts } = useQuery({
    queryKey: ['prompts'], queryFn: api.prompts, select: d => d.items, enabled: open,
  })
  const prompt = prompts?.find(p => p.id === promptId)
  const families = meta?.tokenFamilies

  const [family, setFamily] = useState<string>()
  const [platform, setPlatform] = useState<string>()
  const [model, setModel] = useState('')
  const [value, setValue] = useState(tokens)

  // 打开时用当前单元格的末级口径填充；口径未到模型级时用该列目标的模型兜底。
  useEffect(() => {
    if (!open) return
    const parts = (targetCaliber || '').split('/').filter(Boolean)
    setFamily(parts[0] || undefined)
    setPlatform(parts[1] || undefined)
    setModel(parts[2] || modelKey(targetModel || ''))
    setValue(tokens)
  }, [open, promptId, targetCaliber, targetModel, tokens])

  const activeFamily = family || PROTOCOL_FAMILY[protocol || '']
  const familyOk = !!activeFamily && (families || []).some(n => n.key === activeFamily)
  const platforms = platformOptions(families, activeFamily)
  const platformOk = !!platform && platforms.some(o => o.value === platform)
  const models = useMemo(
    () => modelCandidates(families, activeFamily, platform, reportTargets, prompt?.tokenOverrides),
    [families, activeFamily, platform, reportTargets, prompt?.tokenOverrides],
  )

  // 没有平台时模型无法组成三级路径，此时按家族/平台级保存。
  const path = [activeFamily, platform, platform ? modelKey(model) : ''].filter(Boolean).join('/')
  const current = path ? prompt?.tokenOverrides?.[path] : undefined
  const overrides = Object.entries(prompt?.tokenOverrides || {})
  const stale = !!prompt?.tokenOverridesStale
  const caliber = (targetCaliber || '').trim()

  const save = useMutation({
    mutationFn: (body: { family: string; tokens: number }) => api.setPromptTokenReference(promptId, body),
    onSuccess: (_res, body) => {
      message.success(body.tokens > 0 ? '已写入提示词基准' : '已清除该路径基准')
      qc.invalidateQueries({ queryKey: ['prompts'] })
      qc.invalidateQueries({ queryKey: ['meta'] })
      qc.invalidateQueries({ queryKey: ['tokenFamilies'] })
      onClose()
    },
    onError: (e: any) => message.error(e?.message || '写入失败'),
  })

  const submit = () => {
    if (!familyOk) return message.error('请选择模型家庭')
    if (platform && !platformOk) return message.error('请选择该模型家庭下的平台')
    if (model && !platform) return message.error('保存模型级基准需先选择平台；清空模型可保存家族级')
    if (!(value > 0)) return message.error('基准值需大于 0')
    save.mutate({ family: path, tokens: Math.round(value) })
  }

  // 点击提示词库已有基准，直接填入对应层级。
  const applyPath = (p: string) => {
    const [f, pf, m] = p.split('/').filter(Boolean)
    setFamily(f)
    setPlatform(pf)
    setModel(m || '')
  }

  return (
    <Modal
      open={open}
      title={<span>存基准 <span className="muted" style={{ fontWeight: 400 }}>{promptName}</span></span>}
      onCancel={onClose}
      width={560}
      destroyOnClose
      styles={{ body: { maxHeight: '62vh', overflowY: 'auto' } }}
      footer={(
        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
          <span>
            {current !== undefined && current > 0 && (
              <Button danger type="text" loading={save.isPending} onClick={() => save.mutate({ family: path, tokens: 0 })}>
                清除该路径基准
              </Button>
            )}
          </span>
          <Space>
            <Button onClick={onClose}>取消</Button>
            <Button type="primary" loading={save.isPending} disabled={!familyOk} onClick={submit}>保存</Button>
          </Space>
        </div>
      )}
    >
      <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
        <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr 1.4fr', gap: 8 }}>
          <Select
            value={activeFamily}
            placeholder="模型家庭"
            options={familyOptions(families)}
            onChange={(v: string) => { setFamily(v); setPlatform(undefined); setModel('') }}
          />
          <Select
            value={platform}
            placeholder={model ? '平台（模型级必选）' : '平台（可选）'}
            options={platforms}
            allowClear
            disabled={!familyOk}
            onChange={(v?: string) => setPlatform(v)}
          />
          <AutoComplete
            value={model}
            placeholder="具体模型（可选）"
            options={models.map(v => ({ value: v }))}
            allowClear
            disabled={!familyOk}
            onChange={(v: string) => setModel(modelKey(v))}
            filterOption={(input, option) => String(option?.value || '').toLowerCase().includes(input.toLowerCase())}
          />
        </div>

        <InputNumber
          value={value}
          min={1}
          precision={0}
          placeholder="Token 基准值"
          addonAfter="tok"
          style={{ width: 190 }}
          onChange={v => setValue(Number(v || 0))}
        />

        <div className="muted" style={{ fontSize: 12 }}>
          {path
            ? <>口径 <span className="small-mono">{path}</span>
                {model && !platform && <> · 选择平台后写入模型级</>}
                {current !== undefined && current > 0 && <> · 提示词库现有 {fmtNum(current, 0)} tok{stale && <Tag color="orange" style={{ marginLeft: 6 }}>已失效</Tag>}</>}
                {!current && prompt && <> · 提示词库未设置</>}
              </>
            : '选择路径后可保存'}
        </div>

        {overrides.length > 0 && (
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
            {overrides.map(([p, v]) => (
              <Tag
                key={p}
                color={p === path ? 'blue' : undefined}
                style={{ cursor: 'pointer' }}
                title="填入该口径"
                onClick={() => applyPath(p)}
              >
                <span className="small-mono">{p}</span> · {fmtNum(v, 0)} tok
              </Tag>
            ))}
          </div>
        )}

        {!caliber ? (
          <div style={{ color: '#d97706', fontSize: 12 }}>本目标未绑定 Token 口径，审计不会采用手工基准。</div>
        ) : path && path !== caliber ? (
          <div className="muted" style={{ fontSize: 12 }}>
            本目标审计按 <span className="small-mono">{caliber}</span> 匹配，所选路径只对口径一致的目标生效。
          </div>
        ) : path === caliber ? (
          <div className="muted" style={{ fontSize: 12 }}>本目标审计按该口径匹配。</div>
        ) : null}

        {stale && overrides.length > 0 && (
          <div style={{ color: '#d97706', fontSize: 12 }}>提示词内容已变更，现有基准已失效；保存后只保留本次路径。</div>
        )}
      </div>
    </Modal>
  )
}
