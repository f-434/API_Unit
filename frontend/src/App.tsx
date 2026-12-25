import type { ReactNode } from "react";
import {
  Navigate,
  Route,
  Routes,
  useLocation,
  useNavigate,
} from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Layout, Spin, Tag, Tooltip } from "antd";
import { LogoutOutlined } from "@ant-design/icons";
import { api } from "./api";
import CornerNav from "./components/CornerNav";
import Login from "./pages/Login";
import Targets from "./pages/Targets";
import Prompts from "./pages/Prompts";
import Attacks from "./pages/Attacks";
import Prices from "./pages/Prices";
import Settings from "./pages/Settings";
import StressNew from "./pages/StressNew";
import CacheHitNew from "./pages/CacheHitNew";
import AuditNew from "./pages/AuditNew";
import QuickStart from "./pages/QuickStart";
import AuthenticityNew from "./pages/AuthenticityNew";
import AuthenticityTemplates from "./pages/AuthenticityTemplates";
import ImageDetectionNew from "./pages/ImageDetectionNew";
import ClaudeSignatureNew from "./pages/ClaudeSignatureNew";
import History from "./pages/History";
import Schedules from "./pages/Schedules";
import RunDetail from "./pages/RunDetail";

const { Header, Content } = Layout;

const VERIFY_LINKS = [
  { label: "Adobe Content Credentials", href: "https://contentauthenticity.adobe.com/inspect" },
  { label: "OpenAI 内容验证", href: "https://openai.com/zh-Hans-CN/research/verify/" },
  { label: "Azure AI 内容验证", href: "https://ai.azure.com/nextgen/validate" },
];

function Protected({ children }: { children: ReactNode }) {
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

function Shell({ children }: { children: ReactNode }) {
  const location = useLocation();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const { data: auth } = useQuery({
    queryKey: ["authStatus"],
    queryFn: api.authStatus,
  });
  const wide = ["/runs", "/targets", "/prompts", "/schedules", "/settings"]
    .some(prefix => location.pathname === prefix || location.pathname.startsWith(prefix + "/"));

  const logout = async () => {
    await api.logout();
    await qc.invalidateQueries({ queryKey: ["authStatus"] });
    navigate("/login");
  };

  return (
    <>
      <Layout className="app-shell">
        <Header className="app-header">
          <button
            type="button"
            className="app-brand"
            onClick={() => navigate("/")}
            aria-label="API Unit 首页"
          >
            <img
              className="logo-img"
              src="/logo-64.png"
              srcSet="/logo-64.png 1x, /logo-128.png 2x"
              width={30}
              height={30}
              alt="API Unit"
            />
            <span className="name">API Unit</span>
          </button>
          <div className="right">
            <CornerNav />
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
        <Content className="app-content">
          <div className={`page-container${wide ? " is-wide" : ""}`}>
            <div className="page-body">{children}</div>
            <footer className="site-footer">
              <span className="site-footer-label">在线核验</span>
              {VERIFY_LINKS.map(link => (
                <a key={link.href} href={link.href} target="_blank" rel="noopener noreferrer">
                  {link.label}
                </a>
              ))}
            </footer>
          </div>
        </Content>
      </Layout>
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
                <Route path="/" element={<QuickStart />} />
                <Route path="/quick-start" element={<Navigate to="/" replace />} />
                <Route path="/project-configs" element={<Navigate to="/" replace />} />
                <Route path="/stress/new" element={<StressNew />} />
                <Route path="/cache-hit/new" element={<CacheHitNew />} />
                <Route path="/audit/new" element={<AuditNew />} />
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
                <Route path="*" element={<Navigate to="/" replace />} />
              </Routes>
            </Shell>
          </Protected>
        }
      />
    </Routes>
  );
}
