import { useEffect, useState } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Button, Popover, Tag } from 'antd'
import {
  AppstoreOutlined,
  ClockCircleOutlined,
  CloudServerOutlined,
  HistoryOutlined,
  LogoutOutlined,
  MenuOutlined,
  SettingOutlined,
} from '@ant-design/icons'
import { api } from '../api'

const NAV_ITEMS = [
  { key: '/runs', label: '测试历史', icon: <HistoryOutlined /> },
  { key: '/targets', label: '上游', icon: <CloudServerOutlined /> },
  { key: '/prompts', label: '提示词库', icon: <AppstoreOutlined /> },
  { key: '/schedules', label: '定时任务', icon: <ClockCircleOutlined /> },
  { key: '/settings', label: '设置', icon: <SettingOutlined /> },
]

export default function CornerNav() {
  const location = useLocation()
  const navigate = useNavigate()
  const qc = useQueryClient()
  const [open, setOpen] = useState(false)
  const { data: meta } = useQuery({ queryKey: ['meta'], queryFn: api.meta, staleTime: 60000 })
  const { data: auth } = useQuery({ queryKey: ['authStatus'], queryFn: api.authStatus })

  useEffect(() => {
    setOpen(false)
  }, [location.pathname])

  const isActive = (key: string) =>
    location.pathname === key || (key === '/runs' && location.pathname.startsWith('/runs/'))

  const logout = async () => {
    await api.logout()
    await qc.invalidateQueries({ queryKey: ['authStatus'] })
    setOpen(false)
    navigate('/login')
  }

  const content = (
    <nav className="corner-nav-panel" aria-label="导航">
      {NAV_ITEMS.map(item => {
        const active = isActive(item.key)
        return (
          <button
            key={item.key}
            type="button"
            className={`corner-nav-item${active ? ' is-active' : ''}`}
            aria-current={active ? 'page' : undefined}
            onClick={() => {
              setOpen(false)
              navigate(item.key)
            }}
          >
            <span className="corner-nav-item-icon">{item.icon}</span>
            {item.label}
          </button>
        )
      })}
      <div className="corner-nav-divider" />
      <div className="corner-nav-status">
        {auth?.authEnabled ? <Tag color="green">已启用访问密码</Tag> : <Tag>本地模式</Tag>}
      </div>
      {auth?.authEnabled && (
        <button type="button" className="corner-nav-item" onClick={logout}>
          <span className="corner-nav-item-icon"><LogoutOutlined /></span>
          退出
        </button>
      )}
      <div className="corner-nav-version">API Unit v{meta?.version || '1.0.0'}</div>
    </nav>
  )

  return (
    <Popover
      content={content}
      trigger="click"
      placement="bottomRight"
      open={open}
      onOpenChange={setOpen}
      arrow={false}
    >
      <Button
        type="text"
        className="corner-nav-trigger"
        icon={<MenuOutlined />}
        aria-label="打开导航菜单"
        aria-haspopup="menu"
        aria-expanded={open}
      />
    </Popover>
  )
}
