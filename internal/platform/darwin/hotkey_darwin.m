#import <Cocoa/Cocoa.h>
#import <ApplicationServices/ApplicationServices.h>
#import "bridge_darwin.h"

// macOS virtual keycodes for right-hand modifier keys
static const int64_t kGTKeyCodeRightControl = 0x3E; // 62
static const int64_t kGTKeyCodeRightOption  = 0x3D; // 61
static const int64_t kGTKeyCodeRightCommand = 0x36; // 54

static CFMachPortRef gEventTap = NULL;
static CFRunLoopSourceRef gRunLoopSource = NULL;
static NSTimer *gRetryTimer = nil;

static volatile int gHotkeyMode = 0; // 0 = Right Ctrl, 1 = Right Option, 2 = Right Cmd
static volatile bool gKeyIsDown = false;

static void getTargetKeyAndFlag(int mode, int64_t *outKeyCode, CGEventFlags *outFlagMask) {
    switch (mode) {
        case 1:
            *outKeyCode = kGTKeyCodeRightOption;
            *outFlagMask = kCGEventFlagMaskAlternate;
            break;
        case 2:
            *outKeyCode = kGTKeyCodeRightCommand;
            *outFlagMask = kCGEventFlagMaskCommand;
            break;
        default:
            *outKeyCode = kGTKeyCodeRightControl;
            *outFlagMask = kCGEventFlagMaskControl;
            break;
    }
}

static CGEventRef hotkeyEventCallback(CGEventTapProxy proxy, CGEventType type, CGEventRef event, void *userInfo) {
    (void)proxy;
    (void)userInfo;

    if (type == kCGEventTapDisabledByTimeout || type == kCGEventTapDisabledByUserInput) {
        if (gEventTap != NULL) {
            CGEventTapEnable(gEventTap, true);
        }
        return event;
    }

    if (type != kCGEventFlagsChanged) {
        return event;
    }

    int64_t keyCode = CGEventGetIntegerValueField(event, kCGKeyboardEventKeycode);
    CGEventFlags flags = CGEventGetFlags(event);

    int64_t targetKey = kGTKeyCodeRightControl;
    CGEventFlags targetMask = kCGEventFlagMaskControl;
    getTargetKeyAndFlag(gHotkeyMode, &targetKey, &targetMask);

    bool flagPressed = (flags & targetMask) != 0;

    if (keyCode == targetKey) {
        if (flagPressed && !gKeyIsDown) {
            gKeyIsDown = true;
            goOnHotkeyDown();
        } else if (!flagPressed && gKeyIsDown) {
            gKeyIsDown = false;
            goOnHotkeyUp();
        }
    } else if (gKeyIsDown && !flagPressed) {
        // Failsafe: if modifier flag was cleared externally, release cleanly so overlay never sticks.
        gKeyIsDown = false;
        goOnHotkeyUp();
    }

    return event;
}

static bool tryInstallEventTap(void) {
    if (gEventTap != NULL) {
        return true;
    }

    CGEventMask mask = CGEventMaskBit(kCGEventFlagsChanged);
    gEventTap = CGEventTapCreate(
        kCGSessionEventTap,
        kCGHeadInsertEventTap,
        kCGEventTapOptionListenOnly,
        mask,
        hotkeyEventCallback,
        NULL
    );

    if (gEventTap == NULL) {
        return false;
    }

    gRunLoopSource = CFMachPortCreateRunLoopSource(kCFAllocatorDefault, gEventTap, 0);
    CFRunLoopAddSource(CFRunLoopGetMain(), gRunLoopSource, kCFRunLoopCommonModes);
    CGEventTapEnable(gEventTap, true);
    return true;
}

bool gt_hotkey_start(int hotkey_mode) {
    gHotkeyMode = hotkey_mode;
    gKeyIsDown = false;

    if (tryInstallEventTap()) {
        goOnHotkeyPermissionState(1);
        return true;
    }

    goOnHotkeyPermissionState(0);

    // Retry every 2 seconds so granting permission takes effect automatically without restart.
    dispatch_async(dispatch_get_main_queue(), ^{
        if (gRetryTimer != nil) {
            return;
        }
        gRetryTimer = [NSTimer scheduledTimerWithTimeInterval:2.0
                                                      repeats:YES
                                                        block:^(NSTimer * _Nonnull timer) {
            if (tryInstallEventTap()) {
                [timer invalidate];
                gRetryTimer = nil;
                goOnHotkeyPermissionState(1);
            }
        }];
    });

    return false;
}

void gt_hotkey_set_mode(int hotkey_mode) {
    if (gKeyIsDown) {
        gKeyIsDown = false;
        goOnHotkeyUp();
    }
    gHotkeyMode = hotkey_mode;
}

bool gt_hotkey_is_active(void) {
    return gEventTap != NULL;
}
