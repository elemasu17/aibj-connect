#import <Cocoa/Cocoa.h>
#import <dlfcn.h>

// Every color follows the system appearance and is resolved while drawing.
static NSColor *themed(uint32_t light, uint32_t dark, CGFloat alpha) {
    return [NSColor colorWithName:nil dynamicProvider:^NSColor *(NSAppearance *appearance) {
        BOOL isDark = [[appearance bestMatchFromAppearancesWithNames:@[NSAppearanceNameAqua, NSAppearanceNameDarkAqua]]
            isEqualToString:NSAppearanceNameDarkAqua];
        uint32_t c = isDark ? dark : light;
        return [NSColor colorWithSRGBRed:((c >> 16) & 0xff) / 255.0 green:((c >> 8) & 0xff) / 255.0 blue:(c & 0xff) / 255.0 alpha:alpha];
    }];
}
static NSColor *backgroundColor(void) { return themed(0xF2F5F9, 0x0A111C, 1); }
static NSColor *gridColor(void) { return themed(0x101A29, 0x53E0EC, 0.05); }
static NSColor *cardColor(void) { return themed(0xFFFFFF, 0x101A29, 1); }
static NSColor *borderColor(void) { return themed(0xD9E1EB, 0x1E2C40, 1); }
static NSColor *accentColor(void) { return themed(0x0A8494, 0x53E0EC, 1); }
static NSColor *accentTint(CGFloat alpha) { return themed(0x0A8494, 0x53E0EC, alpha); }
static NSColor *buttonColor(void) { return themed(0x0A8494, 0x13879A, 1); }

@interface Backdrop : NSView
@end
@implementation Backdrop
- (void)drawRect:(NSRect)dirty {
    NSRect b = self.bounds;
    [backgroundColor() setFill];
    NSRectFill(dirty);
    NSBezierPath *grid = [NSBezierPath bezierPath];
    for (CGFloat x = 0.5; x < NSWidth(b); x += 24) {
        [grid moveToPoint:NSMakePoint(x, 0)];
        [grid lineToPoint:NSMakePoint(x, NSHeight(b))];
    }
    for (CGFloat y = NSHeight(b) - 0.5; y > 0; y -= 24) {
        [grid moveToPoint:NSMakePoint(0, y)];
        [grid lineToPoint:NSMakePoint(NSWidth(b), y)];
    }
    [gridColor() setStroke];
    [grid stroke];
    NSGradient *glow = [[NSGradient alloc] initWithStartingColor:accentTint(0.20) endingColor:accentTint(0)];
    [glow drawInRect:NSMakeRect(NSMaxX(b) - 300, NSMaxY(b) - 240, 420, 360) relativeCenterPosition:NSZeroPoint];
}
- (void)viewDidChangeEffectiveAppearance { self.needsDisplay = YES; }
@end

@interface Panel : NSView
@property CGFloat radius;
@property(strong) NSColor *fill;
@property(strong) NSColor *stroke;
@end
@implementation Panel
- (void)drawRect:(NSRect)dirty {
    NSBezierPath *path = [NSBezierPath bezierPathWithRoundedRect:NSInsetRect(self.bounds, 0.5, 0.5) xRadius:self.radius yRadius:self.radius];
    [self.fill setFill];
    [path fill];
    if (self.stroke) {
        [self.stroke setStroke];
        [path stroke];
    }
}
- (void)viewDidChangeEffectiveAppearance { self.needsDisplay = YES; }
@end

static Panel *panel(NSRect frame, CGFloat radius, NSColor *fill, NSColor *stroke) {
    Panel *p = [[Panel alloc] initWithFrame:frame];
    p.radius = radius;
    p.fill = fill;
    p.stroke = stroke;
    return p;
}

static NSTextField *label(NSString *text, NSFont *font, NSColor *color, NSRect frame) {
    NSTextField *field = [NSTextField labelWithString:text];
    field.font = font;
    field.textColor = color;
    field.frame = frame;
    field.lineBreakMode = NSLineBreakByTruncatingTail;
    return field;
}

static NSDictionary *jsonObject(NSString *text) {
    NSData *data = [text dataUsingEncoding:NSUTF8StringEncoding];
    id value = data ? [NSJSONSerialization JSONObjectWithData:data options:0 error:nil] : nil;
    return [value isKindOfClass:NSDictionary.class] ? value : nil;
}

// update-apply writes "percent<TAB>text" lines; anything else is an error.
static BOOL parseProgress(NSString *line, NSInteger *percent, NSString **text) {
    NSRange tab = [line rangeOfString:@"\t"];
    if (tab.location == NSNotFound || tab.location == 0 || tab.location > 3) return NO;
    NSScanner *scanner = [NSScanner scannerWithString:[line substringToIndex:tab.location]];
    NSInteger n;
    if (![scanner scanInteger:&n] || !scanner.atEnd || n < 0 || n > 100) return NO;
    *percent = n;
    *text = [line substringFromIndex:NSMaxRange(tab)];
    return YES;
}

static NSNumber *fileNumber(NSString *path) {
    return path ? [NSFileManager.defaultManager attributesOfItemAtPath:path error:nil][NSFileSystemFileNumber] : nil;
}

@interface Launcher : NSObject <NSApplicationDelegate, NSWindowDelegate>
@property(strong) NSWindow *window;
@property(strong) NSTextField *status;
@property(copy) BOOL (^openBrowser)(NSURL *);
@property BOOL updating;
@property BOOL applying;
@property BOOL quitConfirmed;
@property(strong) NSProgressIndicator *progress;
@property(strong) NSNumber *launchedBundle;
@property(strong) NSDate *waitDeadline;
@property BOOL refreshing;
@property(strong) NSTextField *balanceCaption;
@property(strong) NSTextField *balanceValue;
@property(strong) NSTextField *accountNote;
@property(strong) NSButton *usageButton;
@property(strong) NSButton *refreshButton;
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
static NSString *const usageURL = @"https://z.aibj.me/usage";

static NSString *safeURL(id value) {
    if (![value isKindOfClass:NSString.class]) return defaultRedeemURL;
    NSString *s = value;
    NSURL *url = [NSURL URLWithString:s];
    return (s.length <= 512 && [url.scheme isEqualToString:@"https"] && url.host.length) ? s : defaultRedeemURL;
}

- (void)showAccount:(NSDictionary *)info {
    NSString *email = [info[@"email"] isKindOfClass:NSString.class] ? info[@"email"] : @"";
    if (![info[@"connected"] isEqual:@YES]) {
        self.balanceCaption.stringValue = @"账户";
        self.balanceValue.stringValue = @"未接入";
        self.accountNote.stringValue = @"点「安装并配置」登录或注册";
    } else if (![info[@"has_amount"] isEqual:@YES]) {
        self.balanceCaption.stringValue = @"账户";
        self.balanceValue.stringValue = @"已接入";
        self.accountNote.stringValue = email;
    } else {
        NSString *caption = [info[@"label"] isKindOfClass:NSString.class] && [info[@"label"] length] ? info[@"label"] : @"余额";
        self.balanceCaption.stringValue = caption;
        self.balanceValue.stringValue = [NSString stringWithFormat:@"$%.2f", [info[@"balance"] doubleValue]];
        self.accountNote.stringValue = email.length ? email : @"已接入";
    }
    // The icons follow the amount, so a longer balance pushes them right.
    NSRect value = self.balanceValue.frame;
    value.size.width = MIN(ceil(self.balanceValue.fittingSize.width), 168);
    self.balanceValue.frame = value;
    CGFloat x = NSMaxX(value) + 6, y = NSMidY(value) - 12;
    self.usageButton.frame = NSMakeRect(x, y, 24, 24);
    self.refreshButton.frame = NSMakeRect(x + 28, y, 24, 24);
}

// The helper reads the balance with the saved key and prints JSON without it.
- (void)refreshAccount {
    [self runHelper:@[@"account-info"] done:^(int status, NSString *out, NSString *err) {
        NSDictionary *info = status == 0 ? [NSJSONSerialization JSONObjectWithData:[out dataUsingEncoding:NSUTF8StringEncoding] options:0 error:nil] : nil;
        BOOL asked = self.refreshing;
        self.refreshing = NO;
        if (![info isKindOfClass:NSDictionary.class]) {
            if (asked) self.accountNote.stringValue = @"暂时无法读取，请稍后再点刷新";
            return;
        }
        self.buyURL = safeURL(info[@"buy_url"]);
        self.redeemURL = safeURL(info[@"redeem_url"]);
        [self showAccount:info];
    }];
}

- (void)openLink:(NSString *)link done:(NSString *)done {
    NSURL *url = [NSURL URLWithString:link];
    self.status.stringValue = self.openBrowser(url) ? done : [@"请在浏览器中打开 " stringByAppendingString:link];
}

- (void)openAccount:(NSButton *)sender {
    switch (sender.tag) {
    case 0:
        self.refreshing = YES;
        self.accountNote.stringValue = @"正在刷新…";
        [self refreshAccount];
        break;
    case 1:
        [self openLink:self.buyURL done:@"已在浏览器中打开兑换码购买页。买到兑换码后点「兑换充值」。"];
        break;
    case 2:
        [self openLink:self.redeemURL done:@"已在浏览器中打开兑换页，用注册邮箱登录后输入兑换码。"];
        [self refreshAccount];
        break;
    default:
        [self openLink:usageURL done:@"已在浏览器中打开使用记录，用注册邮箱登录后可查看每次请求的模型和费用。"];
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
    [self runHelper:args line:nil done:done];
}

// line receives each stderr line on the main thread while the helper runs.
- (void)runHelper:(NSArray<NSString *> *)args line:(void (^)(NSString *))line done:(void (^)(int status, NSString *out, NSString *err))done {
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
        NSData *outData = [NSData data];
        NSMutableData *errData = [NSMutableData data];
        if ([task launchAndReturnError:&error]) {
            NSUInteger start = 0;
            for (NSData *chunk; (chunk = [errPipe.fileHandleForReading availableData]).length; ) {
                [errData appendData:chunk];
                const char *bytes = errData.bytes;
                for (NSUInteger i = start; line && i < errData.length; i++) {
                    if (bytes[i] != '\n') continue;
                    NSString *text = [[NSString alloc] initWithBytes:bytes + start length:i - start encoding:NSUTF8StringEncoding];
                    start = i + 1;
                    if (text) dispatch_async(dispatch_get_main_queue(), ^{ line(text); });
                }
            }
            outData = [outPipe.fileHandleForReading readDataToEndOfFile];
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

// The helper puts the new app in place last, so a different bundle at the
// launch path means an update finished, perhaps one an earlier window started.
- (BOOL)launcherReplaced {
    NSNumber *now = fileNumber([self appPath]);
    return self.launchedBundle && now && ![now isEqual:self.launchedBundle];
}

- (void)checkForUpdate {
    NSString *app = [self appPath];
    if (!app) return;
    [self runHelper:@[@"update-check", app] done:^(int status, NSString *out, NSString *err) {
        NSDictionary *info = status == 0 ? jsonObject(out) : nil;
        if ([info[@"updating"] isEqual:@YES]) {
            [self waitForEarlierUpdate];
            return;
        }
        [self offerUpdate:info];
    }];
}

- (void)offerUpdate:(NSDictionary *)info {
    NSString *version = info[@"version"];
    if (self.updating || ![version isKindOfClass:NSString.class] || version.length == 0) return;
    NSString *notes = [info[@"notes"] isKindOfClass:NSString.class] ? info[@"notes"] : @"";
    NSAlert *alert = [[NSAlert alloc] init];
    alert.messageText = [NSString stringWithFormat:@"发现新版本 %@", version];
    alert.informativeText = [(notes.length ? [notes stringByAppendingString:@"\n\n"] : @"")
        stringByAppendingString:@"更新约需一分钟，请保持窗口打开，完成后助手会自动重新打开。原有配置和登录不受影响。"];
    [alert addButtonWithTitle:@"现在更新"];
    [alert addButtonWithTitle:@"以后再说"];
    [alert beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse response) {
        if (response != NSAlertFirstButtonReturn) {
            self.status.stringValue = @"已跳过更新，下次打开助手时会再提示。";
            return;
        }
        [self applyUpdate:version];
    }];
}

// An update from a window that was closed keeps running. Wait for it and
// open the new app, instead of offering the same update a second time.
- (void)waitForEarlierUpdate {
    self.updating = YES;
    self.status.stringValue = @"上一次更新还在进行，完成后助手会自动重新打开…";
    self.waitDeadline = [NSDate dateWithTimeIntervalSinceNow:25 * 60];
    [self pollEarlierUpdate];
}

- (void)pollEarlierUpdate {
    dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 3 * NSEC_PER_SEC), dispatch_get_main_queue(), ^{
        if ([self launcherReplaced]) { [self relaunch:[self appPath]]; return; }
        if (self.waitDeadline.timeIntervalSinceNow < 0) {
            self.updating = NO;
            self.status.stringValue = @"上一次更新没有完成，仍在使用当前版本。";
            return;
        }
        [self runHelper:@[@"update-check", [self appPath]] done:^(int status, NSString *out, NSString *err) {
            NSDictionary *info = status == 0 ? jsonObject(out) : nil;
            if ([self launcherReplaced]) { [self relaunch:[self appPath]]; return; }
            if ([info[@"updating"] isEqual:@YES] || status < 0) { [self pollEarlierUpdate]; return; }
            self.updating = NO;
            self.status.stringValue = @"上一次更新没有完成，仍在使用当前版本。";
            [self offerUpdate:info];
        }];
    });
}

- (void)showProgressLine:(NSString *)line {
    NSInteger percent;
    NSString *text;
    if (!self.applying || !parseProgress(line, &percent, &text)) return;
    self.status.stringValue = text;
    self.progress.doubleValue = percent;
    self.progress.hidden = NO;
}

- (void)applyUpdate:(NSString *)version {
    self.updating = YES;
    self.applying = YES;
    self.status.stringValue = [NSString stringWithFormat:@"正在更新到 %@，请稍候…", version];
    self.progress.doubleValue = 0;
    self.progress.hidden = NO;
    [self runHelper:@[@"update-apply", [self appPath] ?: NSBundle.mainBundle.bundlePath] line:^(NSString *line) {
        [self showProgressLine:line];
    } done:^(int status, NSString *out, NSString *err) {
        self.updating = NO;
        self.applying = NO;
        self.progress.hidden = YES;
        NSString *path = [out stringByTrimmingCharactersInSet:NSCharacterSet.whitespaceAndNewlineCharacterSet];
        if (status == 0 && path.length) { [self relaunch:path]; return; }
        if ([self launcherReplaced]) { [self relaunch:[self appPath]]; return; }
        NSString *reason = @"";
        for (NSString *line in [err componentsSeparatedByString:@"\n"].reverseObjectEnumerator) {
            NSInteger percent;
            NSString *text;
            NSString *trimmed = [line stringByTrimmingCharactersInSet:NSCharacterSet.whitespaceCharacterSet];
            if (trimmed.length && !parseProgress(trimmed, &percent, &text)) { reason = trimmed; break; }
        }
        self.status.stringValue = [@"更新未完成，仍在使用当前版本。" stringByAppendingString:reason];
    }];
}

- (void)relaunch:(NSString *)path {
    NSWorkspaceOpenConfiguration *config = [NSWorkspaceOpenConfiguration configuration];
    config.createsNewApplicationInstance = YES;
    [NSWorkspace.sharedWorkspace openApplicationAtURL:[NSURL fileURLWithPath:path] configuration:config
        completionHandler:^(NSRunningApplication *app, NSError *error) {
            dispatch_async(dispatch_get_main_queue(), ^{
                if (error) {
                    self.updating = NO;
                    self.status.stringValue = @"已更新，请重新打开 AIBJ Connect。";
                    return;
                }
                self.quitConfirmed = YES;
                [NSApp terminate:nil];
            });
        }];
}

// Closing during an update does not stop the helper; the next window waits
// for it. Ask first so nobody closes the window thinking nothing happened.
- (void)confirmQuit {
    if (self.window.attachedSheet) return;
    NSAlert *alert = [[NSAlert alloc] init];
    alert.messageText = @"助手正在更新";
    alert.informativeText = @"关闭窗口不会中断更新，完成后重新打开助手即可使用新版本。";
    [alert addButtonWithTitle:@"继续等待"];
    [alert addButtonWithTitle:@"仍要关闭"];
    [alert beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse response) {
        if (response != NSAlertSecondButtonReturn) return;
        self.quitConfirmed = YES;
        [NSApp terminate:nil];
    }];
}

- (BOOL)windowShouldClose:(NSWindow *)sender {
    if (!self.applying || self.quitConfirmed) return YES;
    [self confirmQuit];
    return NO;
}

- (NSApplicationTerminateReply)applicationShouldTerminate:(NSApplication *)sender {
    if (!self.applying || self.quitConfirmed) return NSTerminateNow;
    [self confirmQuit];
    return NSTerminateCancel;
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

- (NSButton *)iconButton:(NSString *)symbol tip:(NSString *)tip tag:(NSInteger)tag {
    NSImage *image = [NSImage imageWithSystemSymbolName:symbol accessibilityDescription:tip];
    NSButton *button = [NSButton buttonWithImage:image target:self action:@selector(openAccount:)];
    button.bordered = NO;
    button.contentTintColor = accentColor();
    button.imageScaling = NSImageScaleProportionallyUpOrDown;
    button.toolTip = tip;
    button.tag = tag;
    return button;
}

- (NSButton *)pushButton:(NSString *)title action:(SEL)action tag:(NSInteger)tag frame:(NSRect)frame {
    NSButton *button = [NSButton buttonWithTitle:title target:self action:action];
    button.controlSize = NSControlSizeLarge;
    button.tag = tag;
    button.frame = frame;
    return button;
}

- (void)applicationDidFinishLaunching:(NSNotification *)notification {
    NSArray<NSString *> *args = NSProcessInfo.processInfo.arguments;
    if ([args containsObject:@"--dark"]) NSApp.appearance = [NSAppearance appearanceNamed:NSAppearanceNameDarkAqua];
    if ([args containsObject:@"--light"]) NSApp.appearance = [NSAppearance appearanceNamed:NSAppearanceNameAqua];
    self.openBrowser = ^BOOL(NSURL *url) { return [NSWorkspace.sharedWorkspace openURL:url]; };
    self.buyURL = defaultRedeemURL;
    self.redeemURL = defaultRedeemURL;
    self.window = [[NSWindow alloc] initWithContentRect:NSMakeRect(0, 0, 520, 448)
        styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable | NSWindowStyleMaskMiniaturizable | NSWindowStyleMaskFullSizeContentView
        backing:NSBackingStoreBuffered defer:NO];
    self.window.title = @"AIBJ Connect";
    self.window.titlebarAppearsTransparent = YES;
    self.window.titleVisibility = NSWindowTitleHidden;
    self.window.movableByWindowBackground = YES;
    self.window.delegate = self;
    self.launchedBundle = fileNumber([self appPath]);
    Backdrop *root = [[Backdrop alloc] initWithFrame:NSMakeRect(0, 0, 520, 448)];
    self.window.contentView = root;

    // Header: brand, helper version and gateway.
    NSImageView *logo = [NSImageView imageViewWithImage:NSApp.applicationIconImage];
    logo.frame = NSMakeRect(22, 362, 44, 44);
    [root addSubview:logo];
    NSTextField *title = label(@"AIBJ Connect", [NSFont systemFontOfSize:20 weight:NSFontWeightSemibold], NSColor.labelColor, NSMakeRect(74, 384, 160, 26));
    [title sizeToFit];
    [root addSubview:title];
    NSString *version = [NSBundle.mainBundle objectForInfoDictionaryKey:@"CFBundleShortVersionString"];
    NSString *versionText = [version isKindOfClass:NSString.class] && version.length ? [@"v" stringByAppendingString:version] : @"开发版";
    NSTextField *versionLabel = label(versionText, [NSFont monospacedSystemFontOfSize:11 weight:NSFontWeightMedium], accentColor(), NSZeroRect);
    [versionLabel sizeToFit];
    Panel *versionPill = panel(NSMakeRect(NSMaxX(title.frame) + 8, NSMidY(title.frame) - 9, NSWidth(versionLabel.frame) + 14, 18), 9, accentTint(0.10), accentTint(0.40));
    versionLabel.frameOrigin = NSMakePoint(7, (18 - NSHeight(versionLabel.frame)) / 2);
    [versionPill addSubview:versionLabel];
    [root addSubview:versionPill];
    [root addSubview:label(@"AI 上手助手 · 一键接好 Codex 与 Claude", [NSFont systemFontOfSize:12], NSColor.secondaryLabelColor, NSMakeRect(74, 364, 300, 17))];
    NSTextField *endpoint = label(@"网关   z.aibj.me", [NSFont monospacedSystemFontOfSize:11 weight:NSFontWeightRegular], NSColor.secondaryLabelColor, NSZeroRect);
    [endpoint sizeToFit];
    Panel *gateway = panel(NSMakeRect(498 - NSWidth(endpoint.frame) - 30, 386, NSWidth(endpoint.frame) + 30, 22), 11, cardColor(), borderColor());
    [gateway addSubview:panel(NSMakeRect(10, 7, 8, 8), 4, NSColor.systemGreenColor, nil)];
    endpoint.frameOrigin = NSMakePoint(22, (22 - NSHeight(endpoint.frame)) / 2);
    [gateway addSubview:endpoint];
    [root addSubview:gateway];

    // Account: balance, usage records, refresh, buy and redeem.
    Panel *accountCard = panel(NSMakeRect(20, 252, 480, 98), 12, cardColor(), accentTint(0.45));
    [root addSubview:accountCard];
    self.balanceCaption = label(@"账户", [NSFont systemFontOfSize:11 weight:NSFontWeightMedium], NSColor.secondaryLabelColor, NSMakeRect(16, 68, 180, 16));
    self.accountNote = label(@"", [NSFont systemFontOfSize:12], NSColor.secondaryLabelColor, NSMakeRect(200, 68, 264, 16));
    self.accountNote.alignment = NSTextAlignmentRight;
    self.balanceValue = label(@"", [NSFont monospacedDigitSystemFontOfSize:26 weight:NSFontWeightSemibold], accentColor(), NSMakeRect(16, 18, 120, 36));
    self.usageButton = [self iconButton:@"clock.arrow.circlepath" tip:@"使用记录" tag:3];
    self.refreshButton = [self iconButton:@"arrow.clockwise" tip:@"刷新余额" tag:0];
    NSButton *buy = [self pushButton:@"购买兑换码" action:@selector(openAccount:) tag:1 frame:NSMakeRect(246, 20, 106, 32)];
    NSButton *account = [self pushButton:@"兑换充值" action:@selector(openAccount:) tag:2 frame:NSMakeRect(358, 20, 106, 32)];
    for (NSView *v in @[self.balanceCaption, self.accountNote, self.balanceValue, self.usageButton, self.refreshButton, buy, account]) [accountCard addSubview:v];
    [self showAccount:@{}];

    // One card per desktop app.
    NSArray *apps = @[@[@"Codex", @"ChatGPT 桌面版"], @[@"Claude", @"Claude 桌面版"]];
    NSArray *labels = @[@"安装并配置", @"测试连接", @"恢复配置"];
    NSMutableArray<NSView *> *cards = [NSMutableArray arrayWithObject:accountCard];
    for (NSInteger row = 0; row < 2; row++) {
        Panel *card = panel(NSMakeRect(20, 154 - 94 * row, 480, 86), 12, cardColor(), borderColor());
        NSMutableAttributedString *heading = [[NSMutableAttributedString alloc] initWithString:apps[row][0]
            attributes:@{NSFontAttributeName: [NSFont systemFontOfSize:14 weight:NSFontWeightSemibold], NSForegroundColorAttributeName: NSColor.labelColor}];
        [heading appendAttributedString:[[NSAttributedString alloc] initWithString:[@"   " stringByAppendingString:apps[row][1]]
            attributes:@{NSFontAttributeName: [NSFont systemFontOfSize:12], NSForegroundColorAttributeName: NSColor.secondaryLabelColor}]];
        NSTextField *headingLabel = label(@"", [NSFont systemFontOfSize:14], NSColor.labelColor, NSMakeRect(16, 56, 300, 20));
        headingLabel.attributedStringValue = heading;
        [card addSubview:headingLabel];
        [card addSubview:panel(NSMakeRect(452, 62, 12, 3), 1.5, accentTint(0.8), nil)];
        for (NSInteger i = 0; i < 3; i++) {
            NSButton *button = [self pushButton:labels[i] action:@selector(runAction:) tag:row * 3 + i frame:NSMakeRect(12 + 152 * i, 12, 150, 34)];
            if (i == 0) button.bezelColor = buttonColor();
            if (row == 0 && i == 0) button.keyEquivalent = @"\r";
            [card addSubview:button];
        }
        [root addSubview:card];
        [cards addObject:card];
    }
    self.status = [NSTextField wrappingLabelWithString:@"安装、测试和恢复操作将在系统终端中进行。Claude 可选 AIBJ 镜像下载。"];
    self.status.font = [NSFont systemFontOfSize:12];
    self.status.textColor = NSColor.secondaryLabelColor;
    self.status.frame = NSMakeRect(24, 12, 472, 34);
    [root addSubview:self.status];
    self.progress = [[NSProgressIndicator alloc] initWithFrame:NSMakeRect(24, 4, 472, 6)];
    self.progress.style = NSProgressIndicatorStyleBar;
    self.progress.controlSize = NSControlSizeSmall;
    self.progress.indeterminate = NO;
    self.progress.minValue = 0;
    self.progress.maxValue = 100;
    self.progress.hidden = YES;
    [root addSubview:self.progress];
    [self.window center];
    [self.window makeKeyAndOrderFront:nil];
    [NSApp activateIgnoringOtherApps:YES];
    if ([args containsObject:@"--self-test"]) {
        __block NSURL *opened = nil;
        self.openBrowser = ^BOOL(NSURL *url) { opened = url; return YES; };
        [account performClick:nil];
        if (![opened.absoluteString isEqualToString:@"https://z.aibj.me/redeem"] ||
            ![endpoint.stringValue isEqualToString:[@"网关   " stringByAppendingString:opened.host]]) exit(4);
        [self.usageButton performClick:nil];
        if (![opened.absoluteString isEqualToString:@"https://z.aibj.me/usage"]) exit(4);
        [self showAccount:@{@"connected": @YES, @"email": @"ab***@qq.com", @"has_amount": @YES, @"label": @"钱包余额", @"balance": @1.5}];
        if (![self.balanceValue.stringValue isEqualToString:@"$1.50"] || ![self.balanceCaption.stringValue isEqualToString:@"钱包余额"] ||
            ![self.accountNote.stringValue isEqualToString:@"ab***@qq.com"]) exit(4);
        if (![safeURL(@"javascript:alert(1)") isEqualToString:defaultRedeemURL]) exit(4);
        if (![versionText hasPrefix:@"v"] || versionLabel.fittingSize.width > NSWidth(versionLabel.frame) + 1) exit(4);
        // Update progress reaches the status line and the bar; errors do not.
        NSInteger percent;
        NSString *text;
        if (parseProgress(@"更新包校验失败", &percent, &text) || parseProgress(@"101\tx", &percent, &text)) exit(6);
        self.applying = YES;
        [self showProgressLine:@"37\t正在下载 v9.9.9… 37%"];
        BOOL shown = [self.status.stringValue isEqualToString:@"正在下载 v9.9.9… 37%"] && self.progress.doubleValue == 37 && !self.progress.hidden;
        self.applying = NO;
        self.progress.hidden = YES;
        if (!shown || ![self windowShouldClose:self.window] || !self.launchedBundle || [self launcherReplaced]) exit(6);
        // Nothing may overlap, spill out of its card, or truncate its title.
        NSMutableArray<NSView *> *groups = [NSMutableArray arrayWithObject:root];
        [groups addObjectsFromArray:cards];
        for (NSView *group in groups) {
            for (NSView *a in group.subviews) {
                if (!NSContainsRect(group.bounds, a.frame)) exit(4);
                if ([a isKindOfClass:NSButton.class] && ((NSButton *)a).bordered && a.fittingSize.width > NSWidth(a.frame)) exit(4);
                for (NSView *b in group.subviews) {
                    if (a != b && NSIntersectsRect(a.frame, b.frame)) exit(4);
                }
            }
        }
        for (NSString *name in @[@"connect", @"test", @"undo", @"claude-desktop-connect", @"claude-desktop-test", @"claude-desktop-undo", @"install-macos"]) {
            NSURL *script = [NSBundle.mainBundle URLForResource:name withExtension:@"command"];
            if (!script || ![NSFileManager.defaultManager isExecutableFileAtPath:script.path]) exit(2);
        }
        NSView *capture = nil;
        if ([args containsObject:@"--emit-dock-icon"]) capture = NSApp.dockTile.contentView;
        if ([args containsObject:@"--emit-window"]) capture = root;
        if (capture) {
            NSBitmapImageRep *rep = [capture bitmapImageRepForCachingDisplayInRect:capture.bounds];
            if (!rep) exit(5);
            [capture cacheDisplayInRect:capture.bounds toBitmapImageRep:rep];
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
