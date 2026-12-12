# Token 口径与手工 Token 基准 · 进度文档

- 日期：2026-11-26
- 状态：功能已实现并通过测试，**代码尚未提交**；运行中的 8788 后端需要重启
- 术语：原“Token 家族”已统一改名为 **Token 口径**

---

## 1. 需求背景

Token 审计的流程是：提示词库维护提示词 → 审计页选择提示词和目标 → 对比上游返回的输入 Token 与本地 Token 数。

本地 Token 原先完全依赖分词器估算，与实际值常有偏差。本次增加：

1. 渠道（上游）可标注 Token 口径（家族 / 平台，任意层级）。
2. 提示词可按口径维护实际输入 Token 数。
3. 未维护时回退本地分词器；维护后以手工值为准。
4. 审计页自动继承渠道的协议、分词器，不再逐行手选。
5. 审计报告可把实测值一键写回提示词基准。

---

## 2. 已完成的改动

### 2.1 数据模型

| 对象 | 字段 | 说明 |
| --- | --- | --- |
| `targets` | `token_family` | 渠道口径路径，如 `gemini/vt` |
| `prompts` | `token_overrides_json` | 路径 → 手工 Token 数，如 `{"gemini":31,"gemini/vt":34}` |
| `prompts` | `token_overrides_hash` | 维护基准时的内容 SHA-256，用于自动失效 |

- 设置表 `settings` 的键 `token.families` 保存口径树。
- 旧数据库通过 `ensureColumn` 自动补列，已在真实数据库副本上验证迁移。

**默认口径树**（可在设置页任意增删、改名称；标识创建后不可改）：

```text
gemini  → as, vt
gpt     → openai, az
claude  → an, awsb
```

> `12`、`3` 只是用户举例，已确认**不内置**。

### 2.2 匹配规则

提示词基准按以下顺序匹配渠道口径：

```text
完整路径 → 逐级父路径 → 本地分词器
```

示例：

```json
{
  "gemini": 31,
  "gemini/vt": 34
}
```

- 渠道口径 `gemini/vt` → 命中 34。
- 渠道口径 `gemini/as` → 回退父级，命中 31。
- 没有命中 → 使用分词器。

### 2.3 内容变更保护

- 保存基准时记录当前提示词内容的 SHA-256。
- 内容变更后摘要不一致，基准自动失效并回退分词器。
- 普通保存不会把旧数值重新启用。
- 以下操作会重新校准并更新摘要：
  - 修改任意一个基准数值；
  - 编辑弹窗勾选“沿用现有校准值，并按新内容重新校准”；
  - 审计报告点击“存基准”。
- 报告“存基准”时，如果原基准已失效，只保留本次写入的值，避免把其他过时的口径值一并启用。

### 2.4 审计运行时

- `engine.ExecRequest` 新增 `LocalTokensOverride`。
- 命中手工基准时：
  - `LocalPromptTokens` 使用手工值；
  - 来源标记为 `manual`；
  - 响应缺少 usage 时也用它兜底。
- 报告判定：
  - `OverheadPct = 上游上报输入 Token - 本地基准`；
  - `localSource = manual` 参与注入判定；
  - 原因显示“上报值比手工基准高 X%”。
- 渠道口径存在时，本地可比性判定优先信任口径，而不是模型名（适配中转站重命名模型）。
- 口径为空或无法识别时，回退按模型名推断。

### 2.5 审计页自动映射

Token 审计的对比目标行已移除「协议」「分词器」两个手动选择框：

- 协议：直接使用所选渠道的协议；渠道为 `auto` 时保持自动推断。
- 分词器：按渠道口径根节点推导：
  - `gemini` / `google` → `gemini`
  - `gpt` / `openai` / `azure` / `az` → `tiktoken`
  - 其他或未标注 → `auto`
- 预算估算与实际提交使用同一套推导逻辑。
- 请求差异审计页面**仍保留**逐行手动选择，未改动。

### 2.6 一键回填

审计报告矩阵中每个成功单元格都有“存基准”，点击后弹出路径选择：

- 写入值：本次重复请求的输入 Token 中位数，可在写入前修改。
- 写入路径：默认预填该目标的末级口径；口径未到模型级时，模型默认取该列目标模型。可改选家族 / 平台 / 模型，模型候选合并口径树、本次报告目标与提示词库已有基准。
- 请求差异审计的用例不是提示词库条目，因此不显示「存基准」。
- 提示词库已有的基准以标签列出，点击即可填入对应路径并覆盖。
- 目标未标注口径时仍可写入指定路径；审计会先按模型名匹配模型级基准，再回退家族级。
- 写入后刷新提示词列表、口径树与设置页。

### 2.7 前端页面

| 页面 | 改动 |
| --- | --- |
| `/prompts` | 新增“本地 Token”列；编辑弹窗按口径树逐级填写校准值；失效提示；新增/编辑切换时清空表单，修复数据串 |
| `/targets` | 上游表单新增“Token 口径”级联选择；列表新增对应列 |
| `/settings` | 新增“Token 口径”树编辑器：名称 / 标识 / 操作三列，支持任意层级新增、删除、保存 |
| `/audit/new` | 移除协议、分词器选择；自动按渠道映射 |
| 审计报告 | 显示“手工偏差”；单元格“存基准”支持选择家族 / 平台 / 模型路径 |

### 2.8 修复记录

- **数据串**：编辑不同提示词时复用同一个 Form 实例，AntD 默认 `preserve: true` 导致上一条提示词的校准值残留。已通过 `form.resetFields()` + `Form preserve={false}` 修复并验证。
- **示例被内置**：`gemini/12`、`gemini/3` 已从默认口径树移除。

---

## 3. 主要代码位置

### 后端

- `backend/internal/tokenmeta/tokenmeta.go`
  - 口径树默认值、加载/保存/校验；
  - 基准归一化、失效判断、路径匹配。
- `backend/internal/model/model.go`
  - `Target.TokenFamily`；
  - `Prompt.TokenOverrides / TokenOverridesHash / TokenOverridesStale`；
  - `HashText`。
- `backend/internal/store/store.go`
  - 迁移与 `targets` / `prompts` 读写。
- `backend/internal/api/handlers.go`
  - 渠道口径校验；
  - 提示词基准创建/更新/导入；
  - `POST /api/prompts/{id}/token-reference`；
  - `GET/PUT /api/token-families`；
  - `/api/tokenizers/count` 支持 `promptId`；
  - `/api/meta` 返回 `tokenFamilies`。
- `backend/internal/api/server.go`
  - 新增路由。
- `backend/internal/engine/session.go`
  - 手工基准注入。
- `backend/internal/modules/tokenaudit/audit.go`
  - 审计时解析基准；
  - 报告字段 `TokenFamily`；
  - 判定逻辑与说明文案。
- `backend/internal/protocol/protocol.go`、`modules/modcommon/target.go`
  - `TargetInfo.TokenFamily` 传递。

### 前端

- `frontend/src/pages/Prompts.tsx`
- `frontend/src/pages/Settings.tsx`
- `frontend/src/pages/Targets.tsx`
- `frontend/src/pages/AuditNew.tsx`
- `frontend/src/components/TargetFormModal.tsx`
- `frontend/src/components/TargetModel.tsx`
- `frontend/src/components/AuditReportView.tsx`
- `frontend/src/types.ts`
- `frontend/src/api.ts`
- `frontend/src/styles.css`（口径树样式）

### 测试

- `backend/internal/tokenmeta/tokenmeta_test.go`
- `backend/internal/api/tokenreference_test.go`
- `backend/internal/modules/tokenaudit/audit_test.go`

### 文档

- `README.md`：Token 审计、接口表已同步。
- 本文档。

---

## 4. 接口速查

```http
GET    /api/token-families
PUT    /api/token-families            { "items": [ ...树... ] }
POST   /api/prompts/{id}/token-reference
       { "family": "gemini/vt", "tokens": 123 }   // tokens<=0 表示删除该路径
POST   /api/tokenizers/count
       { "model":"...", "strategy":"gemini", "targetId":"...", "promptId":"...",
         "messages":[{"role":"user","content":"..."}] }
```

`prompts` 创建/更新请求新增：

```json
{
  "tokenOverrides": { "gemini/vt": 34 },
  "recalibrate": false
}
```

`targets` 创建/更新请求新增：

```json
{ "tokenFamily": "gemini/vt" }
```

---

## 5. 验证情况

- `go test ./...` 全部通过。
- `npm run build` 通过。
- 浏览器实测：
  - `/prompts` 编辑弹窗口径树、数值保存；
  - 不同提示词之间不再串数据；
  - `/targets` 口径级联选择；
  - `/settings` 口径树新增、保存、刷新保留、删除；
  - `/audit/new` 目标行不再显示协议/分词器；
  - 渠道 `gemini/vt` 时估算请求实际发送 `strategy: "gemini"`；
  - 提交后的运行配置为 `protocol` 取渠道值、`tokenizer` 取口径推导值；
  - 浏览器无控制台错误（测试页的模型列表 400 来自临时假地址，与本次功能无关）。
- 用 130MB 真实数据库副本验证迁移，旧提示词和渠道无损。

构建产物：

- `backend/web` 已更新；
- 根目录 `apiunit` / `apiunit.exe` 已重新生成。

---

## 6. 当前注意事项

1. **必须重启 8788 后端**：当前运行的是旧的 `go run` 进程，不包含新接口；否则新前端请求 `/api/token-families` 会 404。
2. 现有渠道的 `token_family` 默认为空，需要在上游表单逐个标注口径；未标注时按模型名匹配基准，未维护时回退分词器。
3. 审计页的“对比本地分词器”开关（`CheckLocal`）原本就没有接入后端判定，本次未处理。
4. 请求差异审计仍使用逐行手动选择协议/分词器。
5. 口径树的“标识”是路径的一部分，创建后不建议修改；删除节点不会删除提示词里已有的基准数据，那些数据会保留但不再匹配。
6. 代码未提交 git。

---

## 7. 明天可继续的方向

按优先级参考：

1. **渠道口径批量维护**
   - 现有 65 个渠道手动标注较繁琐；
   - 可增加列表批量设置，或根据名称/域名给出建议值（如名称含 `gemini-as` → `gemini/as`）。
2. **请求差异审计是否也自动映射**
   - 如果确认要统一，可复用 `tokenizerForCaliber`。
3. **接上“对比本地分词器”开关**
   - 关闭时不做本地/手工偏差判定，避免当前开关无效。
4. **审计报告展示口径与来源**
   - 目标表头显示口径路径和本地来源（manual / tiktoken / gemini），方便排查。
5. ~~**模型级基准**~~ 已完成，见第 9 节。

---

## 8. 常用命令

```bash
# 后端
cd backend
go test ./...
go run ./cmd/server

# 前端
cd frontend
npm run dev
npm run build

# 完整构建
./build.sh          # Linux / macOS / Git Bash
.\build.ps1         # Windows PowerShell
```

---

## 9. 续：口径具体化到模型（2026-11-26 下午）

### 9.1 变更目标

口径层级固定为 **家族 → 平台 → 具体模型**。渠道只需标注到家族/平台，模型级在审计时由实际请求的模型自动拼接；匹配顺序从末级开始向上回退：

```text
gemini/vt/gemini-2.5-pro → gemini/vt → gemini → 本地分词器
```

### 9.2 实现要点

| 位置 | 改动 |
| --- | --- |
| `tokenmeta` | `MaxDepth=3`、`PlatformDepth=2`；新增 `ModelKey`（模型 ID 规范化）、`JoinModel`、`ResolveForModel`、`AcceptsPath`、`EnsureModelPath` |
| 标识规则 | 允许 `.`、`:`、`@`（模型版本号/标签）；保存时校验不超过三级，历史超深树仍可读取 |
| 审计运行时 | 末级口径 = 渠道家族/平台 + 请求模型；命中末级/平台/家族任一基准即使用，否则分词器 |
| 审计报告 | 单元格与目标汇总的 `tokenFamily` 改为末级路径；「存基准」默认预填末级路径，可改选家族 / 平台 / 模型 |
| 设置页 | 三级树：家族/平台可继续新增下级，模型级不再允许新增；标识输入自动规范化 |
| 提示词库 | 校准面板列出口径树全部节点；已有但未登记的模型路径也会列出，便于修改 |
| 渠道表单 | 口径级联只到平台，模型由审计请求决定 |
| 回填 | 模型级路径自动挂到口径树，设置页可直接看到并重命名 |

### 9.3 规范化规则

- 小写；
- 去掉 Google 的 `models/` 前缀；
- 保留 `a-z0-9._:@-`，其他字符（含 `/`）折叠为 `-`；
- 前后短横线去除。

示例：`models/Gemini-2.5-Pro` → `gemini-2.5-pro`；`anthropic/claude-3.5-sonnet` → `anthropic-claude-3.5-sonnet`。

### 9.4 验证

- `go test ./...` 通过；新增 `ModelKey`、`JoinModel`、模型级回退、口径路径校验、回填登记等用例。
- `npm run build` 通过。

---

## 10. 续：本地基准优先于分词器（2026-12-12）

### 10.1 问题

渠道未标注口径（或只标注到家族）时，审计直接回退本地分词器，提示词库中已按模型维护的基准没有参与匹配。

### 10.2 修复

- 模型级基准优先：按请求模型名匹配；模型带 `:free`、Bedrock `:0` 等渠道变体后缀时按基础模型名匹配。
- 家族级回退：渠道口径只到家族或未标注时，使用当前口径树中同家族的根节点（含根节点改名后的别名）。
- 平台级口径保持原有“模型 → 平台 → 家族”逐级回退，不混用其他平台的模型基准。
- 审计结果明细的“本地 Token”后标注来源：基准线 / 分词器 / 在线计数 / 估算。
- 报告回填预填本次实际命中的基准路径；未标注口径的目标也会校验所选路径是否会生效。
- 模型家族识别收敛到 `internal/modelfamily`，协议推断、推理模型判断与基准匹配共用同一规则。

### 10.3 验证

- `go test ./...`、`npm run build` 通过。
- 新增未标注口径、家族口径、自定义根节点、变体后缀等回归用例。
