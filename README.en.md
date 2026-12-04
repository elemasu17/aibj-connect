<img src="assets/brand/icon-512.png" alt="AIBJ" width="64" height="64">

# AIBJ Codex Connect

[简体中文](README.md)

This helper from AIBJ connects Codex in the official ChatGPT desktop app to your AIBJ account on Mac or Windows. It uses the app you already have or helps you install it.

Once connected, open Codex, choose a folder and ask it to turn your notes into a to-do list. You can work with the files in that folder without uploading them one by one. Your messages and the project content Codex uses pass through AIBJ, and usage is charged to your AIBJ balance.

## Get started

1. **Download and open the helper.** Select your system on the [download page](https://aibj.cc/codex#download). On Mac, extract the ZIP and open `AIBJ Codex Connect.app`. On Windows, extract the entire archive and open `AIBJ Codex Connect.exe`.
2. **Start setup.** Save any work you have open in Codex, then select “安装并配置” (Install and configure). Follow the prompts to install the official desktop app if needed. The helper backs up your existing Codex settings before changing them.
3. **Connect your AIBJ account.** Sign in or register in your browser, approve the connection and return to the helper. You can also choose to use an existing AIBJ API key.
4. **Start a conversation.** Reopen the desktop app, choose a folder in Codex and start a new chat. Tell Codex what you’d like it to do with your files.

If your computer shows a warning when you first open the helper, follow the guide for your system. [Mac first-open guide](https://aibj.cc/codex#mac-help) · [Windows download and setup help](https://aibj.cc/codex#windows-help)

To check whether Codex can reply, select “测试连接” (Test connection). Once you confirm, the helper sends a short message that may use a small amount of credit. To check your balance or redeem a code, select “账户与额度” (Account and credits).

## Install from the command line

Save any work you have open in Codex, then copy and run the full block for your system. The commands download and verify the v0.1.5 installer script. Once it starts, follow the prompts to sign in or register and connect Codex.

### Mac · Terminal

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

If Windows says script execution is disabled, keep the current setting and follow the manual setup guide. [Windows setup help](https://aibj.cc/codex#windows-help)

[License](LICENSE) · [Report a security issue](SECURITY.md)
