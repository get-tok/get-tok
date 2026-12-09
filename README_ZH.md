<div align="center">
  <img src="assets/logo.svg" width="80" height="80" alt="GetTok" />
  <h1>GetTok</h1>
  <p>开源统一 AI API 网关</p>
  <p>
    <a href="https://github.com/get-tok/get-tok/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/get-tok/get-tok/ci.yml?branch=main&amp;style=flat-square&amp;label=CI" alt="CI" /></a>
    <a href="LICENSE"><img src="https://img.shields.io/badge/license-LGPL--3.0--or--later-3F3F46?style=flat-square" alt="License: LGPL-3.0-or-later" /></a>
  </p>
  <p><strong>简体中文</strong> · <a href="README.md">English</a></p>
</div>

## 简介

GetTok 是一个开源统一 AI API 网关。它将 Anthropic、OpenAI、Gemini 等模型服务接入同一个入口，使用一个 API Key 即可调用不同厂商的模型。

GetTok 基于 [TokenRouter](https://github.com/TokenFlux/TokenRouter) 维护独立的产品品牌和集成。GetTok 并非 TokenFlux 官方服务，亦不代表 TokenFlux 的授权或背书。请参阅原项目的[品牌声明](BRANDING.md)及许可证。

## 核心能力

| 方向    | 可以做什么                                                                                                           |
|-------|-----------------------------------------------------------------------------------------------------------------|
| 模型接入  | 兼容 Anthropic Messages、OpenAI Responses、Chat Completions 和 Gemini 协议，分组允许的协议之间可以互相转换                             |
| 上游平台  | 接入 Anthropic、OpenAI、Gemini、Antigravity、Grok、Qoder、Kimi、智谱和 DeepSeek，支持 OAuth 账号、API Key、AWS Bedrock 和 Vertex AI |
| 调度与重试 | 按模型、协议能力、限流状态和粘性会话选择上游，上游出错时自动换下一个                                                                              |
| 访问控制  | 管理用户、团队、分组和 API Key 的额度、并发与 RPM。登录支持邮箱密码、Passkey、两步验证，以及 GitHub、Google、LinuxDo、OIDC、微信和钉钉                       |
| 计费与支付 | 按用量计费，支持余额、订阅套餐、额度包、兑换码和邀请返利。内置易支付、支付宝、微信支付、Stripe、Airwallex、Infini 和 EPUSDT（EPay 协议）                                                  |
| 内容审核  | 按关键词和哈希规则拦截请求，可以自动封禁违规用户                                                                                        |
| 管理后台  | 查看用量日志和统计、配置监控告警和邮件报表、在线升级和回滚，网页创作台可以生成和编辑图片。界面支持简体中文和英语                                                        |
| 插件扩展  | 添加用户页面、管理页面、HTTP 接口和定时任务，在后台安装、配置、更新和回滚插件 |

### 协议与接口

| 接口类型                    | 常用入口                                                                                              |
|-------------------------|---------------------------------------------------------------------------------------------------|
| Anthropic Messages      | `POST /v1/messages`                                                                               |
| OpenAI Responses / Chat | `POST /v1/responses`、`POST /v1/chat/completions`                                                  |
| Gemini                  | `POST /v1beta/models/{model}:generateContent`、`POST /v1beta/models/{model}:streamGenerateContent` |
| WebSocket               | `GET /v1/responses`、`GET /v1/realtime`                                                            |
| 向量                      | `POST /v1/embeddings`                                                                             |
| 图片                      | `/v1/images/generations`、`/v1/images/edits`、`/v1/images/batches`                                  |
| 视频                      | `/v1/videos/generations`、`/v1/videos/edits`、`/v1/videos/extensions`                               |
| 语音                      | `/v1/tts`、`/v1/stt`、`/v1/custom-voices`                                                           |
| 搜索                      | `/v1/web_search`、`/v1/x_search`、`/v1/alpha/search`                                                |
| 模型与用量                   | `GET /v1/models`、`GET /v1/usage`                                                                  |

详细见[上游提供商能力矩阵](docs/interfaces/upstream_provider_matrix.md)。

## 插件系统

插件可以为 GetTok 添加自定义功能，无需修改主程序代码。例如，[每日签到插件](https://github.com/TokenFlux/tr-plugin-checkin)提供用户签到页、余额奖励和管理员历史记录页。

- 在后台的**插件管理**（`/admin/plugins`）中，从内置目录或自定义来源安装，也可以上传 `.tar.gz` 安装包。安装前需审阅并确认插件申请的权限。
- 配置插件参数和操作额度，查看日志与资源用量，启用、禁用或重启插件。更新后可以回滚到上一版本；更新时新版本启动失败，会尝试恢复旧版本。
- 开发用户页面、管理页面、HTTP 接口和定时任务。获得对应宿主权限后，插件可以查询用量、调整余额、签发兑换码、发放订阅或发送邮件，每个插件有独立的 KV 存储命名空间。

Go 和 Web SDK 使用 MIT 许可证，支持后端进程和 Vue 页面开发。可以从[上游 SDK 模板](https://github.com/TokenFlux/tokenrouter-plugin-template)和[插件开发手册](docs/guides/plugins/index.md)开始。

插件按管理员信任的代码运行，不提供操作系统或浏览器沙箱。目前不支持自定义模型提供商。安装、恢复和备份方法见[插件运维](docs/operations/plugin_operations.md)。

## 快速开始

从 GetTok 源码构建本地开发环境（需要 Docker Compose）：

```bash
git clone https://github.com/get-tok/get-tok.git
cd get-tok/deploy
cp .env.example .env
chmod 600 .env
# 在 .env 中设置独立的数据库密码和管理员邮箱。
docker compose -f docker-compose.dev.yml up --build -d
```

打开 `http://localhost:8080`。如未设置 `ADMIN_PASSWORD`，可在启动日志中查看生成的密码：

```bash
docker compose -f docker-compose.dev.yml logs tokenrouter | grep "admin password"
```

`tokenrouter` 是保留的内部服务标识。上游发布版安装脚本和容器镜像仍指向 TokenRouter，不用于安装 GetTok。

## 本地开发

后端使用 Go，前端用 Vue 3。在仓库根目录（已配置 deploy/.env）运行：

```bash
docker compose --env-file deploy/.env -f deploy/docker-compose.dev.yml up --build
```

环境要求、分别启动前后端的方法和测试命令，见[开发、验证与上游同步](docs/operations/development_workflow.md)。

## 文档

- [GetTok 扩展和品牌维护](gettok/EXTENSIONS.md)。

- [使用与运维指南](docs/guides/index.md)：部署、支付配置和外部系统集成。
- [工程文档](docs/index.md)：架构、业务规则、接口和运维约束，修改代码前从这里查。
- [升级说明](docs/operations/upgrade_notes.md)：各版本需要注意的变化。

## 许可证

本项目依据 [GNU Lesser General Public License v3.0 或更高版本](LICENSE) 发布。

`plugin-sdk/` 目录使用 [MIT 许可证](plugin-sdk/LICENSE)。

首页的 Vue Bits Light Tunnel 效果采用独立的 [MIT + Commons Clause 许可证](frontend/public/licenses/LICENSE.vue-bits-light-tunnel.txt)，不适用本项目的 LGPL。该组件仅作为 GetTok 应用的一部分提供，不单独分发。

Copyright (c) 2026 Wesley Liddick & TokenFlux
