#ifndef BRIDGE_DARWIN_H
#define BRIDGE_DARWIN_H

#include <stdint.h>
#include <stdbool.h>

typedef struct {
    uint32_t display_id;
    double frame_x;
    double frame_y;
    double width;
    double height;
    double scale;
} GTDisplayInfo;

typedef struct {
    char *text;
    double x;
    double y;
    double w;
    double h;
    float confidence;
    uint8_t bg_r;
    uint8_t bg_g;
    uint8_t bg_b;
} GTOCRBox;

typedef struct {
    GTDisplayInfo display;
    GTOCRBox *boxes;
    int count;
    char *error_msg;
} GTCaptureOCRResult;

typedef struct {
    const char *text;
    double x;
    double y;
    double w;
    double h;
    uint8_t bg_r;
    uint8_t bg_g;
    uint8_t bg_b;
    uint8_t bg_a;
    uint8_t fg_r;
    uint8_t fg_g;
    uint8_t fg_b;
    uint8_t fg_a;
} GTOverlayItem;

// App lifecycle & menu bar (app_darwin.m)
void gt_app_init(const char *initial_src, const char *initial_dst, int initial_hotkey, const char *version_label);
void gt_app_run(void);
void gt_app_quit(void);
void gt_app_set_status(const char *status_text);
void gt_app_set_hotkey_menu(int hotkey_mode);

// Global hotkey hook (hotkey_darwin.m)
bool gt_hotkey_start(int hotkey_mode);
void gt_hotkey_set_mode(int hotkey_mode);
bool gt_hotkey_is_active(void);

// ScreenCaptureKit + Apple Vision OCR (capture_ocr_darwin.m)
GTDisplayInfo gt_get_active_display(void);
GTCaptureOCRResult gt_capture_and_ocr(const char *source_lang, int pixel_font_mode);
GTCaptureOCRResult gt_ocr_image_file(const char *path, const char *source_lang);
void gt_free_capture_ocr_result(GTCaptureOCRResult *res);

// Fullscreen non-activating NSPanel overlay (overlay_darwin.m)
void gt_overlay_show_status(GTDisplayInfo display, const char *message);
void gt_overlay_show_items(GTDisplayInfo display, const GTOverlayItem *items, int count, const char *banner);
void gt_overlay_hide(void);

// Callbacks implemented in Go (bridge_darwin.go)
extern void goOnHotkeyDown(void);
extern void goOnHotkeyUp(void);
extern void goOnSourceLangChanged(char *code);
extern void goOnTargetLangChanged(char *code);
extern void goOnHotkeyChanged(int mode);
extern void goOnPixelFontModeChanged(int enabled);
extern void goOnTestScan(void);
extern void goOnCheckUpdate(void);
extern void goOnQuit(void);
extern void goOnHotkeyPermissionState(int active);

#endif
