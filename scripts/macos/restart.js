ObjC.import("AppKit")

// NSRunningApplication updates its termination state on the main run loop.
function waitFor(check, seconds) {
    const end = Date.now() + seconds * 1000
    while (!check()) {
        if (Date.now() >= end) return false
        $.NSRunLoop.currentRunLoop.runUntilDate($.NSDate.dateWithTimeIntervalSinceNow(0.1))
    }
    return true
}

function run(argv) {
    const url = $.NSURL.fileURLWithPath(argv[0]).URLByResolvingSymlinksInPath
    const id = $.NSBundle.bundleWithURL(url).bundleIdentifier
    function clients() {
        const apps = $.NSRunningApplication.runningApplicationsWithBundleIdentifier(id)
        const matches = []
        for (let i = 0; i < apps.count; i++) {
            const app = apps.objectAtIndex(i)
            if (!app.bundleURL.URLByResolvingSymlinksInPath.isEqual(url)) {
                throw Error("另一个位置的 ChatGPT 正在运行，请先退出。")
            }
            matches.push(app)
        }
        return matches
    }

    const previous = clients()
    const stopped = () => previous.every(app => app.terminated)
    for (const app of previous) app.terminate
    if (!waitFor(stopped, 2)) {
        for (const app of previous) if (!app.terminated) app.forceTerminate
        if (!waitFor(stopped, 5)) throw Error("ChatGPT 未能完全退出。")
    }
    if (!$.NSWorkspace.sharedWorkspace.openURL(url) || !waitFor(() => clients().length > 0, 10)) {
        throw Error("未检测到 ChatGPT 启动。")
    }
}
