<div align="center">
  <img src="assets/logo.svg" width="80" height="80" alt="GetTok" />
  <h1>GetTok</h1>
  <p>Open-source unified AI API gateway</p>
  <p>
    <a href="https://github.com/get-tok/get-tok/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/get-tok/get-tok/ci.yml?branch=main&amp;style=flat-square&amp;label=CI" alt="CI" /></a>
    <a href="LICENSE"><img src="https://img.shields.io/badge/license-LGPL--3.0--or--later-3F3F46?style=flat-square" alt="License: LGPL-3.0-or-later" /></a>
  </p>
  <p><strong>English</strong> · <a href="README_ZH.md">简体中文</a></p>
</div>

## Overview

GetTok is an open-source unified AI API gateway. It connects models from Anthropic, OpenAI, Gemini, and other vendors to one endpoint with a single API key.

GetTok is an independently branded product fork of [TokenRouter](https://github.com/TokenFlux/TokenRouter). It is not the official TokenFlux service and does not imply TokenFlux authorization or endorsement. See the upstream [branding notice](BRANDING_EN.md) and licenses.

## Capabilities

| Area | What you can do |
| --- | --- |
| Model access | Accept Anthropic Messages, OpenAI Responses, Chat Completions, and Gemini requests, and convert between the protocols a group allows |
| Upstream platforms | Connect Anthropic, OpenAI, Gemini, Antigravity, Grok, Qoder, Kimi, Zhipu, and DeepSeek through OAuth accounts, API keys, AWS Bedrock, or Vertex AI |
| Routing and retries | Pick an upstream by model, protocol support, rate limit state, and sticky sessions, and move to the next one when an upstream fails |
| Access control | Manage users, teams, groups, and API key quotas, concurrency, and RPM limits. Sign in with email and password, passkeys, two-factor authentication, GitHub, Google, LinuxDo, OIDC, WeChat, or DingTalk |
| Billing and payments | Charge by usage, with balance, subscription plans, quota packs, redeem codes, and referral rebates. Built-in payments support EasyPay, Alipay, WeChat Pay, Stripe, Airwallex, Infini, and EPUSDT (EPay protocol) |
| Content moderation | Block requests with keyword and hash rules, and ban offending users automatically |
| Admin dashboard | Browse usage logs and statistics, set up alerts and email reports, and upgrade or roll back online. The creative studio generates and edits images in the browser. The UI is available in Simplified Chinese and English |
| Plugins | Add user and admin pages, HTTP APIs, and scheduled tasks. Install, configure, update, and roll back plugins from the admin dashboard |

### Protocols and Endpoints

| Type | Common endpoints |
| --- | --- |
| Anthropic Messages | `POST /v1/messages` |
| OpenAI Responses / Chat | `POST /v1/responses`, `POST /v1/chat/completions` |
| Gemini | `POST /v1beta/models/{model}:generateContent`, `POST /v1beta/models/{model}:streamGenerateContent` |
| WebSocket | `GET /v1/responses`, `GET /v1/realtime` |
| Embeddings | `POST /v1/embeddings` |
| Images | `/v1/images/generations`, `/v1/images/edits`, `/v1/images/batches` |
| Video | `/v1/videos/generations`, `/v1/videos/edits`, `/v1/videos/extensions` |
| Voice | `/v1/tts`, `/v1/stt`, `/v1/custom-voices` |
| Search | `/v1/web_search`, `/v1/x_search`, `/v1/alpha/search` |
| Models and usage | `GET /v1/models`, `GET /v1/usage` |

The [upstream provider capability matrix (Chinese)](docs/interfaces/upstream_provider_matrix.md) lists which upstream platforms serve each endpoint.

## Plugins

Plugins extend GetTok with custom features without modifying the core application. The [daily check-in plugin](https://github.com/TokenFlux/tr-plugin-checkin), for example, adds a user check-in page, balance rewards, and an admin history page.

- Install from the built-in catalog or a custom source, or upload a `.tar.gz` package in **Plugin Management** (`/admin/plugins`). Review requested permissions before installation.
- Configure settings and operation limits, inspect logs and resource usage, and enable, disable, or restart plugins. Updates support rollback to the previous version; failed startup during an update triggers an attempt to restore the old version.
- Build user and admin pages, HTTP APIs, and scheduled tasks. Granted host permissions allow plugins to query usage, adjust balances, issue redeem codes, grant subscriptions, or send email. Each plugin has its own KV storage namespace.

The MIT-licensed Go and Web SDKs support backend processes and Vue pages. Start with the [upstream SDK template](https://github.com/TokenFlux/tokenrouter-plugin-template) and [plugin development guide (Chinese)](docs/guides/plugins/index.md).

Plugins run as administrator-trusted code, without an OS or browser sandbox. Custom model providers are not currently supported. See [plugin operations (Chinese)](docs/operations/plugin_operations.md) for installation, recovery, and backup details.

## Quick Start

Build the GetTok source for local development with Docker Compose:

```bash
git clone https://github.com/get-tok/get-tok.git
cd get-tok/deploy
cp .env.example .env
chmod 600 .env
# Set a unique database password and administrator email in .env.
docker compose -f docker-compose.dev.yml up --build -d
```

Open `http://localhost:8080`. If `ADMIN_PASSWORD` is not set, the generated password is available in the startup logs:

```bash
docker compose -f docker-compose.dev.yml logs tokenrouter | grep "admin password"
```

`tokenrouter` is the retained internal service identifier. Upstream release installers and container images still point to TokenRouter; they do not install the GetTok fork.

## Development

The backend is written in Go and the frontend in Vue 3. From the repository root, with deploy/.env configured:

```bash
docker compose --env-file deploy/.env -f deploy/docker-compose.dev.yml up --build
```

[Development workflow (Chinese)](docs/operations/development_workflow.md) lists the required toolchain versions, how to run the backend and frontend separately, and the test commands.

## Documentation

- [GetTok product extensions and branding](gettok/EXTENSIONS.md).

- [Usage and operations guides (Chinese)](docs/guides/index.md): deployment, payment setup, and external integrations.
- [Engineering documentation (Chinese)](docs/index.md): architecture, business rules, interfaces, and operational constraints. Start here before changing code.
- [Upgrade notes (Chinese)](docs/operations/upgrade_notes.md): changes to watch for in each release.

## License

This project is distributed under the [GNU Lesser General Public License v3.0 or later](LICENSE).

The `plugin-sdk/` directory uses the [MIT License](plugin-sdk/LICENSE).

The vendored Vue Bits Light Tunnel hero effect is separately licensed under [MIT + Commons Clause](frontend/public/licenses/LICENSE.vue-bits-light-tunnel.txt), not the project's LGPL. It is included as part of the GetTok application; the component is not offered as a standalone library.

Copyright (c) 2026 Wesley Liddick & TokenFlux
