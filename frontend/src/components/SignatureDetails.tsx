import { Alert, Collapse, Descriptions, Space, Tag } from 'antd'
import type { SignatureInfo } from '../types'
import { fmtInt, fmtShortId } from '../format'
import { CopyButton } from './common'

export const layoutText: Record<string, string> = { full: 'full', minimal: 'minimal', unknown: 'unknown', opaque: 'opaque' }
export const sourceText: Record<string, string> = { meta: '字段', nested: '嵌套字段', search: '全树搜索', field: '字段', metaAny: '元数据节点' }

/** 单个签名的解析详情；在线报告和离线解析共用，避免两套字段解释。 */
export function SignatureDetails({ sig, index }: { sig: SignatureInfo; index: number }) {
  return (
    <div className="case-card" style={{ marginTop: index ? 10 : 0 }}>
      <Space wrap style={{ marginBottom: 8 }}>
        <b>签名 {index + 1}</b>
        {sig.blockType && <Tag>{sig.blockType}</Tag>}
        <Tag color={sig.layout === 'full' ? 'green' : sig.layout === 'minimal' ? 'gold' : sig.layout === 'opaque' ? 'purple' : 'default'}>
          {layoutText[sig.layout] || sig.layout || '未知'}
        </Tag>
        {sig.opaque && <Tag color="purple">不可解析（按设计不透明）</Tag>}
        {sig.parseError && <Tag color="red">解析失败</Tag>}
        <span className="muted">{fmtInt(sig.signatureChars)} 字符 / {fmtInt(sig.protoBytes)} 字节</span>
      </Space>
      {sig.parseError ? (
        <Alert type="error" showIcon message="签名解析失败" description={sig.parseError} />
      ) : sig.opaque ? null : (
        <>
          <Descriptions size="small" bordered column={2} style={{ marginBottom: 8 }}>
            <Descriptions.Item label="内嵌模型">
              {sig.model ? <span className="small-mono">{sig.model}</span> : <span className="muted">-</span>}
              {sig.modelSource && <Tag style={{ marginLeft: 6 }}>{sourceText[sig.modelSource] || sig.modelSource}</Tag>}
            </Descriptions.Item>
            <Descriptions.Item label="内嵌块类型">
              {sig.embeddedBlockType ? <Tag>{sig.embeddedBlockType}</Tag> : <span className="muted">-</span>}
              {sig.blockTypeSource && <Tag style={{ marginLeft: 6 }}>{sourceText[sig.blockTypeSource] || sig.blockTypeSource}</Tag>}
            </Descriptions.Item>
            <Descriptions.Item label="UUID">
              {sig.uuid ? <span className="small-mono">{sig.uuid}</span> : <span className="muted">-</span>}
            </Descriptions.Item>
            <Descriptions.Item label="签名时间（UTC+8）">
              {sig.signedAtUtc8 ? <b>{sig.signedAtUtc8}</b> : <Tag color="orange">未找到时间戳</Tag>}
              {sig.timestampSource && <Tag style={{ marginLeft: 6 }}>{sourceText[sig.timestampSource] || sig.timestampSource}</Tag>}
            </Descriptions.Item>
            <Descriptions.Item label="元数据路径">{sig.metaPath || '<root>'}</Descriptions.Item>
            <Descriptions.Item label="元数据字段">
              <span className="small-mono">{sig.metaFields?.join(', ') || '-'}</span>
            </Descriptions.Item>
            <Descriptions.Item label="字段总数">{fmtInt(sig.totalFields)}</Descriptions.Item>
            <Descriptions.Item label="SHA-256">
              <span className="small-mono">{fmtShortId(sig.signatureSha256)}</span>
            </Descriptions.Item>
          </Descriptions>
          {!!sig.warnings?.length && (
            <Alert
              type="warning"
              showIcon
              style={{ marginBottom: 8 }}
              message={`解析警告 ${sig.warnings.length} 条`}
              description={sig.warnings.slice(0, 5).join('；')}
            />
          )}
          <Collapse
            size="small"
            items={[
              { key: 'tree', label: 'Protobuf 结构', children: <pre className="json-block" style={{ maxHeight: 320, whiteSpace: 'pre-wrap', padding: 12, margin: 0 }}>{sig.tree || '-'}</pre> },
              { key: 'prefix', label: '签名前缀', children: <div><CopyButton text={sig.signaturePrefix} /><pre className="json-block" style={{ whiteSpace: 'pre-wrap', padding: 12, margin: 0, wordBreak: 'break-all' }}>{sig.signaturePrefix || '-'}</pre></div> },
            ]}
          />
        </>
      )}
    </div>
  )
}
