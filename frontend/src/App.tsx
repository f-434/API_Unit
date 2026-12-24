import { useMemo, useState } from "react";
import {
  Navigate,
  Route,
  Routes,
  useLocation,
  useNavigate,
} from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Layout, Menu, Spin, Tag, Tooltip } from "antd";
import {
  ApiOutlined,
  AppstoreOutlined,
  BugOutlined,
  ClockCircleOutlined,
  CloudServerOutlined,
  DatabaseOutlined,
  DiffOutlined,
  ExperimentOutlined,
  FileSearchOutlined,
  HistoryOutlined,
  LogoutOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  ProjectOutlined,
  RocketOutlined,
  SafetyCertificateOutlined,
  SettingOutlined,
  ThunderboltOutlined,
  PictureOutlined,
} from "@ant-design/icons";
import { HIDDEN_ROUTES } from "./hidden";
import { api } from "./api";
import Login from "./pages/Login";
import Targets from "./pages/Targets";
import Prompts from "./pages/Prompts";
import Attacks from "./pages/Attacks";
import Prices from "./pages/Prices";
import Settings from "./pages/Settings";
import StressNew from "./pages/StressNew";
import CacheHitNew from "./pages/CacheHitNew";
import AuditNew from "./pages/AuditNew";
import RequestDiffNew from "./pages/RequestDiffNew";
import InjectionNew from "./pages/InjectionNew";
import QuickStart from "./pages/QuickStart";
import ProjectConfigs from "./pages/ProjectConfigs";
import AuthenticityNew from "./pages/AuthenticityNew";
import AuthenticityTemplates from "./pages/AuthenticityTemplates";
import ImageDetectionNew from "./pages/ImageDetectionNew";
import ClaudeSignatureNew from "./pages/ClaudeSignatureNew";
import History from "./pages/History";
import Schedules from "./pages/Schedules";
import RunDetail from "./pages/RunDetail";
import QuickActionsFab, { type QuickAction } from "./components/QuickActionsFab";
import TargetFormModal from "./components/TargetFormModal";

const { Sider, Header, Content } = Layout;

const claudeSuiteItems = ([
  { key: "/claude/signature", label: "signature 签名核验" },
] as const).filter((i) => !HIDDEN_ROUTES.has(i.key));

const menuItems = ([
  { key: "/quick-start", icon: <RocketOutlined />, label: "快速开始" },
  {
    key: "tests",
    icon: <ExperimentOutlined />,
    label: "测试项目",
    children: [
      { key: "/stress/new", icon: <ThunderboltOutlined />, label: "并发压测" },
      { key: "/cache-hit/new", icon: <DatabaseOutlined />, label: "缓存命中" },
      { key: "/audit/new", icon: <FileSearchOutlined />, label: "Token 审计" },
      { key: "/request-audit/new", icon: <DiffOutlined />, label: "请求差异审计" },
      { key: "/injection/new", icon: <BugOutlined />, label: "提示词注入" },
      { key: "/authenticity/new", icon: <SafetyCertificateOutlined />, label: "模型真实性" },
      { key: "/authenticity/templates", icon: <FileSearchOutlined />, label: "真实性用例" },
      { key: "/image-detection/new", icon: <PictureOutlined />, label: "生图检测" },
      {
        key: "claude-suite",
        icon: <ApiOutlined />,
        label: "Claude 专案",
        children: claudeSuiteItems,
      },
    ].filter((i) => !("key" in i) || !HIDDEN_ROUTES.has(i.key)),
  },
  { key: "/project-configs", icon: <ProjectOutlined />, label: "项目配置" },
  { key: "/runs", icon: <HistoryOutlined />, label: "测试历史" },
  { type: "divider" as const },
  { key: "/targets", icon: <CloudServerOutlined />, label: "上游" },
  { key: "/prompts", icon: <AppstoreOutlined />, label: "提示词库" },
  { key: "/schedules", icon: <ClockCircleOutlined />, label: "定时任务" },
  { key: "/attacks", icon: <ExperimentOutlined />, label: "攻击用例" },
  // { key: '/prices', icon: <DollarOutlined />, label: '模型定价' },
  { key: "/settings", icon: <SettingOutlined />, label: "设置" },
] as const).filter((i) => !("key" in i) || !HIDDEN_ROUTES.has(i.key));

function Protected({ children }: { children: React.ReactNode }) {
  const location = useLocation();
  const { data, isLoading } = useQuery({
    queryKey: ["authStatus"],
    queryFn: api.authStatus,
  });
  if (isLoading) {
    return (
      <div style={{ height: "100vh", display: "grid", placeItems: "center" }}>
        <Spin size="large" />
      </div>
    );
  }
  if (data?.authEnabled && !data.authenticated) {
    return <Navigate to="/login" replace state={{ from: location.pathname + location.search }} />;
  }
  return <>{children}</>;
}

function Shell({ children }: { children: React.ReactNode }) {
  const location = useLocation();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const [targetModalOpen, setTargetModalOpen] = useState(false);
  const [openKeys, setOpenKeys] = useState<string[]>([]);
  const [siderCollapsed, setSiderCollapsed] = useState(false);
  const quickActions = useMemo<QuickAction[]>(() => [
    {
      key: "add-target",
      label: "快速添加上游",
      icon: <CloudServerOutlined />,
      onClick: () => setTargetModalOpen(true),
    },
  ], []);
  const { data: meta } = useQuery({
    queryKey: ["meta"],
    queryFn: api.meta,
    staleTime: 60000,
  });
  const { data: auth } = useQuery({
    queryKey: ["authStatus"],
    queryFn: api.authStatus,
  });

  const selected = useMemo(() => {
    const p = location.pathname;
    if (p === "/") return ["/quick-start"];
    if (p.startsWith("/quick-start")) return ["/quick-start"];
    if (p.startsWith("/project-configs")) return ["/project-configs"];
    const exact = menuItems.find((i) => "key" in i && i.key === p);
    if (exact && "key" in exact) return [exact.key];
    if (p.startsWith("/runs")) return ["/runs"];
    if (p.startsWith("/audit")) return ["/audit/new"];
    if (p.startsWith("/request-audit")) return ["/request-audit/new"];
    if (p.startsWith("/injection")) return ["/injection/new"];
    if (p.startsWith("/authenticity/templates")) return ["/authenticity/templates"];
    if (p.startsWith("/authenticity")) return ["/authenticity/new"];
    if (p.startsWith("/image-detection")) return ["/image-detection/new"];
    if (p.startsWith("/claude/signature")) return ["/claude/signature"];
    if (p.startsWith("/schedules")) return ["/schedules"];
    if (p.startsWith("/stress")) return ["/stress/new"];
    if (p.startsWith("/cache-hit")) return ["/cache-hit/new"];
    return [];
  }, [location.pathname]);

  const logout = async () => {
    await api.logout();
    await qc.invalidateQueries({ queryKey: ["authStatus"] });
    navigate("/login");
  };

  return (
    <>
      <Layout className="app-shell">
      <Sider
        className="app-sider"
        theme="light"
        collapsible
        collapsed={siderCollapsed}
        onCollapse={setSiderCollapsed}
        collapsedWidth={64}
        width={256}
        trigger={null}
      >
        <div className="app-brand">
          <img
            className="logo-img"
            src="/logo-64.png"
            srcSet="/logo-64.png 1x, /logo-128.png 2x"
            width={34}
            height={34}
            alt="API Unit"
          />
          <div className="brand-text">
            <div className="name">API Unit</div>
          </div>
        </div>
        <div className="app-menu-wrap">
          <Menu
            theme="light"
            mode="inline"
            inlineIndent={16}
            inlineCollapsed={siderCollapsed}
            selectedKeys={selected}
            openKeys={openKeys}
            onOpenChange={keys => setOpenKeys(keys as string[])}
            items={menuItems as any}
            onClick={({ key }) => navigate(key)}
          />
        </div>
        <div className="sider-foot">v{meta?.version || "1.0.0"}</div>
      </Sider>
      <Layout className="app-main">
        <Header className="app-header">
          <div className="left">
            <Tooltip title={siderCollapsed ? "展开菜单" : "收起菜单（只显示图标）"}>
              <Button
                type="text"
                icon={siderCollapsed ? <MenuUnfoldOutlined /> : <MenuFoldOutlined />}
                onClick={() => setSiderCollapsed(v => {
                  const next = !v
                  if (next) setOpenKeys([])
                  return next
                })}
                aria-label={siderCollapsed ? "展开菜单" : "收起菜单"}
              />
            </Tooltip>
          </div>
          <div className="right">
            {auth?.authEnabled ? (
              <Tag color="green">已启用访问密码</Tag>
            ) : (
              <Tag>本地模式</Tag>
            )}
            {auth?.authEnabled && (
              <Tooltip title="退出登录">
                <Button size="small" icon={<LogoutOutlined />} onClick={logout}>
                  退出
                </Button>
              </Tooltip>
            )}
          </div>
        </Header>
        <Content className="app-content">{children}</Content>
      </Layout>
      </Layout>
      <QuickActionsFab actions={quickActions} />
      <TargetFormModal open={targetModalOpen} onClose={() => setTargetModalOpen(false)} />
    </>
  );
}

export default function App() {
  return (
    <Routes>
      <Route path="/login" element={<Login />} />
      <Route
        path="/*"
        element={
          <Protected>
            <Shell>
              <Routes>
                <Route path="/" element={<Navigate to="/quick-start" replace />} />
                <Route path="/quick-start" element={<QuickStart />} />
                <Route path="/project-configs" element={<ProjectConfigs />} />
                <Route path="/stress/new" element={<StressNew />} />
                <Route path="/cache-hit/new" element={<CacheHitNew />} />
                <Route path="/audit/new" element={<AuditNew />} />
                <Route path="/request-audit/new" element={<RequestDiffNew />} />
                <Route path="/injection/new" element={<InjectionNew />} />
                <Route path="/authenticity/new" element={<AuthenticityNew />} />
                <Route path="/authenticity/templates" element={<AuthenticityTemplates />} />
                <Route path="/image-detection/new" element={<ImageDetectionNew />} />
                <Route path="/claude/signature" element={<ClaudeSignatureNew />} />
                <Route path="/runs" element={<History />} />
                <Route path="/runs/:id" element={<RunDetail />} />
                <Route path="/targets" element={<Targets />} />
                <Route path="/prompts" element={<Prompts />} />
                <Route path="/schedules" element={<Schedules />} />
                <Route path="/attacks" element={<Attacks />} />
                <Route path="/prices" element={<Prices />} />
                <Route path="/settings" element={<Settings />} />
                <Route path="*" element={<Navigate to="/quick-start" replace />} />
              </Routes>
            </Shell>
          </Protected>
        }
      />
    </Routes>
  );
}
