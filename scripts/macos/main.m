#import <Cocoa/Cocoa.h>

@interface Launcher : NSObject <NSApplicationDelegate>
@property(strong) NSWindow *window;
@property(strong) NSTextField *status;
@property(copy) BOOL (^openBrowser)(NSURL *);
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

- (void)openAccount:(NSButton *)sender {
    NSURL *url = [NSURL URLWithString:@"https://z.aibj.me/redeem"];
    self.status.stringValue = self.openBrowser(url) ? @"已在浏览器中打开账户与额度。"
        : [@"请在浏览器中打开 " stringByAppendingString:url.absoluteString];
}

- (void)runAction:(NSButton *)sender {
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
    self.window = [[NSWindow alloc] initWithContentRect:NSMakeRect(0, 0, 500, 300)
        styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable | NSWindowStyleMaskMiniaturizable
        backing:NSBackingStoreBuffered defer:NO];
    self.window.title = @"AIBJ Connect";
    NSTextField *title = [NSTextField labelWithString:@"AIBJ Connect"];
    title.font = [NSFont boldSystemFontOfSize:23];
    title.frame = NSMakeRect(24, 243, 280, 33);
    [self.window.contentView addSubview:title];
    NSTextField *endpoint = [NSTextField labelWithString:@"网关   z.aibj.me"];
    endpoint.frame = NSMakeRect(24, 215, 280, 23);
    [self.window.contentView addSubview:endpoint];
    NSButton *account = [NSButton buttonWithTitle:@"账户与额度" target:self action:@selector(openAccount:)];
    account.frame = NSMakeRect(320, 223, 143, 34);
    [self.window.contentView addSubview:account];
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
