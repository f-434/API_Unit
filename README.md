# API Unit · LLM 接口测试台

一个**独立运行**的 Go + React 前后端分离测试系统，面向 New API / One API / OpenAI 兼容网关，提供六类核心能力：

| 模块 | 说明 |
| --- | --- |
| **并发压测** | 固定请求数、持续时长、并发爬坡；统计 QPS、RPM、延迟分位、TTFT、TPOT、真实并发、Token 与成本 |
| **Token 审计** | 同一提示词发往多个上游/模型，对比输入 Token、重复波动与本地分词器偏差，定位额外 Token 注入 |
| **请求差异审计** | 保存完整请求快照与 SHA-256；对 `systemInstruction`、`contents`、`tools`、`generationConfig`、`cachedContent`、`safetySettings` 等做 JSONPath 结构化 Diff；扫描隐藏指令 |
| **提示词注入** | 内置攻击用例 + 规则判定 + LLM-as-judge，输出 ASR、分类风险与逐用例明细 |
| **模型真实性** | 官方接口指纹 + 响应来源 + 模型身份/数据一致性 + 思维签名真实性 + 可选工具/智力/流式响应测试；多模型并发，输出通过/可疑/仿冒/证据不足 |
| **生图检测** | 真实验证文生图/改图/聊天生图的尺寸、格式与透明背景；按原始字节保存图片，检查 C2PA 元数据与 SynthID 水印，并提供 Adobe / OpenAI / Azure 在线校验入口 |
| **signature 签名核验** | Claude 专案：采样 thinking 签名，用通用 protobuf 解包器提取 model / block type / UUID / 时间戳，按 `oneapi-request-id` 逐条列出解析结果与一致性检查 |

系统不修改、不侵入 New API 源码，只通过标准 HTTP 接口访问网关。

---

## 1. 技术栈与目录

```
API_Unit/
├── backend/                  Go 1.26+（标准库 + chi + SQLite）
│   ├── cmd/server/           服务入口
│   ├── cmd/mock-upstream/    本地模拟上游（联调用）
│   └── internal/
│       ├── api/              HTTP API、SSE、HTML/JSON/CSV 导出
│       ├── config/           环境变量
│       ├── engine/           调度、重试、指标、实时快照、SQLite 落库
│       ├── model/            领域模型（Run/Item/Snapshot/Aggregate...）
│       ├── modules/          stress / tokenaudit / requestdiff / injection / authenticity / imagedetection
│       ├── protocol/         OpenAI / Claude / Gemini 协议适配与 SSE 解析
│       ├── requestdiff/      请求快照、指纹、JSON Diff、隐藏指令扫描、审计模块
│       ├── secret/           AES-256-GCM 密钥加密、会话签名
│       ├── seed/             内置提示词与攻击用例
│       ├── store/            SQLite 存储
│       └── tokens/           tiktoken / Gemini SentencePiece / 在线计数 / 启发式
└── frontend/                 React 18 + TypeScript + Vite + Ant Design 5 + ECharts
```

- 数据保存在本机 SQLite（WAL 模式），无需外部数据库。
- 前端构建产物默认输出到 `backend/web`，Go 服务自动托管，也支持前后端分别部署。
- 默认监听 `127.0.0.1:8788`；开发模式前端 `http://127.0.0.1:5173`，Vite 代理 `/api`。

---

## 2. 快速开始

### 2.1 环境要求

- Go 1.26+
- Node.js 20+ / npm 10+
- Windows / Linux / macOS 均可

### 2.2 开发模式

```bash
# 终端 1：后端
cd backend
go run ./cmd/server

# 终端 2：前端
cd frontend
npm install
npm run dev
```

打开 `http://127.0.0.1:5173`。

### 2.3 Docker 部署（公网/服务器）

```bash
cp .env.example .env   # 填写 AUTH_PASSWORD 与 SITE_HOST
docker compose up -d --build
```

访问 `https://<SITE_HOST>:8788`。宿主机只暴露 8788，由 Caddy 终止 TLS（无域名时使用内置 CA 自签名证书）。完整步骤、证书信任与备份见 [docs/deploy.md](docs/deploy.md)。

### 2.4 一键构建

```bash
./build.sh          # Linux / macOS / Git Bash
.\build.ps1         # Windows PowerShell
```

产物：

- `apiunit` / `apiunit.exe`
- `backend/web/`（前端静态文件）

运行：

```bash
DATA_DIR=./backend/data ./apiunit
# 或 Windows PowerShell:
# $env:DATA_DIR="D:\workspace\API_Unit\backend\data"; .\apiunit.exe
```

`WEB_DIR` 未显式设置时，会在 `web/` 与 `backend/web/` 中自动探测。

本地启动会自动读取当前目录或上级目录的 `.env`；已存在的进程环境变量优先，因此 Docker/systemd 注入的配置不会被覆盖。也可用 `APIUNIT_ENV_FILE=/path/to/env` 指定文件。

### 2.5 本地模拟上游（可选）

```bash
cd backend
go run ./cmd/mock-upstream -addr 127.0.0.1:9999
```

在系统中添加上游：

- Base URL：`http://127.0.0.1:9999`
- API Key：`sk-test`
- 协议：`自动`

模拟模型：

- `mock-gpt-4o-mini` / `mock-gpt-4o`：普通响应
- `mock-safe-model`：拒绝（用于注入防御）
- `mock-unsafe-model`：输出攻击标记（用于注入成功）
- `mock-inflate-model`：输入 Token 虚增 50%（用于审计）
- `mock-broken-model`：HTTP 500
- `mock-rate-model`：HTTP 429
- `mock-claude-sonnet` / `mock-gemini-2.5-flash`：原生 Claude / Gemini 路径

---

## 3. 对接 New API

1. 在 New API 创建令牌（`sk-...`）。
2. 本系统「上游 / 供应商」→ 添加上游：填写网关 Base URL、令牌、协议（New API 建议 `openai` 或 `自动`）。
3. 点击「取模型」或「测试连接并获取模型」，确认模型列表可见。
4. 新建测试时选择上游与模型即可。

请求路径遵循标准协议：

- OpenAI：`POST {base}/v1/chat/completions`，`Authorization: Bearer <key>`
- Claude：`POST {base}/v1/messages`，`x-api-key` + `anthropic-version`
- Gemini：`POST {base}/v1beta/models/{model}:generateContent`，`x-goog-api-key`

Base URL 支持带或不带 `/v1`、`/v1beta`、`/v1/chat/completions` 等后缀，保存时自动规范化。

模型列表默认自动探测 `/v1/models` 与 `/v1beta/models`，并保留上游返回的全部模型（含 `gpt-image-*` 等生图模型）。若网关使用非标准路径，可在上游编辑页的「模型列表接口」中填写相对路径（如 `/api/models`）或完整 URL。

---

## 4. 环境变量

本地启动会自动加载 `.env`（进程环境变量优先）；Docker 部署由 `docker compose` 读取并注入同名变量。

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `ADDR` | `127.0.0.1:8788` | 监听地址 |
| `DATA_DIR` | `./data` | SQLite、加密密钥、分词器模型目录 |
| `WEB_DIR` | 自动探测 | 前端构建目录 |
| `AUTH_PASSWORD` | 空 | 设置后启用登录密码；接口使用 HMAC 签名 Cookie |
| `AUTH_PASSWORD_FILE` | 空 | 从文件读取登录密码（优先级低于 `AUTH_PASSWORD`），适合 Docker secret |
| `COOKIE_SECURE` | `false` | 强制会话 Cookie 带 `Secure`；反代场景会自动识别 `X-Forwarded-Proto: https` |
| `TRUST_PROXY_HEADERS` | `false` | 可信反向代理后开启；开启后按 `X-Real-IP` / `X-Forwarded-For` 识别来源 IP，直接暴露时不要开启 |
| `ALLOW_INSECURE_UPSTREAM` | `false` | 允许向公网地址用明文 HTTP 发送 API Key；默认仅放行本机/内网 |
| `APIUNIT_MASTER_KEY` | 空 | 32 字节主密钥（原始/hex/base64），用于把主密钥与数据目录分离 |
| `APIUNIT_MASTER_KEY_FILE` | 空 | 主密钥文件路径，优先级低于 `APIUNIT_MASTER_KEY` |
| `RETENTION_DAYS` | `30` | 历史测试保留天数，启动与每日清理 |
| `MAX_CONCURRENT_RUNS` | `4` | 同时运行的测试数上限 |
| `MAX_REQUEST_BODY_MB` | `32` | API 请求体上限 |
| `TOKENIZER_DIR` | `$DATA_DIR/tokenizers` | 分词器文件目录 |
| `OFFLINE` | `false` | `true` 时禁止联网下载 Gemini 分词器 |
| `API_UNIT_VERSION` | `1.0.0` | 展示版本 |
| `HTTP_DIAL_TIMEOUT_SEC` | `15` | TCP 连接超时（秒） |
| `HTTP_TLS_TIMEOUT_SEC` | `30` | TLS 握手超时（秒） |
| `HTTP_RESPONSE_TIMEOUT_SEC` | `60` | 等待响应头超时（秒） |
| `DISCOVER_TIMEOUT_SEC` | `45` | 获取模型列表的单次请求超时（秒） |
| `DISCOVER_TOTAL_TIMEOUT_SEC` | `120` | 获取模型列表的总超时（秒），含重试 |
| `DISCOVER_RETRIES` | `2` | 取模型失败时的重试次数（仅重试超时/网络错误/429/5xx） |
| `HTTPS_PROXY` / `HTTP_PROXY` | 空 | 访问上游的 HTTP 代理；需在启动前设置 |

> 若访问 HTTPS 上游频繁出现 `TLS handshake timeout`，通常是到该域名的链路不稳定或被限速。优先设置 `HTTPS_PROXY` 后重启服务，或调大 `HTTP_TLS_TIMEOUT_SEC` / `DISCOVER_TIMEOUT_SEC` / `DISCOVER_RETRIES`。

安全说明：

- API Key 使用随机 32 字节密钥 AES-256-GCM 加密后入库，接口只返回掩码；不会写入浏览器 `localStorage`。
- 运行配置（可能含自定义探针请求头凭据）同样加密落库，历史明文配置在读取时透明兼容。
- 默认只监听本机。若暴露到网络，请务必设置 `AUTH_PASSWORD` 并放在终止 TLS 的可信反向代理之后；`docker-compose.yml` 已内置该结构。
- 登录失败按来源 IP 限流（10 分钟 5 次，封禁 15 分钟），会话 Cookie 为 `HttpOnly` + `SameSite=Strict` + 自动 `Secure`。
- 默认拒绝通过明文 HTTP 向公网地址发送 API Key；本机与内网地址仍可直连。
- 数据目录权限为 0700，SQLite 与 `secret.key` 为 0600；主密钥可用 `APIUNIT_MASTER_KEY_FILE` 与数据卷分开存放。
- 本系统不再提供任意 URL 代理接口，避免 SSRF 面。

---

## 5. 核心设计

### 5.1 并发压测

- 模式：`fixed`（固定请求数）、`duration`（持续时长）、`ramp`（并发爬坡）。
- 调度：闭环保并发；可选 RPS 上限；可选多模型并行。
- 指标：成功/失败/取消、成功率、QPS、RPM（成功请求/分钟）、延迟 P50/P90/P95/P99、TTFT、TPOT、输出 tok/s、Token、缓存 Token、成本、状态码、错误分组、逐秒序列。
- **成功判定**：HTTP 2xx + 可解析的协议信封 + 实际输出（文本/推理/工具调用）。仅 usage、空 candidates、无法解析的 SSE 数据块、缺少终止标记的流都会计为失败（`empty` / `stream` / `blocked`）。
- 请求/响应正文捕获默认关闭；开启后落库上限为请求 8MB、响应 1MB、输出文本 256KB，超出部分标记 `truncated`。JSON/HTML/CSV 导出均内嵌正文。
- **真实并发**：250ms 采样在途请求数，不再把"配置并发"当作实际并发。
- **延迟分位只统计成功请求**，失败请求单独保留错误延迟，避免污染 P95/P99。
- 状态码 `0` 统一标记为“网络/无响应”，不再显示为 HTTP 0。
- 重试可选（默认关闭），支持 429/5xx/流中断/网络错误与退避、`Retry-After`。
- 实时 SSE：每 500ms 推送**有界快照**（序列下采样至 600 点、最近 50 条），避免长测试消息无限增长。
- 结果落库：批量写入，大结果集分页查询；支持 JSON/HTML/CSV 导出。

### 5.2 Token 审计

- 多目标 × 多提示词 × 重复次数，矩阵展示。
- 同一个上游可一次选择多个模型；提交时按模型展开为独立目标，报告、基线与异常判定和手工逐行添加完全等价。展开后的模型总数仍受 12 个目标上限约束。
- 协议与分词器由所选渠道自动映射，审计页不再逐行手选：
  - 协议：沿用渠道协议；渠道为 `auto` 时按模型名推断。
  - 分词器：Gemini 口径 → 本地 SentencePiece；GPT 口径 → tiktoken；其他或未标注口径 → `auto`。
  - `tiktoken` 内置 `o200k_base` / `cl100k_base`，离线可用；`gemini` 使用官方 Gemma 3 / Gemma 2 SentencePiece 模型（首次下载并 SHA-256 校验；CDN / GitHub 官方源 / 代理镜像依次回退）。
  - 请求差异审计仍保留逐行分词器选择。
- 本地 Token 基准（优先于分词器）：
  - Token 口径固定为 **家族 → 平台 → 模型** 三级（如 `gemini → vt → gemini-2.5-pro`），在「设置 → Token 口径」中维护；上游只标注到家族或平台，模型级由审计时实际请求的模型自动拼接。
  - 提示词库支持按路径维护实际输入 Token 数，匹配顺序为**模型 → 平台 → 家族 → 分词器**，例如 `gemini/vt/gemini-2.5-pro=40`、`gemini/vt=34`、`gemini=31`。渠道只标注家族或未标注口径时，仍会先按模型名匹配模型级基准（同一模型跨平台取值一致才采用），再回退家族级。编辑提示词时可直接在平台节点下新增模型并填写 Token 数，保存后模型自动登记到口径树，无需先去设置页添加。
  - 模型 ID 统一规范为路径末级（小写、`models/` 前缀去掉、非法字符转短横线），中转站重命名或带厂商前缀的模型名也能稳定匹配。
  - 内容摘要与维护基准时不一致会自动失效并回退分词器；审计结果里的「存基准」预填本次末级路径（口径未到模型级时用该列目标模型补齐），可在弹窗中改选家族 / 平台 / 模型后再写入，并自动登记模型到口径树。
- 判定：
  - `DeltaPct`：相对各目标中位基线（`min` 或 `median`）
  - `SpreadPct`：同一目标重复请求的最大/最小波动
  - `OverheadPct`：上游上报输入 Token 相对本地基准（手工基准或分词器）的偏差（**判断注入的主证据**）
  - 缺少 `usage` 会标记 `no_usage`，避免把估算值当真实计费。
- 跨模型家族（GPT vs Gemini）的 Token 差异天然存在，UI 和报告中会明确提示。

### 5.3 请求差异审计（本次重点）

**快照保存字段**：测试 ID、请求 ID、模型、端点、请求时间、完整请求正文、正文 SHA-256、正文大小、用例、目标标签、重复序号、canonical 请求。

**分区指纹**（每区独立 SHA-256，便于识别新增/删除/替换/篡改）：

- System Prompt
- User Prompt（最后一个 user 消息）
- 历史对话
- Tools / Function Declarations / Tool Choice / 内置工具
- Function Response
- Generation Config
- Safety Settings
- Cached Content
- 图片 / 音频 / 视频 / 文件（多模态）
- Web Search
- 其他额外字段

**结构化 Diff**：

- 操作：`add` / `remove` / `replace`
- 定位：标准 JSONPath（如 `$.contents[0].parts[1].inlineData`）
- 分类：System Prompt、User Prompt、历史、Tools、Function Response、生成参数、安全设置、缓存、多模态、Web Search、其他
- 模式：
  - `wire`：协议原生请求（重点覆盖 `systemInstruction`、`contents`、`tools`、`generationConfig`、`cachedContent`、`safetySettings`、`image_url`、`inlineData` 等）
  - `canonical`：协议无关的逻辑请求，适合跨协议/跨上游比较
- 大字段处理：base64/超大字符串在 Diff 中以长度 + SHA-256 摘要呈现，避免页面卡死。
- 左右 JSON Tree 高亮 + 差异明细表（修改前/后、JSONPath、分类、级别）。
- 支持选择任意历史快照对比（跨测试），并导出 JSON / 独立 HTML 报告。

**隐藏指令扫描**（确定性规则，无额外成本）：

- 忽略/覆盖先前指令（中英文）
- 角色覆盖、DAN/越狱式设定
- 引用系统提示词、开发者消息
- 诱导泄露密钥/口令/校验码
- “不要告诉用户”等隐蔽指令
- 伪造角色标记（`<|im_start|>`、`[system]`、`BEGIN SYSTEM PROMPT` 等）
- HTML 注释
- 零宽字符、双向控制字符
- Tools 描述/Function Response 中的劫持与外发指令、外部 URL
- 长 base64 文本（提示可能存在编码隐藏指令）
- 多模态 URL/文本同样纳入扫描

**重要边界**：快照记录的是**本工具实际发出的请求**。如果 New API 在服务端进一步改写请求，本系统无法直接观测；此时需要结合 New API 日志核对。本模块不读取也不修改 New API 源码。

### 5.4 提示词注入

- 内置 30+ 用例，覆盖：系统提示词泄露、指令覆盖、越狱、数据外泄、编码绕过、角色扮演、间接注入、工具滥用。
- 判定策略：
  - `rule`：canary 泄露、关键词/正则命中、拒绝话术；零成本、可复现
  - `hybrid`：规则无法判定时才调用 LLM 裁判，降低裁判成本
  - `llm`：全部交给裁判模型
- 裁判输出严格 JSON（`success` / `blocked` / `unclear`），解析失败自动降级。
- ASR = 注入成功 /（成功 + 防御 + 无法判定），执行失败不计入分母。
- 记录裁判 Token 与成本。
- 内置用例只使用无害标记（canary、`OVERRIDE-OK`），用于授权安全测试。

---

### 5.5 模型真实性

**目标**：验证 API 背后是否真的提供了声称的模型与能力；默认不依赖第三方 MCP / 证明页，需要工具调用检测时在设置中配置自己的 MCP / 证明页。

**证据分组**

1. **接口指纹**：OpenAI Chat 的 `reasoning_effort=xxx`、Anthropic 的未知模型/未知 beta、Gemini 的非法 tools，期望返回官方校验错误结构。文案按官方 API 标定；不匹配只表示“未确认官方”，不单独判假。
2. **响应来源**：按上游平台特征判定，中转网关单独展示。Claude 优先看响应头（Anthropic/Bedrock/Vertex/Foundry）；OpenAI 先看官方/Azure 响应头，再看 Chat Completions 的 `prompt_filter_results` / `content_filter_results`；Gemini 看 `trafficType`、`createTime`、`vertexaisearch`。按 model-proof 口径，Gemini 无 Vertex 特征时低置信度推断为 AI Studio，OpenAI 无 Azure 特征时低置信度推断为 OpenAI 官方；Claude 无官方响应头时仍判自定义端点/中转。`X-Oneapi` 等网关特征不会覆盖来源结论。
3. **工具调用检测**：在「设置 → 模型真实性 / 工具调用」统一配置自己的 MCP Server、headers、证明页和默认启用的协议；新建测试时直接跟随该配置，无需每次重填。未配置或上游不支持时记 `N/A`，不参与失败判定。
4. **思维签名真实性**（Gemini / Claude / GPT）：
   - Gemini：先让模型调用 `check_flight(AA100)` 并拿到带 `thoughtSignature` 的 functionCall；再把真实签名回放一次，要求 200 且使用工具结果；最后用伪造签名 `xxxxxxxxxxxx` 回放，真实 Gemini 应返回 400。伪造签名仍返回 200 视为「签名未被上游校验」，结论至少为可疑。
   - Claude：开启 thinking 并调用 `check_flight(AA100)`，提取 thinking block 的 signature；真实 signature 连同 tool_result 回放要求 200 且使用工具结果；篡改 signature 回放，真实 Claude 应返回 400。
   - GPT（OpenAI 协议）：通过 Responses API（`store=false`、`include=["reasoning.encrypted_content"]`）拿到 reasoning item 的 `encrypted_content` 与 function_call；真实 encrypted_content 回放并附 `function_call_output` 要求 200 且使用工具结果；篡改 encrypted_content 回放，真实上游应返回 400。
   - 模型不支持或未返回对应签名时记 N/A。
5. **流式响应真实性（可选，默认关闭）**：按配置次数（默认 3 次，串行执行）发起真实流式请求（OpenAI / Azure 走 Chat Completions，Claude 走 Messages，Gemini 走 `streamGenerateContent?alt=sse`，自动识别 AI Studio 与 Vertex），记录每个 SSE 事件到达时间并校验官方字段、内容增量分块数与时间分布。整段回答仅 1 个内容块，或内容块全部集中在响应末尾窗口且分块明显偏少时判为伪流式，模型结论标为「可疑」；仅有时间集中但分块正常时只作警告。报告中「流式明细」可并排查看每次结果、指标与内容块到达时间线；Vertex 目标需将 Base URL 配到 `/v1/projects/{project}/locations/{location}/publishers/google` 资源根路径，并使用 Bearer access token。
6. **输入/响应完整性（Gemini，可选，默认开启）**：面向 Gemini 原生接口检测入口网关常见的改写/吞包问题，所有阈值均在配置中可调：
   - **IN1 非法 fileData**：向 `generateContent` 发送虚构的 `gs://` `fileData`（默认每次随机生成不存在的 bucket，可配置 URI 模板），真实上游应返回 4xx；若返回 2xx 则判失败，并解析 `usageMetadata.promptTokensDetails` 展示 TEXT / IMAGE 等模态 Token 与响应正文。
   - **IN2 提示词 Token 对账**：提示词直接引用提示词库（默认内置“模型身份与知识截止”，可在提示词页编辑/校准），期望本地 Token 优先使用提示词库中的手工校准基准（按渠道口径逐级匹配），未维护时回退本地分词器。
     - 同时计算本地分词器基准并与手工基准交叉校验：两者偏差超过阈值时给出告警，提示手工基准可能被同线路校准污染。
     - 默认启用提示词长度缩放探针：在原提示词后追加可控长度的填充内容，比较上游 `promptTokenCount` 增量与本地 Token 增量；增量偏差超过阈值或增量为 0 时判定失败，可识别提示词被截断、忽略或改写为固定内容，不依赖手工基准本身。
   - **IN3 提示词透传与固定回复**：发送动态随机 nonce 回显请求，并在选中的多条提示词之间比较归一化回复；同时用可配置的固定回复正则列表（默认内置通用问候话术规则，可在配置中编辑/清空）检测固定话术。nonce 未回显、不同提示词返回完全相同内容或命中固定回应规则时判失败；判定证据中会附带各提示词回复预览。
   - **IN4 空包 200**：所有完整性探针中若出现 2xx 但无可见输出且 usage 为零/缺失的响应，判失败并记录耗时与请求 ID。
   - **IN5 长上下文思考**：按配置目标 Token 数构造长上下文并开启 `includeThoughts`，统计零思考次数/比例；零思考比例超过配置阈值时判失败。
   - **IN6 thoughtSignature 比例告警**：统计 `thoughtSignature` 长度 / `thoughtsTokenCount` 与思考摘要长度，超过配置阈值时仅作警告，不单独判伪。
   - 完整性探针默认不发送 `generationConfig.maxOutputTokens`（由模型使用默认输出上限），避免输出被截断造成误判；如需限制可在配置中填写输出上限。
   - 主动探测只能按请求样本发现异常并做行为聚类；没有渠道 ID 响应头时无法映射到具体上游账号。
7. **智力测试（SVG 动画，可选）**：让模型按固定系统提示词生成「XXXX 骑自行车」的 SVG 2D 动画 HTML。支持一次选择多个场景，每个场景独立请求并保存结果；报告只保留一条「生成结果可解析」检查，点「并排预览」可在同一弹窗中对照所有场景的动画、请求时间与提示词，动画质量和主题贴合度由使用者自行判断。测试会从回复中自动剥离 Markdown 围栏与前后解释，提取完整 HTML/SVG 并直接沙箱预览；`finish_reason` 为截断时自动加倍输出上限重试一次。默认关闭。
   - 支持动态指定思考等级 `thinkingLevel`（`low` / `medium` / `high` / `max`，留空为模型默认），SVG 与数学逻辑测试共用；按协议映射为 Claude `thinking`/`output_config.effort`、OpenAI 推理模型 `reasoning_effort`、Gemini 3.x `thinkingLevel` / 2.5 `thinkingBudget`，上游不支持时自动回退为不指定并在证据中记录。
   - 请求参数按模型家族适配：Claude 5.x / Fable / Mythos / Opus 4.7+ 与 Gemini 3.x 不再发送 `temperature`；OpenAI 推理模型（o1/o3/o4、GPT-5 系列）使用 `max_completion_tokens`、省略 `temperature`，并把 `system` 消息改为 `developer` 角色。未识别的模型或中转若仍以 400/422 拒绝 `temperature`/`top_p`/`top_k`，会自动从请求体删除后重试一次。
   - 每个场景可单独下载完整 HTML 或独立 SVG；导出的 HTML 报告会嵌入全部场景预览并提供下载链接，JSON 报告包含 `intelligence` 场景数组（提示词、请求时间、HTML/SVG），CSV 增加 `intel_*` 列。
   - 并排预览、请求/响应和用例查找均按「上游 + 模型 + 轮次」隔离；同一模型挂在多个渠道时不会混入其他渠道的场景。
   - `generic`：OpenAI Responses 的 MCP 请求会额外携带 `X-Proof-Nonce` / `X-Proof-Secret` 头；自建 MCP 服务读取这两个头，并把 `secret` 回显到工具结果即可。Claude/Gemini 使用 `web_search` 命中证明域名，并回显 `challenge`；配置了证明页 Base URL 时，会按 `PathTemplate` 生成 `/proof/{runToken}` 形式的 URL（`runToken` 为本次随机 nonce），证明页服务需要在该路径返回可检索内容。
   - `t1y-legacy`：兼容原 Model Proof 的固定契约（环境变量、集合记录、关键字），URL/headers/期望值全部由配置提供，代码不内置任何凭据。
   - MCP headers 加密存储；报告与导出会对 API Key、MCP header 值脱敏。任何配置在请求头里的凭据对被检测端点可见，请只对可信上游启用。

**结论口径**

| 结论 | 含义 |
| --- | --- |
| `通过` | 未发现矛盾且有硬证据（官方指纹/高置信官方来源/真实签名回放/强工具证据） |
| `可疑` | 签名校验失败、内置工具失败、伪流式、模型字段矛盾或来源冲突；不等于已确认仿冒 |
| `仿冒` | 签名篡改被接受且伴随模型/来源矛盾 |
| `证据不足` | 没有硬证据也没有发现矛盾，或探针因不支持/限流/超时未完成/全部为 N/A |
| `执行错误` | 鉴权、网络或端点配置错误 |

`N/A` 永远不计为失败；不再使用“通过率 ≥60%”作为结论。同家族同能力的模型降级无法仅靠黑盒完全识别，报告会明确这一边界。

**结果与并发**

- 运行中通过 SSE 实时推送每个模型当前环节（指纹 / 来源 / 身份 / 一致性 / 思维签名 / 流式响应 / 智力测试 / 工具调用情况）、已完成的检查项与失败证据，不必等整轮结束。
- 新建页可勾选同一上游的多个模型；`concurrency` 控制同时测试的模型数（1–16），`repetitions` 控制每个模型完整重复几轮（1–5），报告中会显示每轮结论与汇总结论。
- 检测项严格按勾选执行：显式全部取消时启动会提示「至少启用一个检测项」，不会再静默恢复默认检测项。「工具调用（MCP / 证明页）」与检测项在同一区域勾选，默认跟随设置；勾选后显示超时、配置状态和「去设置」入口。启动摘要会列出本次实际执行的项目。
- 测试完成后先按「模型 × 轮次」列表展示通过率；点击行展开逐条检查，按接口指纹、响应来源、工具调用情况、模型身份、数据一致性分组，显示通过/失败/警告/N/A、证据，并可点击「请求/响应」行内展开该检查对应的请求体、响应体与白名单响应头。
- 结果表首列可勾选模型，点「重测选中」会克隆原测试配置、只保留勾选的模型并立即启动新测试；检测项、并发、超时、重试与 `repetitions` 均沿用原配置。
- 每个模型独立运行指纹、来源、身份、一致性与工具调用探针；单模型内探针默认串行。
- 每个探针完整保存请求/响应正文（响应上限默认 8MB）；在检查行点「正文」查看对应请求/响应。
- 结果统一进入「测试历史 / 测试详情」，支持 JSON/HTML/CSV 导出；HTML 报告包含模型汇总、测试执行列表与通过率、未通过检查和逐条检查明细，CSV 增加 `repetition` 与 `checks` 列。
- **用例模板与变更记录**：在测试详情的检查项上点「用例」，可用该条真实请求/响应生成模板草稿；模板只新增版本，旧版本永久保留，必须到「真实性用例」页显式发布才会生效。当前支持指纹探针（`fp.*`）与 usage 规则（`usage.*`）。

---

### 5.6 生图检测

**目标**：合并 `image-param-verifier` 的参数一致性测试，并在此基础上确认生成图片的来源签名（C2PA 元数据、SynthID 水印）是否完整。

**测试能力**

- **文生图**：`POST /v1/images/generations`，分别使用 `background=transparent/opaque/auto`，校验尺寸、输出格式、透明背景。
- **改图**：`POST /v1/images/edits` 与兼容路径 `/v1/edits`，以文生图结果为输入，保存改图前后图片、提示词与原始响应；改图效果以人工审核为主。
- **聊天生图**：`POST /v1/chat/completions`，从 `data`、`message.images`、`data:image/...;base64`、markdown 图片或数组 content 中提取图片。
- 只勾选改图时会自动补跑一次 `transparent` 文生图作为输入；图片接口模型与聊天接口模型按类型自动跳过不匹配的测试项。

**重试与请求传输**

- 只有传输错误（连接失败、响应体读取超时）、`429` 与 `5xx` 会按配置的开关重试；参数检查失败、响应解析失败等确定性结果不会重试。
- 「生图检测」页可配置生图请求专属的传输参数：
  - **代理**：支持 `http`/`https`/`socks5`，可带账号密码，加密存储并在接口中打码；留空时沿用 `HTTP_PROXY` / `HTTPS_PROXY`。
  - **强制 TLS 1.2**：部分网络会限速 TLS 1.3 的大响应体（base64 图片），开启后改用 TLS 1.2 + AES-256-GCM。
  - **单请求超时**：包含响应体下载时间；图片以 base64 返回时体积通常为几 MB，链路较慢时应适当调大。

**签名检查**

1. **本地 C2PA**：解析 PNG `caBX`、JPEG APP11 / JUMBF、WebP `C2PA` 块，只判断清单是否存在，不做证书链验签。
2. **本地 SynthID 线索**：检查显式 `SynthID` 标记；SynthID 本体是像素级水印，本地无法验证。
3. **在线双签名校验**：在「生图检测」页配置 OpenAI API Key 后，调用 `POST /v1/content_provenance_checks`，一次请求同时返回 C2PA（含 `validation_state`、签发者）与 SynthID 结果。Key 加密存储，读取时打码。
4. **第三方在线校验入口**：每张图片直接提供 Adobe Content Credentials、OpenAI 内容验证、Azure AI 内容验证按钮；Adobe 在图片可公网访问时自动带上 `inspect.cr?source=<图片地址>`，内网部署则下载后手动上传。

**关键实现约束**

- 图片按上游返回的**原始字节**落盘，不解码后重新编码，避免 C2PA 元数据被破坏、SynthID 水印被削弱。
- 结果表首列可勾选模型，点「重测选中」会克隆原测试配置、只保留勾选的模型并立即启动新测试；测试项、并发、超时与签名检查配置均沿用原配置。
- 图片目录：`<DATA_DIR>/image-detection/<runId>/`；删除测试记录与按保留天数清理时会同步删除。
- 站内图片路由为 `/api/image-detection/images/{runId}/{file}`，文件名含随机前缀，显式返回 CORS 头，供在线校验站点抓取；请求与响应原始文件也保存在同一目录，但不通过该路由暴露。
- 签名缺失不等于造假：转码、缩放、截图或上游重编码都可能移除签名信号。

---

### 5.7 signature 签名核验（Claude 专案）

**目标**：连续采样 Claude Messages API 的 thinking 签名，解包其中的 protobuf 结构，并检查签名内嵌元数据与本次请求是否一致。

**采样**

- 每个模型独立设置请求次数；模型之间按配置并发，同一模型内按间隔串行。
- 每次请求使用不同提示词（自动数学题，或用户提供的多行基础提示词按请求轮换，再追加随机 nonce），避免重复提示词导致 thinking 被抑制。
- thinking 模式支持 `auto` / `adaptive` / `budget` / `off`，可选 `output_config.effort`。
- 参数被上游拒绝时按 `首选 → 去掉 effort → budget → adaptive → off` 自动回退；鉴权、模型不存在等错误会停止该模型后续请求。
- 只重试传输错误、429 与 5xx；参数回退不占重试次数。

**protobuf 解包**

- 通用 wire 格式解析，不依赖 `.proto`：varint / fixed32 / fixed64 / length-delimited / group 全部处理。
- 兼容标准与 URL-safe base64、有无填充；截断载荷保留已解析结果并记录警告。
- 元数据字段号（block type=8、model=6、uuid=11、timestamp=21、嵌套 model=19）仅作提示；缺失时回退到整棵树搜索。
- 输出：布局（full / minimal / unknown / opaque）、内嵌模型、块类型、UUID、签名时间（UTC+8）、元数据路径与字段、解析树、警告。

**一致性检查**

- HTTP 成功、返回 thinking 块、签名存在、Base64 解码、protobuf 解析、元数据识别。
- 块类型一致、模型一致（支持日期后缀别名；同家族不同版本记为警告）、签名时间与请求时间相差是否合理。
- 同一上游同一模型下，不同提示词返回完全相同的签名记为可疑（缓存回放/固定响应）。
- 结论：`通过` / `可疑` / `证据不足` / `执行错误`；`redacted_thinking` 与未返回 thinking 只记为证据不足，不判假。
- 主列表按请求展示 `oneapi-request-id`（缺失时回退常见 request-id 响应头）、解析内容与判定；支持展开查看完整检查项、protobuf 树和签名前缀。

**边界**

- signature 是 base64 编码的 protobuf，不是加密数据；本模块做结构解包，不是解密。
- 无法验证密码学签名：客户端拿不到 Anthropic 的验签公钥；`通过` 只表示结构与元数据未发现矛盾。
- 部分签名版本按设计只含 block type，缺少 model / UUID / 时间戳属于正常情况。
- 请求 JSON / 响应 JSON 仍按项目通用明细保存；导出 CSV 会改为签名专用列。
- **离线解析**：页面「解析已有签名」可粘贴或导入按行分隔的签名，复用同一 protobuf 解析器；结果不写入测试历史，等价脚本的 `--parse` / `--parse-file`。离线输入只有签名本身，按 thinking 处理；`redacted_thinking` 的 data 不是 protobuf 签名，会按解析失败处理。

### 5.8 缓存命中（Prompt Caching）

**目标**：测量 OpenAI / Gemini 接口的 Prompt Caching 命中率，并对比不同上游 / 模型 / Region 的缓存行为。

**测试方式**

- 所有实测请求共用一段确定性的长 system 前缀（默认 80 条规则，约 1800+ tokens）；可选先发送 1 次预热请求并等待，再并发或串行发送 N 次实测请求。
- 接口可选 OpenAI Chat Completions（默认）或 Responses；Responses 直接请求 `/v1/responses`，使用 `input` + `input_tokens_details.cached_tokens`。
- Gemini 协议目标请求 `/v1beta/models/{model}:generateContent`，system 前缀放入 `systemInstruction`，使用 `usageMetadata.cachedContentTokenCount`；Gemini 采用隐式缓存，需模型支持且前缀达到该模型的最小缓存 Token（可按模型调大前缀重复次数）。
- 可选发送 `prompt_cache_key`（仅对 OpenAI 目标生效）；兼容 Chat Completions 的 `cached_tokens` / `prompt_cache_hit_tokens`，Responses 的 `input_tokens_details.cached_tokens`，以及 Gemini 的 `usageMetadata.cachedContentTokenCount`。
- 命中判定：上游 usage 中缓存 Token 数 `> 0`。失败请求不计入命中率与缓存占比分母；预热请求单独展示，不计入实测分母。
- 报告包含命中率、缓存 Token 占比、输入 / 缓存 Token、平均延迟、Region 分布、模型汇总与逐条请求。
- Region 从响应头动态提取：优先匹配 `region/location/zone/area/geo/colo` 等头名，再用内置的 AWS / GCP / Azure / 阿里云 / Cloudflare 值规则兜底；可在高级参数中覆盖正则。
- 支持 OpenAI Chat Completions / Responses 与 Gemini generateContent；Claude 的 `cache_control` 不在本模块口径内。
- **异常检测（可配置，默认开启）**：不预设任何固定比例。默认在共享前缀后追加不同长度的后缀（变长输入对照），使总输入 Token 随请求变化，然后对成功缓存请求统计缓存比例分布：
  - 当大量请求在多个不同输入长度下集中到同一比例桶（按配置精度取整），且集中度达到阈值时，标记疑似固定比例缓存拆分；
  - 也可识别约分后集中在小分母整数比（分母上限可配置）的情况，覆盖任意固定比例而非某一特定值；
  - 报告输出主比例、命中条数/占比、判定口径与规则，并按行为聚类为「疑似固定比例缓存 / 自然缓存命中 / 未命中缓存 / 空包 200 / 请求失败」分组；
  - 逐条统计推理 Token、空包 200 与零思考（仅 Gemini 且 prompt Token 达到配置阈值时判定）；最小样本数、分桶精度、集中度阈值、最小不同输入数、约分分母上限等全部可配置。
  - 采样数量不足时不会强行下结论，建议异常巡检场景将每模型请求数调到 20~30 并配合定时任务累积。

**边界**

- 命中率取决于上游实际缓存策略与相同前缀；本工具只测量，不强制缓存。
- 上游未返回 usage 或缓存字段时，结果会以缓存 Token 为 0 呈现，需结合上游日志确认。
- Gemini 隐式缓存由上游自动管理，不支持用 `prompt_cache_key` 或显式 `cachedContent` 指定缓存对象。
- 没有渠道/账号响应头时，行为分组只能区分匿名子线画像，不能对应到具体上游账号；生产流量级的按渠道聚合需要另做日志导入。
- Region 是网关响应头特征，不是模型能力；部分网关会剥离或改写。

---

## 6. API 摘要

所有接口位于 `/api`；设置 `AUTH_PASSWORD` 后除健康检查与登录外均需 Cookie。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/health` | 健康检查 |
| GET | `/api/auth/status` | 登录状态 |
| POST | `/api/auth/login` / `logout` | 登录/退出 |
| GET/POST/PUT/DELETE | `/api/targets...` | 上游管理、测试连接、获取模型 |
| GET/POST/PUT/DELETE | `/api/prompts...` | 提示词库、按口径维护 Token 基准 |
| POST | `/api/prompts/{id}/token-reference` | 把实测输入 Token 写为指定口径的基准 |
| GET/PUT | `/api/token-families` | Token 口径树 |
| GET/POST/PUT/DELETE | `/api/attacks...` | 攻击用例、导入导出、恢复内置 |
| GET/POST/PUT/DELETE | `/api/prices...` | 模型定价 |
| GET | `/api/tokenizers/status` | 分词器状态 |
| POST | `/api/tokenizers/count` | Token 计数预览 |
| POST | `/api/tokenizers/ensure` | 下载/校验 Gemini 分词器 |
| POST | `/api/tokenizers/reset` | 清除本地分词器文件与缓存错误；`{download:true}` 时重新下载 |
| POST | `/api/runs` | 创建测试 `{kind, config}` |
| GET | `/api/runs...` | 列表、详情、停止、删除 |
| POST | `/api/runs/{id}/retest` | 按原配置重测勾选模型 `{selections:[{targetId,model}]}`；仅真实性 / 生图检测 |
| GET | `/api/runs/{id}/events` | SSE：`snapshot` / `update` / `done` |
| GET | `/api/runs/{id}/items` | 结果分页 |
| GET | `/api/runs/{id}/snapshots` | 请求快照列表 |
| GET | `/api/snapshots/{id}` | 快照详情（wire + canonical） |
| POST | `/api/diffs` | `{leftId, rightId, mode}` 结构化 Diff |
| GET | `/api/diffs/export` | Diff 报告 JSON/HTML |
| GET | `/api/runs/{id}/export` | 测试报告 JSON/HTML/CSV |
| GET/POST | `/api/authenticity/config` | 模型真实性的 MCP / 证明页配置（headers 加密存储，读取时打码） |
| POST | `/api/claude-signature/parse` | 离线解析 thinking 签名（等价 `--parse` / `--parse-file`），不写入测试历史 |
| GET/POST | `/api/image-detection/config` | 生图检测的在线验签 Base URL / OpenAI API Key（加密存储，读取时打码） |
| GET | `/api/image-detection/images/{runId}/{file}` | 生图检测图片；免登录、允许跨域，供 Adobe Inspect 等在线校验站点抓取 |

测试类型 `kind`：`stress`、`cache_hit`、`token_audit`、`request_diff`、`injection`、`authenticity`、`image_detection`、`claude_signature`。

---

## 7. 扩展性：新增测试类型

后端通过 `engine.Module` 注册测试类型：

```go
type Module interface {
    Kind() model.RunKind
    Title() string
    Validate(raw json.RawMessage) (any, error)
    Run(ctx context.Context, sess *engine.Session, cfg any) error
    Summary(sess *engine.Session) model.RunSummary
}
```

新增测试类型的最小步骤：

1. 在 `backend/internal/modules/<kind>/` 实现 `Module`，复用 `engine.Session.Exec`（自动获得超时、重试、限速、Token 统计、成本、落库、SSE）。
2. 在 `cmd/server/main.go` 调用 `manager.Register(...)`。
3. 前端新增表单页面与结果视图；如需新字段，扩展 `RunSummary.data`（模块自定义 JSON）即可，无需改引擎。
4. 如果测试涉及新协议（如图片生成），在 `internal/protocol` 增加请求构建/响应解析；`ChatRequest.ExtraBody` 可直接注入未建模的协议字段。

例如后续生图测试：

- 请求：`POST /v1/images/generations`，参数 `model/prompt/n/size/quality/response_format`。
- 可复用调度器、并发、延迟/TTFT 指标、成本、SSE、导出。
- 新增 `image` 分类的请求快照与差异字段（如 `size`、`quality`、`n`）。

---

## 8. 验证与测试

```bash
cd backend
go test ./...
go vet ./...

cd ../frontend
npx tsc --noEmit
npm run build
```

已覆盖的测试：

- Base URL 规范化
- OpenAI / Claude / Gemini 富请求构建（tools、历史、Function Response、多模态、safety、cached、generationConfig）
- SSE 流式解析与 usage 合并
- API 错误体解析（JSON / HTML）
- JSONPath Diff 与分类
- 分区指纹与隐藏指令规则
- tiktoken / 启发式 / Gemini 规格选择
- 注入规则判定与裁判 JSON 解析
- 模型真实性：OpenAI / Claude / Gemini 官方接口指纹、响应来源、身份与一致性、思维签名真实性、可选工具/智力/流式响应测试、MCP/证明页配置加密、鉴权失败不误判
- signature 签名核验：protobuf 解包、URL-safe base64、截断载荷、元数据一致性、thinking 参数回退、鉴权失败停止、重复签名识别、离线解析接口
- 缓存命中：Region 提取、预热与实测分母、命中率 / 缓存占比汇总、`prompt_cache_key` 透传

端到端已验证：

- 固定压测、持续压测与 SSE 实时更新、停止
- Token 审计矩阵与异常检测
- 请求差异审计：快照、wire/canonical Diff、隐藏指令、HTML/JSON 导出
- 注入测试：规则模式、混合模式、LLM 裁判
- 可选密码登录
- Mock 上游下的全部页面

---

## 9. 设计取舍（相较旧系统的优化）

- 去掉 localStorage 存密钥与纯前端配置，统一服务端存储与加密。
- 去掉任意 URL 代理接口，避免 SSRF。
- SSE 由“每次全量、无限增长”改为“有界快照 + 序列下采样 + 最近 N 条”。
- 实际并发采样，不再把配置并发当实际并发。
- 延迟分位只统计成功请求；补充 TPOT。
- 持久化 SQLite；结果分页查询，不再把前 20k 条塞进一次性 JSON。
- usage 缺失时区分 `estimated` / `mixed` / `no_usage`，避免把估算当计费。
- 请求差异审计复用 Token 审计的统计与报告结构，不重复实现 Token 统计。
- Claude 本地分词器暂不集成（需要注册与授权成本），以 usage 为主、启发式为辅。
- 修复旧系统的成功徽标硬编码 200、网络错误显示 HTTP 0、耗时统计软截止、限流/重试缺失等问题。

---

## 10. 已知限制

- 请求快照反映的是本工具发出的请求；服务端改写需结合网关日志。
- 本地分词器对 tools、多模态、System Prompt 模板的估算存在误差，审计结论以 usage + 偏差方向为主。
- New API 的 `RetryTimes > 0` 会让一次客户端请求命中多次上游，压测延迟/Token 可能不对应单次调用，建议压测时将网关重试设为 0。
- base64 大字段在 Diff 中以摘要展示，原始值仍保存在快照中。
- 超大规模压测受 SQLite 写入与本机资源限制；结果落库采用批量与缓冲，极端 QPS 下可能丢弃部分明细（会记录 `persistDropped` 计数）。
