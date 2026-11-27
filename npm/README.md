# @byteplus/cli

BytePlus CLI (`bp`) is the official command-line interface for BytePlus, for developers, automation scripts and AI agents: generic OpenAPI calls, credential and profile management, and multi-region service operations.

BytePlus CLI（`bp`）是 BytePlus 官方命令行工具，面向开发者、自动化脚本与 AI Agent，提供通用 OpenAPI 调用、凭证与 profile 管理等能力。

- Source code and full documentation: <https://github.com/byteplus-sdk/byteplus-cli>
- Docs: [Getting Started](https://github.com/byteplus-sdk/byteplus-cli/blob/main/docs/1-GettingStarted.md)

## Install / 安装

```shell
npm install -g @byteplus/cli
bp version
```

This package provides the `bp` command. During installation it downloads the prebuilt `bp` binary for your platform and verifies it against the published SHA256 checksums. Set `BYTEPLUS_CLI_DOWNLOAD_BASE_URL` when you need to use a custom mirror.

本包提供 `bp` 命令。安装时会下载当前平台的预编译 `bp` 并按发布的 SHA256 校验；如需使用自定义镜像，可设置 `BYTEPLUS_CLI_DOWNLOAD_BASE_URL`。

Prebuilt release archives and source builds are documented in the [repository README](https://github.com/byteplus-sdk/byteplus-cli#readme).

## Quick start / 快速上手

```shell
bp configure set --profile default --region ap-southeast-1 --access-key AK --secret-key SK
bp sts GetCallerIdentity
```

Or use environment variables / 也可以使用环境变量：

```shell
export BYTEPLUS_ACCESS_KEY=AK
export BYTEPLUS_SECRET_KEY=SK
export BYTEPLUS_REGION=ap-southeast-1
bp sts GetCallerIdentity
```

Upgrade / 升级：`bp upgrade`

## Documentation / 文档

| Topic | Link |
| --- | --- |
| Getting started | [1-GettingStarted](https://github.com/byteplus-sdk/byteplus-cli/blob/main/docs/1-GettingStarted.md) |
| Authentication | [2-Authentication](https://github.com/byteplus-sdk/byteplus-cli/blob/main/docs/2-Authentication.md) |
| Configuration | [3-Configuration](https://github.com/byteplus-sdk/byteplus-cli/blob/main/docs/3-Configuration.md) |
| Usage | [4-Usage](https://github.com/byteplus-sdk/byteplus-cli/blob/main/docs/4-Usage.md) |
| Advanced | [5-Advanced](https://github.com/byteplus-sdk/byteplus-cli/blob/main/docs/5-Advanced.md) |
