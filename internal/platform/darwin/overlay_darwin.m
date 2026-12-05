#import <Cocoa/Cocoa.h>
#import <QuartzCore/QuartzCore.h>
#import "bridge_darwin.h"

@interface GTOverlayRenderItem : NSObject
@property (nonatomic, copy) NSString *text;
@property (nonatomic, assign) NSRect rect;
@property (nonatomic, strong) NSColor *bgColor;
@property (nonatomic, strong) NSColor *fgColor;
@property (nonatomic, assign) BOOL isDarkBg;
@end

@implementation GTOverlayRenderItem
@end

// Non-activating topmost panel that stays above fullscreen games and never steals focus.
@interface GTOverlayPanel : NSPanel
@end

@implementation GTOverlayPanel
- (BOOL)canBecomeKeyWindow { return NO; }
- (BOOL)canBecomeMainWindow { return NO; }
@end

@interface GTOverlayView : NSView
@property (nonatomic, strong) NSArray<GTOverlayRenderItem *> *items;
@property (nonatomic, copy) NSString *bannerText;
@end

@implementation GTOverlayView

- (BOOL)isFlipped {
    return YES;
}

- (BOOL)isOpaque {
    return NO;
}

- (void)drawRect:(NSRect)dirtyRect {
    (void)dirtyRect;

    [[NSColor clearColor] set];
    NSRectFill(self.bounds);

    CGFloat viewW = self.bounds.size.width;
    CGFloat viewH = self.bounds.size.height;

    // 1. Draw in-place translated text blocks covering original text.
    for (GTOverlayRenderItem *item in self.items) {
        if (!item.text || item.text.length == 0) continue;

        CGFloat padX = 5.0;
        CGFloat padY = 3.0;
        NSRect box = NSMakeRect(
            MAX(2.0, item.rect.origin.x - padX),
            MAX(2.0, item.rect.origin.y - padY),
            MIN(viewW - 4.0, item.rect.size.width + padX * 2.0),
            MIN(viewH - 4.0, item.rect.size.height + padY * 2.0)
        );
        if (box.origin.x + box.size.width > viewW - 2.0) {
            box.size.width = MAX(20.0, viewW - 2.0 - box.origin.x);
        }

        CGFloat innerPadX = 4.0;
        CGFloat innerPadY = 2.0;
        CGFloat availW = MAX(16.0, box.size.width - innerPadX * 2.0);
        CGFloat availH = MAX(14.0, box.size.height - innerPadY * 2.0);

        NSMutableParagraphStyle *para = [[NSMutableParagraphStyle alloc] init];
        para.lineBreakMode = NSLineBreakByWordWrapping;
        para.alignment = NSTextAlignmentLeft;
        para.lineSpacing = 1.5;

        // Auto-fit font size so translated text fits cleanly inside the original text region.
        CGFloat fontSize = MIN(MAX(item.rect.size.height * 0.68, 12.0), 26.0);
        NSDictionary *attrs = nil;
        NSRect measured = NSZeroRect;

        for (CGFloat sz = fontSize; sz >= 10.0; sz -= 1.0) {
            NSFont *font = [NSFont systemFontOfSize:sz weight:NSFontWeightMedium];
            attrs = @{
                NSFontAttributeName: font,
                NSForegroundColorAttributeName: item.fgColor,
                NSParagraphStyleAttributeName: para
            };
            measured = [item.text boundingRectWithSize:NSMakeSize(availW, CGFLOAT_MAX)
                                               options:(NSStringDrawingUsesLineFragmentOrigin | NSStringDrawingUsesFontLeading)
                                            attributes:attrs];
            if (measured.size.height <= availH + 2.0) {
                break;
            }
        }

        // If translation is still slightly taller than original box at 10pt, expand box gracefully.
        CGFloat neededH = ceil(measured.size.height) + innerPadY * 2.0;
        if (neededH > box.size.height) {
            CGFloat expandedH = MIN(neededH, box.size.height + 36.0);
            if (box.origin.y + expandedH <= viewH - 2.0) {
                box.size.height = expandedH;
            }
        }

        NSBezierPath *pill = [NSBezierPath bezierPathWithRoundedRect:box xRadius:5.0 yRadius:5.0];
        [item.bgColor setFill];
        [pill fill];

        NSColor *borderColor = item.isDarkBg
            ? [NSColor colorWithWhite:1.0 alpha:0.16]
            : [NSColor colorWithWhite:0.0 alpha:0.16];
        [borderColor setStroke];
        pill.lineWidth = 1.0;
        [pill stroke];

        // Vertically center the translated text inside the box.
        CGFloat textY = box.origin.y + MAX(innerPadY, (box.size.height - measured.size.height) * 0.5);
        NSRect textRect = NSMakeRect(
            box.origin.x + innerPadX,
            textY,
            availW,
            MAX(measured.size.height + 2.0, box.size.height - innerPadY * 2.0)
        );
        [item.text drawWithRect:textRect
                        options:(NSStringDrawingUsesLineFragmentOrigin | NSStringDrawingUsesFontLeading)
                     attributes:attrs];
    }

    // 2. Draw compact top-center status banner (multi-line safe).
    if (self.bannerText && self.bannerText.length > 0) {
        NSFont *bFont = [NSFont systemFontOfSize:13.0 weight:NSFontWeightSemibold];
        NSMutableParagraphStyle *bPara = [[NSMutableParagraphStyle alloc] init];
        bPara.alignment = NSTextAlignmentCenter;
        bPara.lineBreakMode = NSLineBreakByWordWrapping;
        NSDictionary *bAttrs = @{
            NSFontAttributeName: bFont,
            NSForegroundColorAttributeName: [NSColor colorWithWhite:0.97 alpha:1.0],
            NSParagraphStyleAttributeName: bPara
        };
        CGFloat padX = 16.0;
        CGFloat padY = 8.0;
        CGFloat maxTextW = MAX(120.0, viewW - 80.0 - padX * 2.0);
        NSRect bBounds = [self.bannerText boundingRectWithSize:NSMakeSize(maxTextW, 140.0)
                                                       options:(NSStringDrawingUsesLineFragmentOrigin | NSStringDrawingUsesFontLeading)
                                                    attributes:bAttrs];
        CGFloat pillW = ceil(bBounds.size.width) + padX * 2.0;
        CGFloat pillH = ceil(bBounds.size.height) + padY * 2.0;
        NSRect bRect = NSMakeRect((viewW - pillW) * 0.5, 18.0, pillW, pillH);

        CGFloat radius = MIN(pillH * 0.5, 14.0);
        NSBezierPath *bPath = [NSBezierPath bezierPathWithRoundedRect:bRect xRadius:radius yRadius:radius];
        [[NSColor colorWithRed:0.07 green:0.08 blue:0.11 alpha:0.90] setFill];
        [bPath fill];
        [[NSColor colorWithWhite:1.0 alpha:0.22] setStroke];
        bPath.lineWidth = 1.0;
        [bPath stroke];

        NSRect bTextRect = NSMakeRect(
            bRect.origin.x + padX,
            bRect.origin.y + padY,
            ceil(bBounds.size.width) + 1.0,
            ceil(bBounds.size.height) + 1.0
        );
        [self.bannerText drawWithRect:bTextRect
                              options:(NSStringDrawingUsesLineFragmentOrigin | NSStringDrawingUsesFontLeading)
                           attributes:bAttrs];
    }
}

@end

static GTOverlayPanel *gPanel = nil;
static GTOverlayView *gView = nil;

static void ensureOverlayCreated(GTDisplayInfo display) {
    NSRect frame = NSMakeRect(display.frame_x, display.frame_y, display.width, display.height);
    if (!gPanel) {
        gPanel = [[GTOverlayPanel alloc]
            initWithContentRect:frame
                      styleMask:(NSWindowStyleMaskBorderless | NSWindowStyleMaskNonactivatingPanel)
                        backing:NSBackingStoreBuffered
                          defer:NO];

        // Appear over fullscreen Spaces and games without ever stealing keyboard or mouse focus.
        [gPanel setLevel:NSScreenSaverWindowLevel];
        [gPanel setCollectionBehavior:(
            NSWindowCollectionBehaviorCanJoinAllSpaces |
            NSWindowCollectionBehaviorFullScreenAuxiliary |
            NSWindowCollectionBehaviorStationary |
            NSWindowCollectionBehaviorIgnoresCycle
        )];
        [gPanel setOpaque:NO];
        [gPanel setBackgroundColor:[NSColor clearColor]];
        [gPanel setHasShadow:NO];
        [gPanel setIgnoresMouseEvents:YES];
        [gPanel setSharingType:NSWindowSharingNone];
        [gPanel setHidesOnDeactivate:NO];
        [gPanel setCanHide:NO];
        [gPanel setReleasedWhenClosed:NO];

        gView = [[GTOverlayView alloc] initWithFrame:NSMakeRect(0, 0, display.width, display.height)];
        gView.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
        [gPanel setContentView:gView];
    } else {
        [gPanel setFrame:frame display:NO];
        [gView setFrame:NSMakeRect(0, 0, display.width, display.height)];
    }
}

void gt_overlay_show_status(GTDisplayInfo display, const char *message) {
    NSString *msg = message ? [NSString stringWithUTF8String:message] : @"";
    dispatch_async(dispatch_get_main_queue(), ^{
        ensureOverlayCreated(display);
        gView.items = @[];
        gView.bannerText = msg;
        [gView setNeedsDisplay:YES];
        [gPanel orderFrontRegardless];
    });
}

void gt_overlay_show_items(GTDisplayInfo display, const GTOverlayItem *items, int count, const char *banner) {
    NSMutableArray<GTOverlayRenderItem *> *arr = [NSMutableArray arrayWithCapacity:(NSUInteger)MAX(0, count)];
    for (int i = 0; i < count; i++) {
        const GTOverlayItem *src = &items[i];
        if (!src->text) continue;
        GTOverlayRenderItem *it = [[GTOverlayRenderItem alloc] init];
        it.text = [NSString stringWithUTF8String:src->text];
        it.rect = NSMakeRect(src->x, src->y, src->w, src->h);
        it.bgColor = [NSColor colorWithRed:(src->bg_r / 255.0)
                                     green:(src->bg_g / 255.0)
                                      blue:(src->bg_b / 255.0)
                                     alpha:(src->bg_a / 255.0)];
        it.fgColor = [NSColor colorWithRed:(src->fg_r / 255.0)
                                     green:(src->fg_g / 255.0)
                                      blue:(src->fg_b / 255.0)
                                     alpha:(src->fg_a / 255.0)];
        double luma = 0.299 * src->bg_r + 0.587 * src->bg_g + 0.114 * src->bg_b;
        it.isDarkBg = (luma <= 155.0);
        [arr addObject:it];
    }
    NSString *bannerStr = banner ? [NSString stringWithUTF8String:banner] : @"";

    dispatch_async(dispatch_get_main_queue(), ^{
        ensureOverlayCreated(display);
        gView.items = arr;
        gView.bannerText = bannerStr;
        [gView setNeedsDisplay:YES];
        [gPanel orderFrontRegardless];
    });
}

void gt_overlay_hide(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (gPanel) {
            [gPanel orderOut:nil];
        }
        if (gView) {
            gView.items = @[];
            gView.bannerText = @"";
        }
    });
}
