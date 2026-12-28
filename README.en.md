<img src="assets/brand/icon-512.png" alt="AIBJ" width="64" height="64">

# AIBJ Connect

[简体中文](README.md)

This helper from AIBJ connects Codex in the official ChatGPT desktop app, or the Claude desktop app, to your AIBJ account on Mac or Windows. It uses the app you already have or helps you install it.

Once connected, open Codex, choose a folder and ask it to turn your notes into a to-do list. You can work with the files in that folder without uploading them one by one. Your messages and the project content Codex uses pass through AIBJ, and usage is charged to your AIBJ balance.

## Get started

**The Windows helper requires** 64-bit Windows 10 (build 19041 or later) or Windows 11 on x64 or ARM64. Press `Win + R` and enter `winver` to check your version. Windows 7 cannot run the helper or the official desktop app. Upgrade Windows or use another supported computer.

1. **Download and open the helper.** Select your system on the [download page](https://aibj.me/codex#download). On Mac, extract the ZIP and open `AIBJ Connect.app`. On Windows, extract the entire archive and open `AIBJ Connect.exe`.
2. **Start setup.** Save any work you have open in Codex, then select “安装并配置” (Install and configure). Follow the prompts to install the official desktop app if needed. The helper backs up your existing Codex settings before changing them.
3. **Connect your AIBJ account.** Sign in or register in your browser, approve the connection and return to the helper. You can also choose to use an existing AIBJ API key.
4. **Restart ChatGPT to apply the settings.** The helper asks whether to restart now. Save your work first. If you confirm, the helper closes ChatGPT, force-quitting it if necessary, and reopens it. If you choose to restart later, quit ChatGPT completely and reopen it yourself.
5. **Start a conversation.** After the restart, choose a folder in Codex and start a new chat. Tell Codex what you’d like it to do with your files.

**Resume an interrupted download.** On Mac and Windows, the helper caches the unfinished ChatGPT installer and automatically tries to resume up to twice if the connection drops. If the download still fails or you cancel it, select “安装并配置” again or rerun the installation script. The download starts over if the package changes, the cache is cleared or the server cannot resume it.

**Reuse a saved installer.** Before downloading, the helper checks the current version with OpenAI and verifies the cached file. If both checks pass, installation uses the local copy. The Windows helper keeps the installer unless you select “安装后清理安装包” (Delete the installer after installation) during setup. The Mac helper and installation scripts still ask after installation. Closing the prompt, waiting 20 seconds, using the automatic confirmation flag or running non-interactively keeps the file. Offline files you place in `media` are left alone.

**Download ChatGPT for Windows directly from OpenAI without opening Microsoft Store.** If the app is missing, select “安装并配置”. The helper downloads the matching package, shows progress and checks the download. Select Install in the Windows prompt. If ChatGPT opens automatically, you can ignore its sign-in screen. The helper closes the newly launched app and opens the configuration terminal. If automatic launch is off, setup still continues within a few seconds. If ChatGPT was already installed, the helper goes straight to configuration and leaves any running session open at this step.

If the download fails, choose [x64 (Intel or AMD)](https://persistent.oaistatic.com/codex-app-prod/ChatGPT-x64.msix) or [ARM64 (such as Snapdragon)](https://persistent.oaistatic.com/codex-app-prod/ChatGPT-arm64.msix). Double-click the downloaded `.msix` file to install it, then return to the helper and select “安装并配置” again.

If your computer shows a warning when you first open the helper, follow the guide for your system. [Mac first-open guide](https://aibj.me/codex#mac-help) · [Windows download and setup help](https://aibj.me/codex#windows-help)

To check your balance or redeem a code, select [“账户与额度” (Account and credits)](https://z.aibj.me/redeem).

## Set up Claude Desktop

The "Claude 桌面版" row in the helper window installs Anthropic's official Claude desktop app on Mac or Windows and connects it to your AIBJ account. Once set up, you open it like any other app. You don't need a terminal or an Anthropic account.

1. **Click 安装并配置.** For a new standard installation, choose a download source.
   - **AIBJ mirror in China** (default): the official installer, copied by AIBJ, and usually faster in mainland China.
   - **Claude website**: directly from Anthropic. This needs a network that can reach claude.ai.

   Either way, the helper checks Anthropic's code signature before installing. On Windows, click Install in the window that opens; the helper continues once the app is installed. Click again to resume an interrupted download.
2. **Connect your AIBJ account.** Sign in, register or import an API key, as for Codex. Claude uses a key in the 正价Kiro-Claude group.
3. **Restart Claude.** The helper offers to restart it. On the sign-in screen, choose the AIBJ configuration. Don't sign in with an Anthropic account.

**If Claude cannot download its runtime**, the helper offers the offline installer (about 2.5 GB). Save your work before accepting. The helper will install and restart Claude. You can also click 安装并配置 again on an existing installation.

- On Windows 11, replacing a standard installation with the same version requires a reinstall. The helper verifies an additional standard installer (about 320 MB) and backs up the local profile before removing the app. If installation fails, it attempts to restore the standard version and profile. Windows 10 only allows upgrades.
- On Mac, if replacing Claude in Applications requires administrator access, macOS asks for approval. Canceling keeps the original app.

Use AIBJ Connect for subsequent offline updates. The helper leaves Claude’s automatic update settings unchanged. The offline package includes the runtime. Chatting through AIBJ still requires an internet connection.

The helper adds a third-party configuration named "AIBJ" to Claude Desktop and selects it. It sets the sidebar name to AIBJ and enables the Developer menu. Your other configurations are left alone. The key stays in the system credential store; Claude reads it through the helper, so it is never written to the configuration file. 恢复配置 removes that configuration, switches back to the one you used before and removes the local association. The installed app stays.

From the command line, run `./install-macos.command claude-desktop-connect`, or `.\install-windows.cmd -Action claude-desktop-connect` on Windows. Add `-source official` (`-DownloadSource official` on Windows) to download from Anthropic. To request an offline update, use `-source offline` (`-DownloadSource offline` on Windows). `claude-desktop-detect`, `claude-desktop-test` and `claude-desktop-undo` are also available.

## Check the connection settings and repair them

In the extracted folder, run `./install-macos.command detect` or `.\install-windows.cmd -Action detect` on Windows. This read-only check inspects local files and the helper’s saved association. It never runs commands from your configuration or sends a model request. If you set `CODEX_HOME`, check that the desktop app uses the same directory.

| Result | Meaning and next step |
| --- | --- |
| `ready` | Setup can begin. |
| `manual` | A built-in or third-party provider points to AIBJ. Exit to keep your existing authentication and manage it yourself. |
| `configured` | Your user settings select `aibj-connect`. The helper file, command authentication, account arguments and local association passed inspection. Desktop selection and online key validity remain unverified. |
| `repair` | Check for a missing helper, a different version, incorrect arguments or incomplete authorization. Confirm repair if appropriate. |
| `conflict` | Follow the message to check the selected profile, a provider name collision, credential store or external edits. Back up and review the files first. Reconfiguration also respects this safeguard. |

**Switch or repair** by choosing “安装并配置” on Windows or Mac. Enter `y` only if you want to switch providers or update the helper. You can also run `.\install-windows.cmd -Reconfigure` or `./install-macos.command -reconfigure` in the extracted folder. Using `-Yes` or `--yes` alone leaves an existing AIBJ route alone. Your original login credentials stay intact. Confirm “恢复配置” to restore your pre-install settings and remove the local helper association. If you edited the file, save those edits separately and review the backup first.

**Check the desktop session.** Save your work, quit ChatGPT completely (check the Windows tray or use ⌘Q on Mac) and reopen it. Enter **Codex**, choose a project folder and start a new chat. Look for the project or working directory. Check the displayed provider (expected AIBJ or `aibj-connect`) and model. Report the provider as unknown if it isn’t visible. Project settings, profiles or launch environment can affect the active route.

**Check usage.** Compare the time and time zone of an existing message with the group, model and request time in the same account’s [usage history](https://z.aibj.me). No extra message is needed. “测试连接” tests the helper’s direct connection to the gateway. Confirming a model request may incur a charge and does not verify the desktop route. Share only versions, detection status, provider category, model, time and a redacted error with support. Omit keys, tokens, full configuration files, paths and chat content.

## Install from the command line

Save your open Codex work, then select your system on the [download page](https://aibj.me/codex#download) and expand the command-line option. The command downloads and verifies the helper ZIP. See `SHA256SUMS` in the [GitHub releases](https://github.com/elemasu17/aibj-connect/releases) for the hashes of each release's files.

When you use `--yes` (`-Yes` on Windows) or run setup noninteractively, the helper skips the automatic restart. Quit ChatGPT completely and reopen it to apply the settings.

If Windows says script execution is disabled, keep the current setting, extract the entire ZIP and double-click `AIBJ Connect.exe`. This entry works without running a PowerShell script. [Windows setup help](https://aibj.me/codex#windows-help)

If double-clicking the MSIX fails or your PC cannot download it, download the matching package and [OpenAI offline license](https://persistent.oaistatic.com/codex-app-prod/ChatGPT-License.xml) on another computer. Keep both filenames unchanged, place the files in the extracted helper's `media` folder and run `install-windows.cmd`. Offline installation requires administrator approval. You may need to sign out and back in. See [OpenAI's Windows deployment guide](https://learn.chatgpt.com/docs/enterprise/windows-deployment#install-from-an-offline-package).

[License](LICENSE) · [Report a security issue](SECURITY.md)
