// 暂时隐藏的页面入口：仅从导航和快捷入口中移除，路由与页面代码保留，便于随时恢复
export const HIDDEN_ROUTES = new Set([
  '/request-audit/new',
  '/injection/new',
  '/attacks',
])
