<img src="assets/brand/icon-512.png" alt="AIBJ" width="64" height="64">

# AIBJ Codex Connect

[简体中文](README.md)

This helper from AIBJ connects Codex in the official ChatGPT desktop app to your AIBJ account on Mac or Windows. It uses the app you already have or helps you install it.

Once connected, open Codex, choose a folder and ask it to turn your notes into a to-do list. You can work with the files in that folder without uploading them one by one. Your messages and the project content Codex uses pass through AIBJ, and usage is charged to your AIBJ balance.

## Get started

**The Windows helper requires** 64-bit Windows 10 (build 19041 or later) or Windows 11 on x64 or ARM64. Press `Win + R` and enter `winver` to check your version. Windows 7 cannot run the helper or the official desktop app. Upgrade Windows or use another supported computer.

1. **Download and open the helper.** Select your system on the [download page](https://aibj.me/codex#download). On Mac, extract the ZIP and open `AIBJ Codex Connect.app`. On Windows, extract the entire archive and open `AIBJ Codex Connect.exe`.
2. **Start setup.** Save any work you have open in Codex, then select “安装并配置” (Install and configure). Follow the prompts to install the official desktop app if needed. The helper backs up your existing Codex settings before changing them.
3. **Connect your AIBJ account.** Sign in or register in your browser, approve the connection and return to the helper. You can also choose to use an existing AIBJ API key.
4. **Restart ChatGPT to apply the settings.** The helper asks whether to restart now. Save your work first. If you confirm, the helper closes ChatGPT, force-quitting it if necessary, and reopens it. If you choose to restart later, quit ChatGPT completely and reopen it yourself.
5. **Start a conversation.** After the restart, choose a folder in Codex and start a new chat. Tell Codex what you’d like it to do with your files.

**Resume an interrupted download.** On Mac and Windows, the helper caches the unfinished ChatGPT installer and automatically tries to resume up to twice if the connection drops. If the download still fails or you cancel it, select “安装并配置” again or rerun the installation script. The download starts over if the package changes, the cache is cleared or the server cannot resume it.

**Reuse a saved installer.** Before downloading, the helper checks the current version with OpenAI and verifies the cached file. If both checks pass, installation uses the local copy. After installation, the helper deletes the cached installer only if you explicitly confirm. Closing the prompt, waiting 20 seconds, using the automatic confirmation flag or running non-interactively keeps the file. Offline files you place in `media` are left alone.

**Download ChatGPT for Windows directly from OpenAI without opening Microsoft Store.** If the app is missing, select “安装并配置”. The helper downloads the matching package, shows progress and checks the download. Select Install in the Windows prompt. Setup resumes when Windows registers the app.

If the download fails, choose [x64 (Intel or AMD)](https://persistent.oaistatic.com/codex-app-prod/ChatGPT-x64.msix) or [ARM64 (such as Snapdragon)](https://persistent.oaistatic.com/codex-app-prod/ChatGPT-arm64.msix). Double-click the downloaded `.msix` file to install it, then return to the helper and select “安装并配置” again.

If your computer shows a warning when you first open the helper, follow the guide for your system. [Mac first-open guide](https://aibj.me/codex#mac-help) · [Windows download and setup help](https://aibj.me/codex#windows-help)

To check whether Codex can reply, select “测试连接” (Test connection). Once you confirm, the helper sends a short message that may use a small amount of credit. To check your balance or redeem a code, select [“账户与额度” (Account and credits)](https://z.aibj.me/redeem).

## Install from the command line

Save your open Codex work, then select your system on the [download page](https://aibj.me/codex#download) and expand the command-line option. The command downloads and verifies the helper ZIP. See `SHA256SUMS` in the [GitHub releases](https://github.com/elemasu17/aibj-connect/releases) for the hashes of each release's files.

When you use `--yes` (`-Yes` on Windows) or run setup noninteractively, the helper skips the automatic restart. Quit ChatGPT completely and reopen it to apply the settings.

If Windows says script execution is disabled, keep the current setting, extract the entire ZIP and double-click `AIBJ Codex Connect.exe`. This entry works without running a PowerShell script. [Windows setup help](https://aibj.me/codex#windows-help)

If double-clicking the MSIX fails or your PC cannot download it, download the matching package and [OpenAI offline license](https://persistent.oaistatic.com/codex-app-prod/ChatGPT-License.xml) on another computer. Keep both filenames unchanged, place the files in the extracted helper's `media` folder and run `install-windows.cmd`. Offline installation requires administrator approval. You may need to sign out and back in. See [OpenAI's Windows deployment guide](https://learn.chatgpt.com/docs/enterprise/windows-deployment#install-from-an-offline-package).

[License](LICENSE) · [Report a security issue](SECURITY.md)
