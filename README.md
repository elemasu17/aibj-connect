<img src="assets/brand/icon-512.png" alt="AI比价" width="64" height="64">

# AIBJ Connect · AI 上手助手

[English](README.en.md)

这个助手由 AI比价开发，帮你在 Mac 或 Windows 上装好官方 ChatGPT 桌面版或 Claude 桌面版，并让里面的 Codex 或 Claude 使用你的 AI比价账户。已经装好桌面版的电脑可以直接接入。

接好后，打开 Codex，选一个文件夹，就可以说「把这些笔记整理成一份待办清单」，不用逐份上传文件。你发给 Codex 的消息和它用到的项目内容会经过 AI比价中转，使用费用从你的 AI比价账户余额中扣除。

## 开始使用

**Windows 版需要** 64 位 Windows 10（内部版本 19041 或更高）或 Windows 11，支持 x64 和 ARM64。按 `Win + R`，输入 `winver` 查看版本。Windows 7 无法运行助手和官方桌面版，请升级系统或换用符合要求的电脑。

1. **下载并打开助手。** 在[助手下载页](https://aibj.me/codex#download)选择自己的系统。Mac 解压后打开 `AIBJ Connect.app`。Windows 先解压整个文件夹，再打开 `AIBJ Connect.exe`。
2. **点「安装并配置」。** 先保存正在进行的 Codex 工作。如果电脑上还没有官方桌面版，按提示安装。助手会先备份你原来的 Codex 设置。
3. **用 AI比价账号接入。** 在浏览器里登录或注册，确认授权后回到助手。已经有 AI比价 API 密钥的用户，也可以在助手里选择用密钥接入。
4. **重启 ChatGPT 使配置生效。** 配置完成后，助手会询问是否现在重启。请先保存工作，确认后助手会关闭并重新打开 ChatGPT，必要时会强制退出。若选择稍后重启，请自行完全退出 ChatGPT 再打开。
5. **开始第一段对话。** 重启后，在 Codex 里选一个文件夹，新建对话，告诉它你想做什么。

**下载中断后可以续传。** Mac 和 Windows 助手会在本机缓存未下载完的 ChatGPT 安装包。断网时，助手会尝试自动续传两次。如果仍未完成，或你主动取消了下载，重新点「安装并配置」或再次运行安装脚本即可。安装包已更新、缓存已清除或服务器不支持续传时，助手会从头下载。

**再次安装时优先使用本地安装包。** 助手会向 OpenAI 查询当前版本，并校验之前保留的安装包。版本和文件校验都通过就跳过下载。Windows 助手默认保留安装包，需要删除可在安装期间勾选「安装后清理安装包」。Mac 和安装脚本仍会在安装后询问是否清理。关闭提示、等待 20 秒、使用自动确认参数或非交互安装都会保留。手动放入 `media` 的离线文件不受影响。

**Windows 版 ChatGPT 可以直接从 OpenAI 下载，无需打开 Microsoft Store。** 如果还没安装，点「安装并配置」，助手会自动选择安装包并显示下载进度。校验通过后，在 Windows 弹出的窗口点「安装」。如果 ChatGPT 自动打开登录页，无需登录。助手会关闭本次安装后自动启动的 ChatGPT，并自动打开配置终端。即使未勾选安装后启动，几秒内也会进入配置。已装好 ChatGPT 的电脑会直接进入配置，助手不会在这一步关闭正在使用的客户端。

如果下载失败，可以手动选择 [x64（Intel 或 AMD）](https://persistent.oaistatic.com/codex-app-prod/ChatGPT-x64.msix) 或 [ARM64（如骁龙）](https://persistent.oaistatic.com/codex-app-prod/ChatGPT-arm64.msix)。双击下载好的 `.msix` 文件，安装后回到助手再点「安装并配置」。

首次打开遇到系统提示？查看对应的图文指引：[Mac 首次打开帮助](https://aibj.me/codex#mac-help) · [Windows 下载与打开帮助](https://aibj.me/codex#windows-help)。

查看余额或兑换充值码，请点[「账户与额度」](https://z.aibj.me/redeem)。

## 安装并配置 Claude 桌面版

助手窗口的「Claude 桌面版」一栏可以在 Mac 或 Windows 上装好 Anthropic 官方的 Claude 桌面应用，并让它使用你的 AI比价账户。装好后像普通软件一样打开使用，不需要命令行，也不需要登录 Anthropic 账号。

1. **点「安装并配置」。** 首次安装标准版时，可以选择下载来源。
   - **AIBJ 镜像**（默认）：AI比价同步的官方安装包，国内可访问。
   - **Claude 官网**：直接从 Anthropic 下载，需能访问 claude.ai，一般要自备梯子。

   两种来源都会核对 Anthropic 的程序签名后再安装。Windows 会弹出安装窗口，点「安装」即可，助手检测到装好后自动继续。下载中断后再点一次会续传。
2. **用 AI比价账号接入。** 登录、注册或导入已有 API Key，与 Codex 相同。Claude 使用「正价Kiro-Claude」分组的密钥。
3. **重启 Claude。** 助手询问是否现在重启。重启后在登录界面选择使用 AIBJ 配置，不要登录 Anthropic 账号。

**下载不了对话组件时**，助手会询问是否改装离线版（约 2.5 GB）。同意后助手会安装并重启 Claude，请先保存工作。已装用户也可再点一次「安装并配置」。

- Windows 11 遇到同版本的标准版时，助手会先下载并验证标准回退包（约 320 MB），备份本机资料，再卸载并重装。失败时会尝试恢复标准版和资料。Windows 10 只升级到更高版本。
- 在 Mac 上替换「应用程序」中的 Claude 时，如果需要管理员权限，系统会弹出授权窗口。取消授权会保留原应用。

已安装离线版，后续更新请通过 AIBJ 助手执行。助手不会更改 Claude 的自动更新设置。离线包内置运行组件，使用 AI比价对话仍需联网。

助手会在 Claude 桌面版中新增一份名为「AIBJ」的第三方配置并选用它，侧栏显示 AIBJ，并启用 Developer 菜单。已有的其他配置保持不变。密钥存在系统凭据库，Claude 通过助手读取，不写进配置文件。「恢复配置」会移除这份配置，切回原来的配置，并移除本机关联。已安装的 Claude 桌面版不会被删除。

命令行方式：`./install-macos.command claude-desktop-connect`，Windows 为 `.\install-windows.cmd -Action claude-desktop-connect`。可加 `-source official`（Windows 为 `-DownloadSource official`）指定从官网下载。主动更新离线版时使用 `-source offline`（Windows 为 `-DownloadSource offline`）。也可使用 `claude-desktop-detect`、`claude-desktop-test`、`claude-desktop-undo`。

## 核对接入状态与修复

在解压目录运行 `./install-macos.command detect` 或 Windows 的 `.\install-windows.cmd -Action detect`。这个检查只读本机文件和助手关联，不运行配置里的命令，也不发模型请求。若设置了 `CODEX_HOME`，请确认桌面端使用同一目录。

| 结果 | 含义与操作 |
| --- | --- |
| `ready` | 可以开始配置。 |
| `manual` | 内置或第三方提供方已指向 AIBJ，原认证保留。要继续手工管理，退出即可。 |
| `configured` | 用户配置选中了 `aibj-connect`，助手文件、命令认证、账户参数和本机关联通过检查。尚未确认桌面端采用该配置或密钥在线有效。 |
| `repair` | 助手缺失、版本不符、参数异常或授权未完成。按提示确认修复。 |
| `conflict` | 检查提示中的 profile、同名提供方、凭据库或外部修改。请先备份并人工核对，重新配置也不会强行覆盖。 |

**切换或修复**　在 Windows 或 Mac 点「安装并配置」，仅在确定要切换提供方或更新助手时输入 `y`。也可在解压目录运行 `.\install-windows.cmd -Reconfigure` 或 `./install-macos.command -reconfigure`。单独使用 `-Yes` 或 `--yes` 不会接管同址配置。助手保留原登录凭据。选择「恢复配置」并确认可恢复首次接入前的配置并移除本机助手关联。文件被修改过时，先另存改动并核对原备份。

**核对桌面端**　保存工作，完全退出 ChatGPT（Windows 检查托盘，Mac 用 ⌘Q）再打开。进入 **Codex**，选择项目文件夹并新建对话，确认能看到项目或工作目录。核对界面显示的提供方（预期为 AIBJ 或 `aibj-connect`）和模型。若界面没有显示提供方，请标记为「未知」。项目配置、profile 或启动环境可能影响实际选择。

**核对用量**　用已有对话的发送时间和时区，在同一账户的[用量记录](https://z.aibj.me)核对分组、模型和请求时间。无需为排查额外发送消息。「测试连接」仅检查助手直连网关，确认发送后可能计费，不能证明桌面端使用了该网关。向客服只提供版本、检测状态、提供方类别、模型、时间和脱敏报错。请勿发送密钥、令牌、完整配置、路径或对话内容。

## 改用命令安装

先保存正在进行的 Codex 工作，然后在[助手下载页](https://aibj.me/codex#download)选择系统，打开命令安装选项。命令会下载并校验助手压缩包。每个版本的文件校验值见 [GitHub 发布记录](https://github.com/elemasu17/aibj-connect/releases)中的 `SHA256SUMS`。

使用 `--yes`（Windows 为 `-Yes`）或非交互式运行时，助手不会自动重启 ChatGPT。配置完成后，请手动完全退出并重新打开客户端。

如果 Windows 提示「禁止运行脚本」，请保留当前设置，解压完整的助手 ZIP 后双击 `AIBJ Connect.exe`，这个入口无需运行 PowerShell 脚本。[Windows 安装帮助](https://aibj.me/codex#windows-help)

如果双击 MSIX 无法安装，或目标电脑无法下载，可在另一台电脑下载对应的安装包和 [OpenAI 离线许可证](https://persistent.oaistatic.com/codex-app-prod/ChatGPT-License.xml)。保留原文件名，把两个文件放进解压后的助手 `media` 文件夹，再运行 `install-windows.cmd`。离线安装需要管理员确认，可能需要注销后重新登录。详见 [OpenAI Windows 部署指南](https://learn.chatgpt.com/docs/enterprise/windows-deployment#install-from-an-offline-package)。

[开源许可](LICENSE) · [安全反馈](SECURITY.md)
