import React from 'react'
import ReactDOM from 'react-dom/client'
import { App as AntApp, ConfigProvider } from 'antd'
import zhCN from 'antd/locale/zh_CN'
import dayjs from 'dayjs'
import 'dayjs/locale/zh-cn'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { BrowserRouter } from 'react-router-dom'
import App from './App'
import './styles.css'

dayjs.locale('zh-cn')

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      retry: false,
      refetchOnWindowFocus: false,
      staleTime: 5000,
    },
  },
})

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ConfigProvider
      locale={zhCN}
      theme={{
        token: {
          colorPrimary: '#165dff',
          colorInfo: '#165dff',
          colorLink: '#165dff',
          colorText: '#1f2328',
          colorTextSecondary: '#57606a',
          colorBorder: '#e5e7eb',
          colorBorderSecondary: '#eff1f3',
          colorBgLayout: '#ffffff',
          borderRadius: 6,
          fontSize: 13,
        },
        components: {
          Layout: {
            siderBg: '#ffffff',
            headerBg: '#ffffff',
            bodyBg: '#ffffff',
            headerHeight: 56,
            headerPadding: '0 24px',
          },
          Menu: {
            itemBg: 'transparent',
            itemColor: '#57606a',
            itemHoverBg: '#f4f5f7',
            itemHoverColor: '#1f2328',
            itemSelectedBg: '#eef4ff',
            itemSelectedColor: '#165dff',
            itemBorderRadius: 6,
            itemHeight: 40,
            itemMarginBlock: 4,
            itemMarginInline: 0,
          },
          Table: {
            headerBg: '#f7f8f9',
            headerColor: '#57606a',
            rowHoverBg: '#fafbfc',
            borderColor: '#eef0f2',
            cellPaddingBlockSM: 7,
            cellPaddingInlineSM: 10,
          },
          Button: { primaryShadow: 'none' },
        },
      }}
    >
      <AntApp>
        <QueryClientProvider client={queryClient}>
          <BrowserRouter>
            <App />
          </BrowserRouter>
        </QueryClientProvider>
      </AntApp>
    </ConfigProvider>
  </React.StrictMode>,
)
