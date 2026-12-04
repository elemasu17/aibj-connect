<img src="assets/brand/icon-512.png" alt="AI比价" width="64" height="64">

# AIBJ Codex Connect · ChatGPT 上手助手

[English](README.en.md)

这个助手由 AI比价开发，帮你在 Mac 或 Windows 上装好官方 ChatGPT 桌面版，并让里面的 Codex 使用你的 AI比价账户。已经装好桌面版的电脑可以直接接入。

接好后，打开 Codex，选一个文件夹，就可以说「把这些笔记整理成一份待办清单」，不用逐份上传文件。你发给 Codex 的消息和它用到的项目内容会经过 AI比价中转，使用费用从你的 AI比价账户余额中扣除。

## 开始使用

1. **下载并打开助手。** 在[助手下载页](https://aibj.cc/codex#download)选择自己的系统。Mac 解压后打开 `AIBJ Codex Connect.app`。Windows 先解压整个文件夹，再打开 `AIBJ Codex Connect.exe`。
2. **点「安装并配置」。** 先保存正在进行的 Codex 工作。如果电脑上还没有官方桌面版，按提示安装。助手会先备份你原来的 Codex 设置。
3. **用 AI比价账号接入。** 在浏览器里登录或注册，确认授权后回到助手。已经有 AI比价 API 密钥的用户，也可以在助手里选择用密钥接入。
4. **开始第一段对话。** 配置完成后，重新打开桌面版，在 Codex 里选一个文件夹，新建对话，告诉它你想做什么。

首次打开遇到系统提示？查看对应的图文指引：[Mac 首次打开帮助](https://aibj.cc/codex#mac-help) · [Windows 下载与打开帮助](https://aibj.cc/codex#windows-help)。

要确认 Codex 能否正常回复，可以点助手里的「测试连接」。确认后会发送一条简短消息，可能消耗少量余额。查看余额或兑换充值码，请点「账户与额度」。

## 改用脚本安装

先保存正在进行的 Codex 工作，再把对应系统的整段命令复制到终端里运行。命令会下载并核对 v0.1.5 安装脚本。脚本启动后，按提示登录或注册并完成接入。

### Mac · 终端

```bash
curl --fail --location --proto '=https' --proto-redir '=https' \
  --output install-macos.sh \
  https://github.com/elemasu17/aibj-codex-connect/releases/download/v0.1.5/install-macos.sh &&
  printf '%s  install-macos.sh\n' '4576ea32e2daf7c173da988a72e67c244ffa51b12ae5266d007aae9c1c987908' |
  shasum -a 256 -c - &&
  /bin/bash ./install-macos.sh
```

### Windows · PowerShell

```powershell
& {
  $ErrorActionPreference = 'Stop'
  $url = 'https://github.com/elemasu17/aibj-codex-connect/releases/download/v0.1.5/install-windows.ps1'
  $sha256 = '33f15d33e41d1b9b4d1d5a5608a25281bfe8c6b20cc71612ded38f6f2cc49802'
  Invoke-WebRequest -UseBasicParsing -Uri $url -OutFile '.\install-windows.ps1'
  if ((Get-FileHash -Algorithm SHA256 -LiteralPath '.\install-windows.ps1').Hash -ne $sha256) {
    throw 'The downloaded script does not match the published release.'
  }
  & '.\install-windows.ps1'
}
```

如果 Windows 提示「禁止运行脚本」，请保留当前设置，按页面上的手动步骤接入。[Windows 安装帮助](https://aibj.cc/codex#windows-help)

[开源许可](LICENSE) · [安全反馈](SECURITY.md)
