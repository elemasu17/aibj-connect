#import <Cocoa/Cocoa.h>
#import <dlfcn.h>

@interface Launcher : NSObject <NSApplicationDelegate>
@property(strong) NSWindow *window;
@property(strong) NSTextField *status;
@property(copy) BOOL (^openBrowser)(NSURL *);
@property BOOL updating;
@property(strong) NSTextField *accountRow;
@property(copy) NSString *buyURL;
@property(copy) NSString *redeemURL;
@end

@implementation Launcher
- (void)applicationWillFinishLaunching:(NSNotification *)notification {
    NSBundle *bundle = NSBundle.mainBundle;
    NSString *iconFile = [bundle objectForInfoDictionaryKey:@"CFBundleIconFile"];
    NSURL *url = [bundle URLForResource:iconFile withExtension:nil];
    NSImage *icon = url ? [[NSImage alloc] initWithContentsOfURL:url] : nil;
    if (!icon.isValid) return;

    NSApp.applicationIconImage = icon;
    NSDockTile *tile = NSApp.dockTile;
    NSImageView *view = [[NSImageView alloc] initWithFrame:(NSRect){NSZeroPoint, tile.size}];
    view.image = icon;
    view.imageScaling = NSImageScaleProportionallyUpOrDown;
    view.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
    tile.contentView = view;
    [tile display];
}

static NSString *const defaultRedeemURL = @"https://z.aibj.me/redeem";

static NSString *safeURL(id value) {
    if (![value isKindOfClass:NSString.class]) return defaultRedeemURL;
    NSString *s = value;
    NSURL *url = [NSURL URLWithString:s];
    return (s.length <= 512 && [url.scheme isEqualToString:@"https"] && url.host.length) ? s : defaultRedeemURL;
}

+ (NSString *)accountText:(NSDictionary *)info {
    if (![info[@"connected"] isEqual:@YES]) return @"账户   未接入，点「安装并配置」登录或注册";
    NSString *who = [info[@"email"] isKindOfClass:NSString.class] && [info[@"email"] length] ? info[@"email"] : @"已接入";
    if (![info[@"has_amount"] isEqual:@YES]) return [@"账户   " stringByAppendingString:who];
    NSString *label = [info[@"label"] isKindOfClass:NSString.class] ? info[@"label"] : @"余额";
    return [NSString stringWithFormat:@"账户   %@    %@ $%.2f", who, label, [info[@"balance"] doubleValue]];
}

// The helper reads the balance with the saved key and prints JSON without it.
- (void)refreshAccount {
    [self runHelper:@[@"account-info"] done:^(int status, NSString *out, NSString *err) {
        NSDictionary *info = status == 0 ? [NSJSONSerialization JSONObjectWithData:[out dataUsingEncoding:NSUTF8StringEncoding] options:0 error:nil] : nil;
        if (![info isKindOfClass:NSDictionary.class]) {
            if ([self.accountRow.stringValue hasSuffix:@"正在刷新…"]) self.accountRow.stringValue = @"账户   暂时无法读取，请稍后再点「刷新余额」";
            return;
        }
        self.buyURL = safeURL(info[@"buy_url"]);
        self.redeemURL = safeURL(info[@"redeem_url"]);
        self.accountRow.stringValue = [Launcher accountText:info];
    }];
}

- (void)openLink:(NSString *)link done:(NSString *)done {
    NSURL *url = [NSURL URLWithString:link];
    self.status.stringValue = self.openBrowser(url) ? done : [@"请在浏览器中打开 " stringByAppendingString:link];
}

- (void)openAccount:(NSButton *)sender {
    switch (sender.tag) {
    case 0:
        self.accountRow.stringValue = @"账户   正在刷新…";
        [self refreshAccount];
        break;
    case 1:
        [self openLink:self.buyURL done:@"已在浏览器中打开兑换码购买页。买到兑换码后点「兑换充值」。"];
        break;
    default:
        [self openLink:self.redeemURL done:@"已在浏览器中打开兑换页，用注册邮箱登录后输入兑换码。"];
        [self refreshAccount];
    }
}

// The bundled helper checks the signed index on aibj.me, then downloads,
// verifies and swaps the files. The launcher only asks and relaunches.
- (NSString *)helperPath {
#if defined(__arm64__)
    NSString *arch = @"arm64";
#else
    NSString *arch = @"amd64";
#endif
    return [NSBundle.mainBundle pathForResource:[@"aibj-connect-" stringByAppendingString:arch] ofType:nil inDirectory:@"bin"];
}

- (void)runHelper:(NSArray<NSString *> *)args done:(void (^)(int status, NSString *out, NSString *err))done {
    NSString *helper = [self helperPath];
    if (!helper) { done(-1, @"", @"找不到助手程序"); return; }
    dispatch_async(dispatch_get_global_queue(QOS_CLASS_UTILITY, 0), ^{
        NSTask *task = [[NSTask alloc] init];
        task.executableURL = [NSURL fileURLWithPath:helper];
        task.arguments = args;
        NSPipe *outPipe = [NSPipe pipe], *errPipe = [NSPipe pipe];
        task.standardOutput = outPipe;
        task.standardError = errPipe;
        NSError *error = nil;
        int status = -1;
        NSData *outData = [NSData data], *errData = [NSData data];
        if ([task launchAndReturnError:&error]) {
            outData = [outPipe.fileHandleForReading readDataToEndOfFile];
            errData = [errPipe.fileHandleForReading readDataToEndOfFile];
            [task waitUntilExit];
            status = task.terminationStatus;
        }
        NSString *out = [[NSString alloc] initWithData:outData encoding:NSUTF8StringEncoding] ?: @"";
        NSString *err = [[NSString alloc] initWithData:errData encoding:NSUTF8StringEncoding] ?: @"";
        dispatch_async(dispatch_get_main_queue(), ^{ done(status, out, err); });
    });
}

// A quarantined app opened where it was unzipped runs from a read-only
// translocated copy. Update the original folder instead, as Sparkle does.
- (NSString *)appPath {
    NSString *app = NSBundle.mainBundle.bundlePath;
    if (![app containsString:@"/AppTranslocation/"]) return app;
    void *security = dlopen("/System/Library/Frameworks/Security.framework/Security", RTLD_LAZY);
    CFURLRef (*original)(CFURLRef, CFErrorRef *) = security ? dlsym(security, "SecTranslocateCreateOriginalPathForURL") : NULL;
    if (!original) return nil;
    CFURLRef url = original((__bridge CFURLRef)NSBundle.mainBundle.bundleURL, NULL);
    return url ? ((__bridge_transfer NSURL *)url).path : nil;
}

- (void)checkForUpdate {
    NSString *app = [self appPath];
    if (!app) return;
    [self runHelper:@[@"update-check", app] done:^(int status, NSString *out, NSString *err) {
        NSDictionary *info = status == 0 ? [NSJSONSerialization JSONObjectWithData:[out dataUsingEncoding:NSUTF8StringEncoding] options:0 error:nil] : nil;
        NSString *version = [info isKindOfClass:NSDictionary.class] ? info[@"version"] : nil;
        if (![version isKindOfClass:NSString.class] || version.length == 0) return;
        NSString *notes = [info[@"notes"] isKindOfClass:NSString.class] ? info[@"notes"] : @"";
        NSAlert *alert = [[NSAlert alloc] init];
        alert.messageText = [NSString stringWithFormat:@"发现新版本 %@", version];
        alert.informativeText = [(notes.length ? [notes stringByAppendingString:@"\n\n"] : @"")
            stringByAppendingString:@"更新约需一分钟，完成后助手会自动重新打开。原有配置和登录不受影响。"];
        [alert addButtonWithTitle:@"现在更新"];
        [alert addButtonWithTitle:@"以后再说"];
        [alert beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse response) {
            if (response != NSAlertFirstButtonReturn) {
                self.status.stringValue = @"已跳过更新，下次打开助手时会再提示。";
                return;
            }
            [self applyUpdate:version];
        }];
    }];
}

- (void)applyUpdate:(NSString *)version {
    self.updating = YES;
    self.status.stringValue = [NSString stringWithFormat:@"正在更新到 %@，请稍候…", version];
    [self runHelper:@[@"update-apply", [self appPath] ?: NSBundle.mainBundle.bundlePath] done:^(int status, NSString *out, NSString *err) {
        self.updating = NO;
        NSString *path = [out stringByTrimmingCharactersInSet:NSCharacterSet.whitespaceAndNewlineCharacterSet];
        if (status != 0 || path.length == 0) {
            NSString *reason = [[err stringByTrimmingCharactersInSet:NSCharacterSet.whitespaceAndNewlineCharacterSet]
                componentsSeparatedByString:@"\n"].lastObject ?: @"";
            self.status.stringValue = [@"更新未完成，仍在使用当前版本。" stringByAppendingString:reason];
            return;
        }
        NSWorkspaceOpenConfiguration *config = [NSWorkspaceOpenConfiguration configuration];
        config.createsNewApplicationInstance = YES;
        [NSWorkspace.sharedWorkspace openApplicationAtURL:[NSURL fileURLWithPath:path] configuration:config
            completionHandler:^(NSRunningApplication *app, NSError *error) {
                dispatch_async(dispatch_get_main_queue(), ^{
                    if (error) { self.status.stringValue = @"已更新，请重新打开 AIBJ Connect。"; return; }
                    [NSApp terminate:nil];
                });
            }];
    }];
}

- (void)runAction:(NSButton *)sender {
    if (self.updating) {
        self.status.stringValue = @"正在更新助手，请稍候。";
        return;
    }
    NSArray *names = @[@"connect", @"test", @"undo", @"claude-desktop-connect", @"claude-desktop-test", @"claude-desktop-undo"];
    NSURL *file = [[NSBundle mainBundle] URLForResource:names[sender.tag] withExtension:@"command"];
    NSURL *terminal = [NSWorkspace.sharedWorkspace URLForApplicationWithBundleIdentifier:@"com.apple.Terminal"];
    if (!file || !terminal) {
        self.status.stringValue = @"找不到系统终端或操作脚本。请重新解压完整发行包。";
        return;
    }
    NSWorkspaceOpenConfiguration *config = [NSWorkspaceOpenConfiguration configuration];
    [NSWorkspace.sharedWorkspace openURLs:@[file] withApplicationAtURL:terminal configuration:config
        completionHandler:^(NSRunningApplication *app, NSError *error) {
            dispatch_async(dispatch_get_main_queue(), ^{
                self.status.stringValue = error ? error.localizedDescription : @"终端已打开，请在终端中完成操作。";
            });
        }];
}

- (void)applicationDidFinishLaunching:(NSNotification *)notification {
    self.openBrowser = ^BOOL(NSURL *url) { return [NSWorkspace.sharedWorkspace openURL:url]; };
    self.buyURL = defaultRedeemURL;
    self.redeemURL = defaultRedeemURL;
    self.window = [[NSWindow alloc] initWithContentRect:NSMakeRect(0, 0, 500, 330)
        styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable | NSWindowStyleMaskMiniaturizable
        backing:NSBackingStoreBuffered defer:NO];
    self.window.title = @"AIBJ Connect";
    NSTextField *title = [NSTextField labelWithString:@"AIBJ Connect"];
    title.font = [NSFont boldSystemFontOfSize:23];
    title.frame = NSMakeRect(24, 285, 260, 33);
    [self.window.contentView addSubview:title];
    NSTextField *endpoint = [NSTextField labelWithString:@"网关   z.aibj.me"];
    endpoint.alignment = NSTextAlignmentRight;
    endpoint.frame = NSMakeRect(290, 291, 186, 20);
    [self.window.contentView addSubview:endpoint];
    self.accountRow = [NSTextField labelWithString:[Launcher accountText:@{}]];
    self.accountRow.frame = NSMakeRect(24, 258, 452, 20);
    self.accountRow.lineBreakMode = NSLineBreakByTruncatingTail;
    [self.window.contentView addSubview:self.accountRow];
    NSArray *accountLabels = @[@"刷新余额", @"购买兑换码", @"兑换充值"];
    NSMutableArray<NSButton *> *accountButtons = [NSMutableArray array];
    for (NSInteger i = 0; i < 3; i++) {
        NSButton *b = [NSButton buttonWithTitle:accountLabels[i] target:self action:@selector(openAccount:)];
        b.tag = i;
        b.frame = NSMakeRect(20 + 150 * i, 218, 143, 34);
        [self.window.contentView addSubview:b];
        [accountButtons addObject:b];
    }
    NSButton *account = accountButtons[2];
    NSArray *sections = @[@"Codex（ChatGPT 桌面版）", @"Claude 桌面版"];
    NSArray *labels = @[@"安装并配置", @"测试连接", @"恢复配置"];
    for (NSInteger row = 0; row < 2; row++) {
        CGFloat top = 180 - 80 * row;
        NSTextField *heading = [NSTextField labelWithString:sections[row]];
        heading.font = [NSFont boldSystemFontOfSize:13];
        heading.frame = NSMakeRect(24, top, 300, 20);
        [self.window.contentView addSubview:heading];
        for (NSInteger i = 0; i < 3; i++) {
            NSButton *button = [NSButton buttonWithTitle:labels[i] target:self action:@selector(runAction:)];
            button.tag = row * 3 + i;
            button.frame = NSMakeRect(20 + 150 * i, top - 40, 143, 34);
            [self.window.contentView addSubview:button];
            if (row == 0 && i == 0) button.keyEquivalent = @"\r";
        }
    }
    self.status = [NSTextField wrappingLabelWithString:@"安装、测试和恢复操作将在系统终端中进行。Claude 可选 AIBJ 镜像下载。"];
    self.status.frame = NSMakeRect(24, 10, 452, 39);
    self.status.textColor = NSColor.secondaryLabelColor;
    [self.window.contentView addSubview:self.status];
    [self.window center];
    [self.window makeKeyAndOrderFront:nil];
    [NSApp activateIgnoringOtherApps:YES];
    if ([NSProcessInfo.processInfo.arguments containsObject:@"--self-test"]) {
        __block NSURL *opened = nil;
        self.openBrowser = ^BOOL(NSURL *url) { opened = url; return YES; };
        [account performClick:nil];
        NSString *row = [Launcher accountText:@{@"connected": @YES, @"email": @"ab***@qq.com", @"has_amount": @YES, @"label": @"钱包余额", @"balance": @1.5}];
        if (![row isEqualToString:@"账户   ab***@qq.com    钱包余额 $1.50"]) exit(4);
        if (![safeURL(@"javascript:alert(1)") isEqualToString:defaultRedeemURL]) exit(4);
        if (![opened.absoluteString isEqualToString:@"https://z.aibj.me/redeem"] ||
            ![endpoint.stringValue isEqualToString:[@"网关   " stringByAppendingString:opened.host]] ||
            !NSContainsRect(self.window.contentView.bounds, account.frame) ||
            account.fittingSize.width > NSWidth(account.frame)) exit(4);
        for (NSView *sibling in self.window.contentView.subviews) {
            if (sibling != account && NSIntersectsRect(sibling.frame, account.frame)) exit(4);
        }
        for (NSString *name in @[@"connect", @"test", @"undo", @"claude-desktop-connect", @"claude-desktop-test", @"claude-desktop-undo", @"install-macos"]) {
            NSURL *script = [NSBundle.mainBundle URLForResource:name withExtension:@"command"];
            if (!script || ![NSFileManager.defaultManager isExecutableFileAtPath:script.path]) exit(2);
        }
        if ([NSProcessInfo.processInfo.arguments containsObject:@"--emit-dock-icon"]) {
            NSView *view = NSApp.dockTile.contentView;
            NSBitmapImageRep *rep = [view bitmapImageRepForCachingDisplayInRect:view.bounds];
            if (!rep) exit(5);
            [view cacheDisplayInRect:view.bounds toBitmapImageRep:rep];
            NSData *png = [rep representationUsingType:NSBitmapImageFileTypePNG properties:@{}];
            if (!png.length) exit(5);
            [NSFileHandle.fileHandleWithStandardOutput writeData:png];
        }
        exit(self.window.visible ? 0 : 3);
    }
    [self refreshAccount];
    [self checkForUpdate];
}
- (BOOL)applicationShouldTerminateAfterLastWindowClosed:(NSApplication *)sender { return YES; }
@end

int main(int argc, const char *argv[]) {
    @autoreleasepool {
        NSApplication *app = NSApplication.sharedApplication;
        Launcher *launcher = [[Launcher alloc] init];
        app.delegate = launcher;
        [app setActivationPolicy:NSApplicationActivationPolicyRegular];
        [app run];
    }
    return 0;
}
