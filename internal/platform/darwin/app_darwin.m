#import <Cocoa/Cocoa.h>
#import <ApplicationServices/ApplicationServices.h>
#import "bridge_darwin.h"

@interface GTAppDelegate : NSObject <NSApplicationDelegate>
@property (nonatomic, strong) NSStatusItem *statusItem;
@property (nonatomic, strong) NSMenuItem *statusMenuItem;
@property (nonatomic, strong) NSMenu *sourceMenu;
@property (nonatomic, strong) NSMenu *targetMenu;
@property (nonatomic, strong) NSMenu *hotkeyMenu;
@property (nonatomic, copy) NSString *currentSrc;
@property (nonatomic, copy) NSString *currentDst;
@property (nonatomic, copy) NSString *versionLabel;
@property (nonatomic, assign) int currentHotkeyMode;
@property (nonatomic, assign) BOOL pixelFontMode;
@end

static GTAppDelegate *gDelegate = nil;

@implementation GTAppDelegate

- (void)setupMenuBar {
    self.statusItem = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];
    if (@available(macOS 11.0, *)) {
        NSImage *img = [NSImage imageWithSystemSymbolName:@"translate" accessibilityDescription:@"GameTranslator"];
        if (img) {
            [img setTemplate:YES];
            self.statusItem.button.image = img;
        } else {
            self.statusItem.button.title = @"譯";
        }
    } else {
        self.statusItem.button.title = @"譯";
    }
    self.statusItem.button.toolTip = @"GameTranslator 離線全螢幕翻譯";

    NSMenu *menu = [[NSMenu alloc] initWithTitle:@"GameTranslator"];

    self.statusMenuItem = [[NSMenuItem alloc] initWithTitle:@"啟動中..." action:nil keyEquivalent:@""];
    self.statusMenuItem.enabled = NO;
    [menu addItem:self.statusMenuItem];
    [menu addItem:[NSMenuItem separatorItem]];

    // Source language submenu
    NSMenuItem *srcRoot = [[NSMenuItem alloc] initWithTitle:@"來源語言" action:nil keyEquivalent:@""];
    self.sourceMenu = [[NSMenu alloc] initWithTitle:@"來源語言"];
    NSArray<NSArray<NSString *> *> *srcLangs = @[
        @[@"auto",    @"自動偵測 (Auto)"],
        @[@"en",      @"英文 (English)"],
        @[@"ja",      @"日文 (日本語)"],
        @[@"ko",      @"韓文 (한국어)"],
        @[@"zh-Hans", @"簡體中文"],
        @[@"zh-Hant", @"繁體中文"],
        @[@"fr",      @"法文 (Français)"],
        @[@"de",      @"德文 (Deutsch)"],
        @[@"es",      @"西班牙文 (Español)"]
    ];
    for (NSArray<NSString *> *pair in srcLangs) {
        NSMenuItem *item = [[NSMenuItem alloc] initWithTitle:pair[1]
                                                      action:@selector(selectSourceLang:)
                                               keyEquivalent:@""];
        item.target = self;
        item.representedObject = pair[0];
        item.state = [pair[0] isEqualToString:self.currentSrc] ? NSControlStateValueOn : NSControlStateValueOff;
        [self.sourceMenu addItem:item];
    }
    srcRoot.submenu = self.sourceMenu;
    [menu addItem:srcRoot];

    // Target language submenu
    NSMenuItem *dstRoot = [[NSMenuItem alloc] initWithTitle:@"目標語言" action:nil keyEquivalent:@""];
    self.targetMenu = [[NSMenu alloc] initWithTitle:@"目標語言"];
    NSArray<NSArray<NSString *> *> *dstLangs = @[
        @[@"zh-Hant", @"繁體中文"],
        @[@"zh-Hans", @"簡體中文"],
        @[@"en",      @"英文 (English)"],
        @[@"ja",      @"日文 (日本語)"],
        @[@"ko",      @"韓文 (한국어)"]
    ];
    for (NSArray<NSString *> *pair in dstLangs) {
        NSMenuItem *item = [[NSMenuItem alloc] initWithTitle:pair[1]
                                                      action:@selector(selectTargetLang:)
                                               keyEquivalent:@""];
        item.target = self;
        item.representedObject = pair[0];
        item.state = [pair[0] isEqualToString:self.currentDst] ? NSControlStateValueOn : NSControlStateValueOff;
        [self.targetMenu addItem:item];
    }
    dstRoot.submenu = self.targetMenu;
    [menu addItem:dstRoot];

    // Trigger key submenu
    NSMenuItem *hkRoot = [[NSMenuItem alloc] initWithTitle:@"按住觸發熱鍵" action:nil keyEquivalent:@""];
    self.hotkeyMenu = [[NSMenu alloc] initWithTitle:@"按住觸發熱鍵"];
    NSArray<NSArray *> *hotkeys = @[
        @[@0, @"右 Ctrl（預設）"],
        @[@1, @"右 Option (⌥)（MacBook 推薦）"],
        @[@2, @"右 Command (⌘)"]
    ];
    for (NSArray *pair in hotkeys) {
        int mode = [pair[0] intValue];
        NSMenuItem *item = [[NSMenuItem alloc] initWithTitle:pair[1]
                                                      action:@selector(selectHotkey:)
                                               keyEquivalent:@""];
        item.target = self;
        item.tag = mode;
        item.state = (mode == self.currentHotkeyMode) ? NSControlStateValueOn : NSControlStateValueOff;
        [self.hotkeyMenu addItem:item];
    }
    hkRoot.submenu = self.hotkeyMenu;
    [menu addItem:hkRoot];

    NSMenuItem *pixelItem = [[NSMenuItem alloc] initWithTitle:@"像素字體強化（Minecraft 等）"
                                                       action:@selector(togglePixelFontMode:)
                                                keyEquivalent:@""];
    pixelItem.target = self;
    pixelItem.state = self.pixelFontMode ? NSControlStateValueOn : NSControlStateValueOff;
    [menu addItem:pixelItem];

    [menu addItem:[NSMenuItem separatorItem]];

    // Quick test action
    NSMenuItem *testItem = [[NSMenuItem alloc] initWithTitle:@"立即測試掃描（顯示 4 秒）"
                                                      action:@selector(triggerTestScan:)
                                               keyEquivalent:@""];
    testItem.target = self;
    [menu addItem:testItem];

    NSString *updateTitle = [NSString stringWithFormat:@"檢查更新（目前：%@）", self.versionLabel ?: @"dev"];
    NSMenuItem *updateItem = [[NSMenuItem alloc] initWithTitle:updateTitle
                                                        action:@selector(triggerCheckUpdate:)
                                                 keyEquivalent:@""];
    updateItem.target = self;
    [menu addItem:updateItem];

    // System Settings & Permissions submenu
    NSMenuItem *permRoot = [[NSMenuItem alloc] initWithTitle:@"權限與系統離線語言包" action:nil keyEquivalent:@""];
    NSMenu *permMenu = [[NSMenu alloc] initWithTitle:@"權限與系統離線語言包"];

    NSMenuItem *openScreen = [[NSMenuItem alloc] initWithTitle:@"開啟「螢幕錄製」權限設定..."
                                                        action:@selector(openScreenRecordingSettings:)
                                                 keyEquivalent:@""];
    openScreen.target = self;
    [permMenu addItem:openScreen];

    NSMenuItem *openInput = [[NSMenuItem alloc] initWithTitle:@"開啟「輸入監控」權限設定..."
                                                       action:@selector(openInputMonitoringSettings:)
                                                keyEquivalent:@""];
    openInput.target = self;
    [permMenu addItem:openInput];

    NSMenuItem *openAX = [[NSMenuItem alloc] initWithTitle:@"開啟「輔助使用」權限設定..."
                                                    action:@selector(openAccessibilitySettings:)
                                             keyEquivalent:@""];
    openAX.target = self;
    [permMenu addItem:openAX];

    [permMenu addItem:[NSMenuItem separatorItem]];

    NSMenuItem *openLang = [[NSMenuItem alloc] initWithTitle:@"開啟「翻譯語言包」下載設定..."
                                                      action:@selector(openLanguageSettings:)
                                               keyEquivalent:@""];
    openLang.target = self;
    [permMenu addItem:openLang];

    permRoot.submenu = permMenu;
    [menu addItem:permRoot];

    [menu addItem:[NSMenuItem separatorItem]];

    NSMenuItem *quitItem = [[NSMenuItem alloc] initWithTitle:@"結束 GameTranslator"
                                                      action:@selector(quitApp:)
                                               keyEquivalent:@"q"];
    quitItem.target = self;
    [menu addItem:quitItem];

    self.statusItem.menu = menu;
}

- (void)selectSourceLang:(NSMenuItem *)sender {
    NSString *code = sender.representedObject;
    self.currentSrc = code;
    for (NSMenuItem *it in self.sourceMenu.itemArray) {
        it.state = [it.representedObject isEqualToString:code] ? NSControlStateValueOn : NSControlStateValueOff;
    }
    goOnSourceLangChanged((char *)code.UTF8String);
}

- (void)selectTargetLang:(NSMenuItem *)sender {
    NSString *code = sender.representedObject;
    self.currentDst = code;
    for (NSMenuItem *it in self.targetMenu.itemArray) {
        it.state = [it.representedObject isEqualToString:code] ? NSControlStateValueOn : NSControlStateValueOff;
    }
    goOnTargetLangChanged((char *)code.UTF8String);
}

- (void)selectHotkey:(NSMenuItem *)sender {
    int mode = (int)sender.tag;
    self.currentHotkeyMode = mode;
    for (NSMenuItem *it in self.hotkeyMenu.itemArray) {
        it.state = (it.tag == mode) ? NSControlStateValueOn : NSControlStateValueOff;
    }
    gt_hotkey_set_mode(mode);
    goOnHotkeyChanged(mode);
}

- (void)togglePixelFontMode:(NSMenuItem *)sender {
    self.pixelFontMode = !self.pixelFontMode;
    sender.state = self.pixelFontMode ? NSControlStateValueOn : NSControlStateValueOff;
    goOnPixelFontModeChanged(self.pixelFontMode ? 1 : 0);
}

- (void)triggerTestScan:(id)sender {
    goOnTestScan();
}

- (void)triggerCheckUpdate:(id)sender {
    goOnCheckUpdate();
}

- (void)openURLString:(NSString *)urlStr {
    NSURL *url = [NSURL URLWithString:urlStr];
    if (url) {
        [[NSWorkspace sharedWorkspace] openURL:url];
    }
}

- (void)openScreenRecordingSettings:(id)sender {
    CGRequestScreenCaptureAccess();
    [self openURLString:@"x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture"];
}

- (void)openInputMonitoringSettings:(id)sender {
    CGRequestListenEventAccess();
    [self openURLString:@"x-apple.systempreferences:com.apple.preference.security?Privacy_ListenEvent"];
}

- (void)openAccessibilitySettings:(id)sender {
    NSDictionary *opts = @{(__bridge id)kAXTrustedCheckOptionPrompt: @YES};
    AXIsProcessTrustedWithOptions((__bridge CFDictionaryRef)opts);
    [self openURLString:@"x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"];
}

- (void)openLanguageSettings:(id)sender {
    [self openURLString:@"x-apple.systempreferences:com.apple.Localization-Settings.extension"];
}

- (void)quitApp:(id)sender {
    goOnQuit();
    [NSApp terminate:nil];
}

- (void)applicationDidFinishLaunching:(NSNotification *)notification {
    [self setupMenuBar];

    bool ok = gt_hotkey_start(self.currentHotkeyMode);
    if (ok) {
        self.statusMenuItem.title = @"就緒｜按住熱鍵原位翻譯";
    } else {
        self.statusMenuItem.title = @"需要「輸入監控 / 輔助使用」權限";
    }
}

@end

void gt_app_init(const char *initial_src, const char *initial_dst, int initial_hotkey, const char *version_label) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        // Accessory policy keeps the app out of the Dock so it never steals fullscreen game spaces.
        [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];

        gDelegate = [[GTAppDelegate alloc] init];
        gDelegate.currentSrc = initial_src ? [NSString stringWithUTF8String:initial_src] : @"en";
        gDelegate.currentDst = initial_dst ? [NSString stringWithUTF8String:initial_dst] : @"zh-Hant";
        gDelegate.versionLabel = version_label ? [NSString stringWithUTF8String:version_label] : @"dev";
        gDelegate.currentHotkeyMode = initial_hotkey;
        [NSApp setDelegate:gDelegate];
    }
}

void gt_app_run(void) {
    @autoreleasepool {
        [NSApp run];
    }
}

void gt_app_quit(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        [NSApp terminate:nil];
    });
}

void gt_app_set_status(const char *status_text) {
    if (!status_text) return;
    NSString *msg = [NSString stringWithUTF8String:status_text];
    dispatch_async(dispatch_get_main_queue(), ^{
        if (gDelegate && gDelegate.statusMenuItem) {
            gDelegate.statusMenuItem.title = msg;
        }
    });
}

void gt_app_set_hotkey_menu(int hotkey_mode) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (!gDelegate || !gDelegate.hotkeyMenu) return;
        gDelegate.currentHotkeyMode = hotkey_mode;
        for (NSMenuItem *it in gDelegate.hotkeyMenu.itemArray) {
            it.state = (it.tag == hotkey_mode) ? NSControlStateValueOn : NSControlStateValueOff;
        }
    });
}
