# 接入检测回归记录

2026-12-25，基线 `v0.1.11`（`f4df163`），本地验证环境为 macOS 15.6.1 arm64、Go 1.26.2。全程使用临时配置、模拟凭据和本机服务。未访问生产中转或发送真实计费请求。

## 复现与判定

修改前运行 `go test -run 'TestSelectedRelay|TestPreflightBeforeSetup' -v .` 通过，原断言把内置 `openai_base_url` 和同址第三方提供方都认作已接入。该结果会让安装入口提前结束。此测试只覆盖安装助手读取用户配置的行为。

修复后，`detect` 的标准输出只包含一个状态，说明写入标准错误。仅 `configured` 允许直接复用助手。判定还要求配置与撤销记录匹配，选中助手提供方，命令认证参数对应当前目录，助手文件与运行中的版本一致，且本机关联已完成。不同版本的助手可能提示确认更新。检测不会运行用户配置中的任何命令。

- `manual` 和 `repair` 需要明确选择切换或修复。仅传 `-yes` 会停止。授权后的安装预检 `detect -reconfigure` 对允许重新配置的状态返回 `ready`，不会写入文件。
- `conflict` 会阻止安装流程。无法解析的文件或损坏的撤销记录会报错退出。用户改动、未确认归属的同名提供方和原登录凭据均保留。
- `test` 要求助手配置完整，且用户配置中的模型在可用清单里。读取清单和跳过测试均不证明请求成功。只有另行同意发送请求并收到有效的完成事件，才提示助手直连请求已验证。

## 实际执行结果

先在 macOS 终端设置 `AIBJ_TEST_CODEX_BINARY`，使完整测试包含桌面版随附引擎。使用的 ChatGPT 版本为 26.1218.51550。

```sh
export AIBJ_TEST_CODEX_BINARY=/Applications/ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex
go test -count=1 ./...
go test -race -count=1 ./...
go vet ./...
for arch in amd64 arm64; do
  GOOS=windows GOARCH="$arch" go test -c -o /dev/null .
  GOOS=windows GOARCH="$arch" go vet ./...
done
out="$(mktemp -d)"
AIBJ_RELEASE_TAG=--local bash build.sh "$out"
bash scripts/smoke-macos.sh "$out"
```

| 检查 | 结果 |
| --- | --- |
| Go 全量测试、竞态检测和静态检查 | 通过。覆盖首次写入、重复运行、同址手工配置、未选用的提供方和 profile、认证冲突、助手异常、用户编辑、确认修复与逐字节撤销。 |
| `TestBundledEngine` | 通过。沙箱只允许本机网络。保留不同的内置地址后，随附引擎仍对本机模拟网关使用命令认证并收到完整流式响应。 |
| 本地打包、macOS 安装脚本和冒烟测试 | 通过。篡改 ZIP 的反例按预期被拒绝。另用临时 HOME 和本地 ZIP 验证 `manual` 加 `-yes`、`conflict` 加 `-reconfigure -yes` 均停止，未安装助手或改写文件。 |
| Windows x64 和 ARM64 | 测试二进制交叉编译、静态检查、开发包构建通过。未在 Windows 上运行测试、图形端、PowerShell 脚本或桌面客户端。 |

在 Windows 验证时，可用隔离账户执行仓库工作流中的 Go 测试集和 `.\\scripts\\smoke-windows.ps1 -Output .\\dist`。再用临时 `CODEX_HOME` 打开图形助手，核对同址配置取消时文件不变、手工冲突不会被覆盖。不要用真实密钥做回归。

## 客服脱敏核验

1. 核对助手版本、桌面版版本和操作入口。请用户确认进入 **Codex**，能看到项目或工作目录。无需提供目录名。
2. 保存工作并完全退出 ChatGPT（含 Windows 托盘），重开后在 Codex 项目中新建对话。核对选中的提供方和模型。提供方未显示就记为未知。使用包含修复的版本时，可另报 [本机检测状态](../README.md#核对接入状态与修复)。仅凭旧版的「已经接入」无法确认桌面端选用的提供方。
3. 同一账号下按已有消息时间和时区核对用量中的分组、模型和时间。没有匹配记录就记为未找到。重启后尚无请求则记为未验证，无需加发消息。只回报上述结果和脱敏报错，不索取配置、凭据、原始日志或聊天内容。
