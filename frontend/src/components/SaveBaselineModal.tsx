import { useEffect, useMemo, useState } from 'react'
import { AutoComplete, Button, InputNumber, Modal, Select, Space, Tag, message } from 'antd'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from '../api'
import type { TokenFamilyNode } from '../types'
import { fmtNum } from '../format'
import { familyOfRoot, familyRootsForModel, modelFamily, modelKeyBase, sanitizeModelKey as modelKey } from '../tokenmeta'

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

// 当前口径树里与模型家族一致的根节点；加上内置别名后与后端 familyRoots 对齐。
function configuredFamilyRoots(modelName: string, families?: TokenFamilyNode[]): string[] {
  const fam = modelFamily(modelName)
  const roots = new Set<string>(familyRootsForModel(modelName))
  if (fam) {
    for (const node of families || []) {
      if (familyOfRoot(node.key) === fam || familyOfRoot(node.label) === fam || modelFamily(node.label) === fam) {
        roots.add(node.key)
      }
    }
  }
  return [...roots]
}

// 判断所选路径能否被后端 ResolveForModelWithTaxonomy 采用：
// 口径本身或祖先（回退），平台口径下当前模型的模型级路径，家族口径下
// 同家族的当前模型路径；未标注口径时只认当前模型的模型级/家族级路径。
function pathMatchesCaliber(path: string, caliber: string, modelName: string, families?: TokenFamilyNode[]): boolean {
  const pp = path.split('/').filter(Boolean)
  if (!pp.length) return true
  const roots = configuredFamilyRoots(modelName, families)
  const leafKeys = new Set([modelKey(modelName), modelKeyBase(modelName)].filter(Boolean))
  const leafOk = pp.length === 3 && leafKeys.has(pp[2])
  if (!caliber) {
    if (pp.length === 1) return roots.includes(pp[0])
    return leafOk
  }
  const cp = caliber.split('/').filter(Boolean)
  if (path === caliber || caliber.startsWith(path + '/')) return true
  if (cp.length === 1) {
    if (pp.length === 1) return roots.includes(pp[0]) || familyOfRoot(pp[0]) === familyOfRoot(cp[0])
    return leafOk && roots.includes(pp[0])
  }
  if (cp.length === 2) {
    return pp.length === 3 && pp[0] === cp[0] && pp[1] === cp[1] && leafKeys.has(pp[2])
  }
  return false
}

export default function SaveBaselineModal({ open, promptId, promptName, tokens, targetCaliber, targetBaseline, targetModel, protocol, reportTargets, onClose }: {
  open: boolean
  promptId: string
  promptName: string
  tokens: number
  /** 本目标审计时实际匹配的口径，用于提示所选路径是否会生效。 */
  targetCaliber?: string
  /** 本次实际命中的基准路径，优先用于预填。 */
  targetBaseline?: string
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
    const parts = (targetBaseline || targetCaliber || '').split('/').filter(Boolean)
    const rawFamily = parts[0]
    // 旧根节点改名或使用别名时，映射到当前口径树里的同家族根，保证可保存。
    const known = (families || []).some(n => n.key === rawFamily)
    const fam = rawFamily ? familyOfRoot(rawFamily) : ''
    const aliasFamily = !known && fam
      ? (families || []).find(n => familyOfRoot(n.key) === fam)?.key
      : undefined
    const mappedFamily = known ? rawFamily : aliasFamily
    const familyNode = (families || []).find(n => n.key === (mappedFamily || rawFamily))
    const mappedPlatform = parts[1] && (familyNode?.children || []).some(c => c.key === parts[1])
      ? parts[1] : undefined
    setFamily(mappedFamily || rawFamily || undefined)
    setPlatform(mappedPlatform)
    // 已命中平台/家族级基准时保持原路径，避免自动补成模型级后与现有基准错位；
    // 未命中基准时仍用目标模型预填，方便直接保存模型级基准。
    setModel(parts[2] || (!targetBaseline && mappedPlatform ? modelKey(targetModel || '') : ''))
    setValue(tokens)
  }, [open, promptId, targetCaliber, targetBaseline, targetModel, tokens, families])

  // 优先按模型家族选择口径树里真实存在的根节点，再回退协议推断。
  const inferredFamily = configuredFamilyRoots(targetModel || '', families)
    .find(k => (families || []).some(n => n.key === k))
  const activeFamily = family || inferredFamily || PROTOCOL_FAMILY[protocol || '']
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
            onChange={(v?: string) => {
              setPlatform(v)
              if (!v) setModel('')
              else if (!model) setModel(modelKey(targetModel || ''))
            }}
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

        {family && !familyOk && (
          <div style={{ color: '#d97706', fontSize: 12 }}>当前基准的家族不在口径树中，请先选择有效的家族/平台。</div>
        )}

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
          <>
            <div className="muted" style={{ fontSize: 12 }}>本目标未绑定 Token 口径，审计只采用当前模型的模型级或家族级基准，平台级路径不参与匹配。</div>
            {path && !pathMatchesCaliber(path, caliber, targetModel || '', families) && (
              <div style={{ color: '#d97706', fontSize: 12 }}>所选路径 <span className="small-mono">{path}</span> 不会被该目标采用。</div>
            )}
          </>
        ) : path && !pathMatchesCaliber(path, caliber, targetModel || '', families) ? (
          <div className="muted" style={{ fontSize: 12 }}>
            本目标审计按 <span className="small-mono">{caliber}</span> 匹配，所选路径不在该口径下，不会生效。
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
