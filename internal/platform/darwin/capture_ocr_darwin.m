#import <Cocoa/Cocoa.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>
#import <Vision/Vision.h>
#import <CoreGraphics/CoreGraphics.h>
#include <stdlib.h>
#include <stdio.h>
#include <string.h>
#include <math.h>
#include <unistd.h>
#include <sys/time.h>
#import "bridge_darwin.h"

static void gt_step_log(const char *msg) {
    FILE *f = fopen("/tmp/game-translator.log", "a");
    if (!f) return;
    struct timeval tv;
    gettimeofday(&tv, NULL);
    struct tm tm_buf;
    localtime_r(&tv.tv_sec, &tm_buf);
    fprintf(f, "%04d/%02d/%02d %02d:%02d:%02d.%03d [capture_ocr] %s\n",
            tm_buf.tm_year + 1900, tm_buf.tm_mon + 1, tm_buf.tm_mday,
            tm_buf.tm_hour, tm_buf.tm_min, tm_buf.tm_sec,
            (int)(tv.tv_usec / 1000), msg);
    fclose(f);
}

static char *gt_strdup_ns(NSString *s) {
    if (!s) return NULL;
    const char *utf8 = [s UTF8String];
    if (!utf8) return NULL;
    return strdup(utf8);
}

static GTDisplayInfo getActiveDisplayInfo(void) {
    __block GTDisplayInfo info = {0};

    void (^resolveBlock)(void) = ^{
        NSPoint mouseLoc = [NSEvent mouseLocation];
        NSScreen *target = nil;

        for (NSScreen *scr in [NSScreen screens]) {
            if (NSPointInRect(mouseLoc, scr.frame)) {
                target = scr;
                break;
            }
        }
        if (!target) {
            target = [NSScreen mainScreen] ?: [[NSScreen screens] firstObject];
        }
        if (target) {
            NSNumber *num = target.deviceDescription[@"NSScreenNumber"];
            info.display_id = num ? [num unsignedIntValue] : CGMainDisplayID();
            info.frame_x = target.frame.origin.x;
            info.frame_y = target.frame.origin.y;
            info.width   = target.frame.size.width;
            info.height  = target.frame.size.height;
            info.scale   = target.backingScaleFactor > 0 ? target.backingScaleFactor : 2.0;
        }
    };

    if ([NSThread isMainThread]) {
        resolveBlock();
    } else {
        dispatch_sync(dispatch_get_main_queue(), resolveBlock);
    }
    return info;
}

GTDisplayInfo gt_get_active_display(void) {
    @autoreleasepool {
        return getActiveDisplayInfo();
    }
}

static int compareUint8(const void *a, const void *b) {
    uint8_t va = *(const uint8_t *)a;
    uint8_t vb = *(const uint8_t *)b;
    return (int)va - (int)vb;
}

// Normalize any ScreenCaptureKit CGImage (which may be IOSurface/HDR/10-bit/P3/5K+)
// into a standard 8-bit sRGB RGBA8888 bitmap + CGImage for reliable, fast Vision OCR
// and pixel-format-safe background color sampling.
static CGImageRef createNormalizedSRGBImage(
    CGImageRef src,
    uint8_t **outBuf,
    int *outW,
    int *outH
) {
    size_t origW = CGImageGetWidth(src);
    size_t origH = CGImageGetHeight(src);
    if (origW == 0 || origH == 0) return NULL;

    int dstW = (int)origW;
    int dstH = (int)origH;
    const int maxDim = 2560;
    if (dstW > maxDim) {
        dstH = (int)((double)dstH * ((double)maxDim / (double)dstW));
        dstW = maxDim;
    }
    if (dstW < 1) dstW = 1;
    if (dstH < 1) dstH = 1;

    uint8_t *buf = (uint8_t *)calloc((size_t)dstW * (size_t)dstH * 4, 1);
    if (!buf) return NULL;

    CGColorSpaceRef cs = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
    if (!cs) cs = CGColorSpaceCreateDeviceRGB();

    CGContextRef ctx = CGBitmapContextCreate(
        buf,
        (size_t)dstW,
        (size_t)dstH,
        8,
        (size_t)dstW * 4,
        cs,
        kCGImageAlphaPremultipliedLast | kCGBitmapByteOrder32Big
    );
    CGColorSpaceRelease(cs);

    if (!ctx) {
        free(buf);
        return NULL;
    }

    CGContextSetInterpolationQuality(ctx, kCGInterpolationMedium);
    CGContextDrawImage(ctx, CGRectMake(0, 0, dstW, dstH), src);
    CGImageRef normalized = CGBitmapContextCreateImage(ctx);
    CGContextRelease(ctx);

    if (!normalized) {
        free(buf);
        return NULL;
    }

    *outBuf = buf;
    *outW = dstW;
    *outH = dstH;
    return normalized;
}

static dispatch_queue_t getVisionSerialQueue(void) {
    static dispatch_queue_t q = nil;
    static dispatch_once_t onceToken;
    dispatch_once(&onceToken, ^{
        dispatch_queue_attr_t attr = dispatch_queue_attr_make_with_qos_class(
            DISPATCH_QUEUE_SERIAL, QOS_CLASS_USER_INITIATED, 0
        );
        q = dispatch_queue_create("dev.gametranslator.vision", attr);
    });
    return q;
}

static void sampleMedianBorderColor(
    const uint8_t *buf, int bufW, int bufH,
    double normX, double normYTop, double normW, double normH,
    uint8_t *outR, uint8_t *outG, uint8_t *outB
) {
    if (!buf || bufW <= 0 || bufH <= 0) {
        *outR = 20; *outG = 22; *outB = 28;
        return;
    }

    int left   = (int)(normX * bufW);
    int top    = (int)(normYTop * bufH);
    int right  = (int)((normX + normW) * bufW);
    int bottom = (int)((normYTop + normH) * bufH);

    int pad = 2;
    int samplePts[16][2] = {
        // Top edge
        {left, top - pad},
        {left + (right - left) / 3, top - pad},
        {left + 2 * (right - left) / 3, top - pad},
        {right, top - pad},
        // Bottom edge
        {left, bottom + pad},
        {left + (right - left) / 3, bottom + pad},
        {left + 2 * (right - left) / 3, bottom + pad},
        {right, bottom + pad},
        // Left edge
        {left - pad, top},
        {left - pad, top + (bottom - top) / 3},
        {left - pad, top + 2 * (bottom - top) / 3},
        {left - pad, bottom},
        // Right edge
        {right + pad, top},
        {right + pad, top + (bottom - top) / 3},
        {right + pad, top + 2 * (bottom - top) / 3},
        {right + pad, bottom}
    };

    uint8_t rs[16], gs[16], bs[16];
    int n = 0;

    for (int i = 0; i < 16; i++) {
        int px = samplePts[i][0];
        int py = samplePts[i][1];
        if (px < 0) px = 0;
        if (px >= bufW) px = bufW - 1;
        if (py < 0) py = 0;
        if (py >= bufH) py = bufH - 1;

        size_t offset = ((size_t)py * (size_t)bufW + (size_t)px) * 4;
        rs[n] = buf[offset];
        gs[n] = buf[offset + 1];
        bs[n] = buf[offset + 2];
        n++;
    }

    qsort(rs, (size_t)n, sizeof(uint8_t), compareUint8);
    qsort(gs, (size_t)n, sizeof(uint8_t), compareUint8);
    qsort(bs, (size_t)n, sizeof(uint8_t), compareUint8);

    *outR = rs[n / 2];
    *outG = gs[n / 2];
    *outB = bs[n / 2];
}

static NSArray<NSString *> *visionLanguagesForCode(NSString *code) {
    if ([code isEqualToString:@"ja"])      return @[@"ja-JP", @"en-US"];
    if ([code isEqualToString:@"ko"])      return @[@"ko-KR", @"en-US"];
    if ([code isEqualToString:@"zh-Hans"]) return @[@"zh-Hans", @"en-US"];
    if ([code isEqualToString:@"zh-Hant"]) return @[@"zh-Hant", @"en-US"];
    if ([code isEqualToString:@"fr"])      return @[@"fr-FR", @"en-US"];
    if ([code isEqualToString:@"de"])      return @[@"de-DE", @"en-US"];
    if ([code isEqualToString:@"es"])      return @[@"es-ES", @"en-US"];
    return @[@"en-US"];
}

static BOOL isLatinOnlyLang(NSString *code) {
    return [code isEqualToString:@"en"] ||
           [code isEqualToString:@"fr"] ||
           [code isEqualToString:@"de"] ||
           [code isEqualToString:@"es"];
}

static NSArray<NSString *> *fastVisionLanguagesForCode(NSString *code) {
    if ([code isEqualToString:@"fr"]) return @[@"fr-FR", @"en-US"];
    if ([code isEqualToString:@"de"]) return @[@"de-DE", @"en-US"];
    if ([code isEqualToString:@"es"]) return @[@"es-ES", @"en-US"];
    return @[@"en-US"];
}

static double nowMillis(void) {
    struct timeval tv;
    gettimeofday(&tv, NULL);
    return (double)tv.tv_sec * 1000.0 + (double)tv.tv_usec / 1000.0;
}

// Build a pixel-font enhanced CGImage (maxRGB+luma S-curve + 3x3 Gaussian smoothing) from RGBA8888 normBuf.
static CGImageRef createPixelFontEnhancedImage(const uint8_t *rgba, int w, int h) {
    if (!rgba || w <= 0 || h <= 0) return NULL;

    static uint8_t lut[256];
    static dispatch_once_t lutOnce;
    dispatch_once(&lutOnce, ^{
        const double k = 6.5;
        const double mid = 0.44;
        double lo = 1.0 / (1.0 + exp(k * mid));
        double hi = 1.0 / (1.0 + exp(-k * (1.0 - mid)));
        for (int i = 0; i < 256; i++) {
            double x = (double)i / 255.0;
            double val = 1.0 / (1.0 + exp(-k * (x - mid)));
            double norm = (val - lo) / (hi - lo);
            if (norm < 0.0) norm = 0.0;
            if (norm > 1.0) norm = 1.0;
            lut[i] = (uint8_t)llround(norm * 255.0);
        }
    });

    size_t count = (size_t)w * (size_t)h;
    uint8_t *gray = (uint8_t *)malloc(count);
    uint8_t *tmpH = (uint8_t *)malloc(count);
    uint8_t *outRGBA = (uint8_t *)malloc(count * 4);
    if (!gray || !tmpH || !outRGBA) {
        free(gray); free(tmpH); free(outRGBA);
        return NULL;
    }

    for (size_t i = 0; i < count; i++) {
        int r = rgba[i * 4];
        int g = rgba[i * 4 + 1];
        int b = rgba[i * 4 + 2];
        int maxC = r > g ? r : g;
        if (b > maxC) maxC = b;
        int luma = (77 * r + 150 * g + 29 * b) >> 8;
        int v = (maxC * 65 + luma * 35) / 100;
        if (v > 255) v = 255;
        gray[i] = lut[v];
    }

    for (int y = 0; y < h; y++) {
        size_t row = (size_t)y * (size_t)w;
        tmpH[row] = gray[row];
        for (int x = 1; x < w - 1; x++) {
            tmpH[row + (size_t)x] = (uint8_t)(((int)gray[row + (size_t)(x - 1)] + (int)gray[row + (size_t)x] * 2 + (int)gray[row + (size_t)(x + 1)] + 2) >> 2);
        }
        if (w > 1) tmpH[row + (size_t)(w - 1)] = gray[row + (size_t)(w - 1)];
    }

    for (int y = 0; y < h; y++) {
        int ym = y > 0 ? y - 1 : 0;
        int yp = y + 1 < h ? y + 1 : h - 1;
        size_t r0 = (size_t)ym * (size_t)w;
        size_t r1 = (size_t)y * (size_t)w;
        size_t r2 = (size_t)yp * (size_t)w;
        for (int x = 0; x < w; x++) {
            uint8_t v = (uint8_t)(((int)tmpH[r0 + (size_t)x] + (int)tmpH[r1 + (size_t)x] * 2 + (int)tmpH[r2 + (size_t)x] + 2) >> 2);
            size_t off = (r1 + (size_t)x) * 4;
            outRGBA[off] = v;
            outRGBA[off + 1] = v;
            outRGBA[off + 2] = v;
            outRGBA[off + 3] = 255;
        }
    }

    free(gray);
    free(tmpH);

    CGColorSpaceRef cs = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
    if (!cs) cs = CGColorSpaceCreateDeviceRGB();
    CGContextRef ctx = CGBitmapContextCreate(
        outRGBA, (size_t)w, (size_t)h, 8, (size_t)w * 4, cs,
        kCGImageAlphaPremultipliedLast | kCGBitmapByteOrder32Big
    );
    CGColorSpaceRelease(cs);
    if (!ctx) {
        free(outRGBA);
        return NULL;
    }
    CGImageRef enhanced = CGBitmapContextCreateImage(ctx);
    CGContextRelease(ctx);
    free(outRGBA);
    return enhanced;
}

GTCaptureOCRResult gt_capture_and_ocr(const char *source_lang, int pixel_font_mode) {
    GTCaptureOCRResult res;
    memset(&res, 0, sizeof(res));

    @autoreleasepool {
        double t0 = nowMillis();
        GTDisplayInfo displayInfo = getActiveDisplayInfo();
        res.display = displayInfo;

        if (displayInfo.width <= 0 || displayInfo.height <= 0) {
            res.error_msg = strdup("找不到作用中的顯示器");
            return res;
        }

        // Fast preflight check: avoid hanging if macOS Screen Recording permission isn't granted yet.
        if (!CGPreflightScreenCaptureAccess()) {
            CGRequestScreenCaptureAccess();
            res.error_msg = strdup("尚未取得「螢幕錄製」權限：請於系統設定勾選 GameTranslator，並「結束後重新開啟」App");
            return res;
        }

        // Capture the target display directly using SCScreenshotManager.captureImageInRect (macOS 15.2+).
        // Our overlay panel has NSWindowSharingNone so it is automatically excluded without enumerating SCShareableContent.
        dispatch_semaphore_t shotSem = dispatch_semaphore_create(0);
        __block CGImageRef capturedImage = NULL;
        __block NSError *shotErr = nil;

        CGRect captureRect = CGDisplayBounds(displayInfo.display_id);
        if (CGRectIsEmpty(captureRect)) {
            captureRect = CGRectMake(0, 0, displayInfo.width, displayInfo.height);
        }

        if (@available(macOS 15.2, *)) {
            dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
                [SCScreenshotManager captureImageInRect:captureRect
                                      completionHandler:^(CGImageRef _Nullable image, NSError * _Nullable error) {
                    if (image != NULL) {
                        capturedImage = CGImageRetain(image);
                    }
                    shotErr = error;
                    dispatch_semaphore_signal(shotSem);
                }];
            });
        } else {
            dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
                [SCShareableContent getShareableContentExcludingDesktopWindows:NO
                                                           onScreenWindowsOnly:YES
                                                             completionHandler:^(SCShareableContent * _Nullable content, NSError * _Nullable contentErr) {
                    if (contentErr != nil || content == nil) {
                        shotErr = contentErr;
                        dispatch_semaphore_signal(shotSem);
                        return;
                    }
                    SCDisplay *targetDisplay = nil;
                    for (SCDisplay *d in content.displays) {
                        if (d.displayID == displayInfo.display_id) {
                            targetDisplay = d;
                            break;
                        }
                    }
                    if (!targetDisplay) targetDisplay = content.displays.firstObject;
                    if (!targetDisplay) {
                        dispatch_semaphore_signal(shotSem);
                        return;
                    }
                    SCContentFilter *filter = [[SCContentFilter alloc] initWithDisplay:targetDisplay excludingWindows:@[]];
                    SCStreamConfiguration *cfg = [[SCStreamConfiguration alloc] init];
                    cfg.width = (size_t)(displayInfo.width * displayInfo.scale);
                    cfg.height = (size_t)(displayInfo.height * displayInfo.scale);
                    cfg.showsCursor = NO;
                    cfg.capturesAudio = NO;
                    cfg.scalesToFit = YES;
                    [SCScreenshotManager captureImageWithFilter:filter
                                                  configuration:cfg
                                              completionHandler:^(CGImageRef _Nullable image, NSError * _Nullable error) {
                        if (image != NULL) {
                            capturedImage = CGImageRetain(image);
                        }
                        shotErr = error;
                        dispatch_semaphore_signal(shotSem);
                    }];
                }];
            });
        }

        if (dispatch_semaphore_wait(shotSem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(8 * NSEC_PER_SEC))) != 0) {
            if (capturedImage) CGImageRelease(capturedImage);
            res.error_msg = strdup("螢幕擷取逾時（若剛開啟權限，請結束並重新開啟 GameTranslator）");
            return res;
        }

        if (shotErr != nil || capturedImage == NULL) {
            if (capturedImage) CGImageRelease(capturedImage);
            NSString *msg = [NSString stringWithFormat:@"螢幕截圖失敗：%@",
                             shotErr ? shotErr.localizedDescription : @"空白畫面"];
            res.error_msg = gt_strdup_ns(msg);
            return res;
        }

        // Step 3: Normalize captured CGImage to standard 8-bit sRGB RGBA8888 bitmap
        // for fast, pixel-format-safe Vision OCR and border color sampling.
        double tCapture = nowMillis();
        uint8_t *normBuf = NULL;
        int normW = 0, normH = 0;
        CGImageRef ocrImage = createNormalizedSRGBImage(capturedImage, &normBuf, &normW, &normH);
        CGImageRelease(capturedImage);
        capturedImage = NULL;

        if (!ocrImage) {
            res.error_msg = strdup("影像正規化失敗");
            return res;
        }
        if (pixel_font_mode) {
            CGImageRef enhanced = createPixelFontEnhancedImage(normBuf, normW, normH);
            if (enhanced) {
                CGImageRelease(ocrImage);
                ocrImage = enhanced;
            }
        }
        double tNorm = nowMillis();

        // Step 4: Run Apple Vision offline OCR.
        // - Latin languages (en/fr/de/es) use VNRequestTextRecognitionLevelFast (~20-60ms),
        //   which completely avoids the macOS Apple Neural Engine (e5rtError 13) hang/crash.
        // - CJK / Auto languages try Accurate on a background queue with a 5-second watchdog
        //   so a wedged macOS ANE daemon (aned) can never freeze the app.
        NSString *srcLang = source_lang ? [NSString stringWithUTF8String:source_lang] : @"en";
        __block NSArray<VNRecognizedTextObservation *> *observations = nil;
        __block NSError *ocrErr = nil;

        if (isLatinOnlyLang(srcLang)) {
            VNRecognizeTextRequest *fastReq = [[VNRecognizeTextRequest alloc] init];
            fastReq.recognitionLevel = VNRequestTextRecognitionLevelFast;
            fastReq.usesLanguageCorrection = YES;
            fastReq.recognitionLanguages = fastVisionLanguagesForCode(srcLang);

            VNImageRequestHandler *handler = [[VNImageRequestHandler alloc] initWithCGImage:ocrImage options:@{}];
            NSError *err = nil;
            if ([handler performRequests:@[fastReq] error:&err] && err == nil) {
                observations = fastReq.results;
            } else {
                ocrErr = err;
            }
        } else {
            // Retain ocrImage for the async block so even if watchdog expires, the block won't UAF.
            CGImageRef retainedImg = CGImageRetain(ocrImage);
            dispatch_semaphore_t ocrSem = dispatch_semaphore_create(0);

            dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
                @autoreleasepool {
                    VNRecognizeTextRequest *ocrReq = [[VNRecognizeTextRequest alloc] init];
                    ocrReq.recognitionLevel = VNRequestTextRecognitionLevelAccurate;
                    ocrReq.usesLanguageCorrection = YES;
                    if ([srcLang isEqualToString:@"auto"]) {
                        if (@available(macOS 13.0, *)) {
                            ocrReq.automaticallyDetectsLanguage = YES;
                        }
                    } else {
                        ocrReq.recognitionLanguages = visionLanguagesForCode(srcLang);
                    }

                    VNImageRequestHandler *handler = [[VNImageRequestHandler alloc] initWithCGImage:retainedImg options:@{}];
                    NSError *err = nil;
                    if ([handler performRequests:@[ocrReq] error:&err] && err == nil) {
                        observations = ocrReq.results;
                    } else {
                        ocrErr = err;
                    }
                    CGImageRelease(retainedImg);
                    dispatch_semaphore_signal(ocrSem);
                }
            });

            if (dispatch_semaphore_wait(ocrSem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(5 * NSEC_PER_SEC))) != 0) {
                if (normBuf) free(normBuf);
                CGImageRelease(ocrImage);
                gt_step_log("Vision Accurate OCR timed out after 5s (macOS ANE / e5rt wedged)");
                res.error_msg = strdup("macOS 系統神經網路引擎 (ANE) 回應逾時，導致中/日/韓精準 OCR 卡住；請先改選「英文」使用極速模式，或重開機恢復 ANE（或改用獨立離線 OCR）");
                return res;
            }
        }

        double tOCR = nowMillis();
        char logBuf[256];
        snprintf(logBuf, sizeof(logBuf), "lang=%s size=%dx%d capture=%.0fms norm=%.0fms ocr=%.0fms boxes=%lu",
                 srcLang.UTF8String, normW, normH,
                 tCapture - t0, tNorm - tCapture, tOCR - tNorm,
                 (unsigned long)observations.count);
        gt_step_log(logBuf);

        if (ocrErr != nil && observations == nil) {
            if (normBuf) free(normBuf);
            CGImageRelease(ocrImage);
            NSString *desc = ocrErr.localizedDescription ?: @"未知錯誤";
            if ([desc containsString:@"e5rt"] || [desc containsString:@"CRImageReaderError"]) {
                res.error_msg = strdup("macOS 系統神經網路引擎 (ANE) 發生 e5rt 錯誤，中/日/韓精準 OCR 暫時受阻；請先改選「英文」測試極速模式，或重開機恢復 ANE");
            } else {
                NSString *msg = [NSString stringWithFormat:@"Vision OCR 辨識失敗：%@", desc];
                res.error_msg = gt_strdup_ns(msg);
            }
            return res;
        }

        NSUInteger total = observations.count;
        if (total > 0) {
            res.boxes = (GTOCRBox *)calloc(total, sizeof(GTOCRBox));
            int outCount = 0;

            for (VNRecognizedTextObservation *obs in observations) {
                VNRecognizedText *top = [obs topCandidates:1].firstObject;
                if (!top || top.string.length == 0) {
                    continue;
                }

                // Vision boundingBox is normalized [0..1] with bottom-left origin.
                CGRect bb = obs.boundingBox;
                double normX = bb.origin.x;
                double normYTop = 1.0 - bb.origin.y - bb.size.height;
                double normWBox = bb.size.width;
                double normHBox = bb.size.height;

                GTOCRBox *dst = &res.boxes[outCount];
                dst->text = gt_strdup_ns(top.string);
                dst->x = normX * displayInfo.width;
                dst->y = normYTop * displayInfo.height;
                dst->w = normWBox * displayInfo.width;
                dst->h = normHBox * displayInfo.height;
                dst->confidence = top.confidence;

                sampleMedianBorderColor(
                    normBuf, normW, normH,
                    normX, normYTop, normWBox, normHBox,
                    &dst->bg_r, &dst->bg_g, &dst->bg_b
                );
                outCount++;
            }
            res.count = outCount;
        }

        if (normBuf) free(normBuf);
        CGImageRelease(ocrImage);
    }

    return res;
}

GTCaptureOCRResult gt_ocr_image_file(const char *path, const char *source_lang) {
    GTCaptureOCRResult res;
    memset(&res, 0, sizeof(res));
    @autoreleasepool {
        if (!path) {
            res.error_msg = strdup("empty path");
            return res;
        }
        NSString *nsPath = [NSString stringWithUTF8String:path];
        NSImage *nsImg = [[NSImage alloc] initWithContentsOfFile:nsPath];
        if (!nsImg) {
            res.error_msg = strdup("failed to load image");
            return res;
        }
        CGImageRef cgImg = [nsImg CGImageForProposedRect:NULL context:nil hints:nil];
        if (!cgImg) {
            res.error_msg = strdup("failed to get CGImage");
            return res;
        }
        uint8_t *normBuf = NULL;
        int normW = 0, normH = 0;
        CGImageRef ocrImage = createNormalizedSRGBImage(cgImg, &normBuf, &normW, &normH);
        if (!ocrImage) {
            res.error_msg = strdup("normalize failed");
            return res;
        }
        NSString *srcLang = source_lang ? [NSString stringWithUTF8String:source_lang] : @"en";
        __block NSArray<VNRecognizedTextObservation *> *observations = nil;
        __block NSError *ocrErr = nil;
        dispatch_sync(getVisionSerialQueue(), ^{
            @autoreleasepool {
                VNRecognizeTextRequest *ocrReq = [[VNRecognizeTextRequest alloc] init];
                ocrReq.recognitionLevel = VNRequestTextRecognitionLevelAccurate;
                ocrReq.usesLanguageCorrection = YES;
                if ([srcLang isEqualToString:@"auto"]) {
                    if (@available(macOS 13.0, *)) {
                        ocrReq.automaticallyDetectsLanguage = YES;
                    }
                } else {
                    ocrReq.recognitionLanguages = visionLanguagesForCode(srcLang);
                }
                VNImageRequestHandler *handler = [[VNImageRequestHandler alloc] initWithCGImage:ocrImage options:@{}];
                NSError *err = nil;
                if ([handler performRequests:@[ocrReq] error:&err] && err == nil) {
                    observations = ocrReq.results;
                } else {
                    ocrErr = err;
                }
            }
        });
        if (ocrErr) {
            res.error_msg = gt_strdup_ns([NSString stringWithFormat:@"OCR failed: %@", ocrErr]);
        } else {
            res.count = (int)observations.count;
            if (res.count > 0) {
                res.boxes = (GTOCRBox *)calloc((size_t)res.count, sizeof(GTOCRBox));
                int outCount = 0;
                for (VNRecognizedTextObservation *obs in observations) {
                    VNRecognizedText *top = [obs topCandidates:1].firstObject;
                    if (!top) continue;
                    res.boxes[outCount].text = gt_strdup_ns(top.string);
                    outCount++;
                }
                res.count = outCount;
            }
        }
        if (normBuf) free(normBuf);
        CGImageRelease(ocrImage);
    }
    return res;
}

void gt_free_capture_ocr_result(GTCaptureOCRResult *res) {
    if (!res) return;
    if (res->boxes) {
        for (int i = 0; i < res->count; i++) {
            if (res->boxes[i].text) {
                free(res->boxes[i].text);
            }
        }
        free(res->boxes);
        res->boxes = NULL;
    }
    if (res->error_msg) {
        free(res->error_msg);
        res->error_msg = NULL;
    }
    res->count = 0;
}
