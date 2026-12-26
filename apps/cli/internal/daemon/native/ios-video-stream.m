/*
 * Headless macOS CoreSimulator IOSurface -> VideoToolbox hardware H.264 streamer.
 *
 * Usage:
 *   ios-video-stream <simulator-udid> [--fps 60] [--bitrate 0] [--max-bitrate 5000000] [--max-dim 1440]
 *
 * Pipeline (inspired by serve-sim):
 *   1. Event-driven framebuffer capture via SimulatorKit's
 *      `registerScreenCallbacksWithUUID:...` on `com.apple.framebuffer.display`
 *      (with a 5 fps idle floor and automatic 60 fps timer fallback).
 *   2. IOSurface seed-skip (`IOSurfaceGetID` + `IOSurfaceGetSeed`) so static
 *      screens do not waste encoder cycles, plus a 4 ms recheck when a callback
 *      arrives just ahead of the seed bump.
 *   3. Hardware-accelerated copy + downscale from SimulatorKit's recycled live
 *      IOSurface into a private `CVPixelBufferPool` buffer via
 *      `VTPixelTransferSession` (capped at `--max-dim`, default 1440 px long
 *      edge) so async VideoToolbox encodes never tear and remote WAN/tunnel
 *      streams stay crisp at 60 fps without saturating bandwidth.
 *   4. Low-latency VideoToolbox H.264 High Profile encoding with
 *      `kVTVideoEncoderSpecification_EnableLowLatencyRateControl` (avoids the
 *      ~300 ms decoder DPB buffering penalty), resolution-scaled bitrate
 *      (0.06 bits/pixel, clamped to [2 Mbps, max-bitrate]), and 2 s IDR interval.
 *   5. Outputs raw Annex-B H.264 (00 00 00 01 start codes, SPS+PPS prepended to
 *      IDR keyframes, trailing AUD after each frame) on stdout.
 *
 * Send SIGUSR1 to force an immediate IDR keyframe (e.g. when a new viewer joins).
 */

#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>
#import <objc/runtime.h>
#import <objc/message.h>
#import <dlfcn.h>
#import <fcntl.h>
#import <math.h>
#import <signal.h>
#import <stdatomic.h>
#import <string.h>
#import <unistd.h>
#import <IOSurface/IOSurface.h>
#import <CoreVideo/CoreVideo.h>
#import <CoreMedia/CoreMedia.h>
#import <VideoToolbox/VideoToolbox.h>

static const uint8_t kStartCode[4] = { 0x00, 0x00, 0x00, 0x01 };
/* Annex-B Access Unit Delimiter (primary_pic_type = 7 / any) for instant boundary detection */
static const uint8_t kAudNal[6] = { 0x00, 0x00, 0x00, 0x01, 0x09, 0xF0 };

static const double kIdleIntervalSec = 0.20;          /* 5 fps idle floor */
static const double kSourceCacheMaxAgeSec = 1.0;      /* avoid per-frame XPC round-trips */
static const int32_t kAutoBitrateMin = 2000000;       /* 2 Mbps floor */
static const int32_t kAutoBitrateDefaultMax = 5000000; /* 5 Mbps default cap (tunnel + mobile friendly) */
static const int32_t kAutoBitrateHardMax = 30000000;  /* 30 Mbps upper bound */
static const int32_t kDefaultMaxDim = 1440;           /* 2x Retina crisp (~662x1440 on iPhone Pro, H.264 Level 4.x) */

static _Atomic int gStop = 0;

/* Capture-queue state (all mutated exclusively on gCaptureQueue). */
static dispatch_queue_t gCaptureQueue = NULL;
static dispatch_source_t gIdleTimer = NULL;
static dispatch_source_t gPollTimer = NULL;
static dispatch_source_t gSigTermSource = NULL;
static dispatch_source_t gSigIntSource = NULL;
static dispatch_source_t gSigUsr1Source = NULL;
static dispatch_source_t gStdinSource = NULL;

static id gIOClient = nil;
static NSArray *gDescriptors = nil;
static NSMutableDictionary<NSValue *, NSUUID *> *gCallbackUUIDs = nil;
static CGSize gExpectedScreenSize = { 0, 0 };

static id gCachedDescriptor = nil;
static IOSurfaceRef gCachedSurface = NULL;
static CFAbsoluteTime gSourceResolvedAt = 0;

static uint32_t gLastSurfaceID = 0;
static uint32_t gLastSurfaceSeed = 0;
static BOOL gHasEncodedAny = NO;
static CFAbsoluteTime gLastEncodeTime = 0;
static CFAbsoluteTime gStartTime = 0;
static uint64_t gRecheckGeneration = 0;
static int gIdleZeroFrameTicks = 0;

static VTCompressionSessionRef gEncoder = NULL;
static VTPixelTransferSessionRef gTransfer = NULL;
static VTPixelRotationSessionRef gRotator = NULL;
static int gRotateCW = 0;
static int32_t gEncW = 0;
static int32_t gEncH = 0;
static int32_t gTargetFps = 60;
static int32_t gFixedBitrate = 0;     /* 0 = auto resolution-scaled */
static int32_t gMinBitrate = kAutoBitrateMin;
static int32_t gMaxBitrate = kAutoBitrateDefaultMax;
static double gAutoBpp = 0.06;
static int32_t gMaxDim = kDefaultMaxDim; /* 0 = native full resolution */
static BOOL gForceReconfigure = NO;

static CVPixelBufferPoolRef gPixelPool = NULL;
static int32_t gPoolW = 0;
static int32_t gPoolH = 0;

static CVPixelBufferPoolRef gRotPool = NULL;
static int32_t gRotPoolW = 0;
static int32_t gRotPoolH = 0;

static NSDictionary *gKeyframeProps = nil;
static dispatch_semaphore_t gShutdownSem = NULL;

static void requestShutdown(void) {
  if (atomic_exchange(&gStop, 1) == 0 && gShutdownSem) {
    dispatch_semaphore_signal(gShutdownSem);
  }
}

static BOOL writeAllStdout(const void *buf, size_t len) {
  const uint8_t *p = (const uint8_t *)buf;
  while (len > 0) {
    ssize_t written = write(STDOUT_FILENO, p, len);
    if (written <= 0) {
      if (errno == EINTR) continue;
      requestShutdown();
      return NO;
    }
    p += written;
    len -= (size_t)written;
  }
  return YES;
}

static void vtOutputCallback(void *outputCallbackRefCon,
                             void *sourceFrameRefCon,
                             OSStatus status,
                             VTEncodeInfoFlags infoFlags,
                             CMSampleBufferRef sampleBuffer) {
  (void)outputCallbackRefCon;
  (void)sourceFrameRefCon;
  if (atomic_load(&gStop)) return;
  if (infoFlags & kVTEncodeInfo_FrameDropped) return;
  if (status != noErr || !sampleBuffer || !CMSampleBufferDataIsReady(sampleBuffer)) return;

  BOOL isKeyframe = NO;
  CFArrayRef attachments = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, false);
  if (attachments && CFArrayGetCount(attachments) > 0) {
    CFDictionaryRef dict = (CFDictionaryRef)CFArrayGetValueAtIndex(attachments, 0);
    CFBooleanRef notSync = (CFBooleanRef)CFDictionaryGetValue(dict, kCMSampleAttachmentKey_NotSync);
    isKeyframe = (notSync == NULL || !CFBooleanGetValue(notSync));
  }

  NSMutableData *packet = [NSMutableData dataWithCapacity:65536];
  if (isKeyframe) {
    CMFormatDescriptionRef fmt = CMSampleBufferGetFormatDescription(sampleBuffer);
    if (fmt) {
      const uint8_t *sps = NULL; size_t spsSize = 0;
      const uint8_t *pps = NULL; size_t ppsSize = 0;
      if (CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fmt, 0, &sps, &spsSize, NULL, NULL) == noErr && sps && spsSize > 0) {
        [packet appendBytes:kStartCode length:4];
        [packet appendBytes:sps length:spsSize];
      }
      if (CMVideoFormatDescriptionGetH264ParameterSetAtIndex(fmt, 1, &pps, &ppsSize, NULL, NULL) == noErr && pps && ppsSize > 0) {
        [packet appendBytes:kStartCode length:4];
        [packet appendBytes:pps length:ppsSize];
      }
    }
  }

  CMBlockBufferRef blockBuf = CMSampleBufferGetDataBuffer(sampleBuffer);
  if (blockBuf) {
    size_t totalLen = 0;
    char *dataPtr = NULL;
    if (CMBlockBufferGetDataPointer(blockBuf, 0, NULL, &totalLen, &dataPtr) == kCMBlockBufferNoErr && dataPtr) {
      size_t offset = 0;
      while (offset + 4 <= totalLen) {
        uint32_t naluLen = 0;
        memcpy(&naluLen, dataPtr + offset, 4);
        naluLen = CFSwapInt32BigToHost(naluLen);
        offset += 4;
        if (naluLen == 0 || offset + naluLen > totalLen) break;
        [packet appendBytes:kStartCode length:4];
        [packet appendBytes:dataPtr + offset length:naluLen];
        offset += naluLen;
      }
    }
  }

  if (packet.length > 0) {
    [packet appendBytes:kAudNal length:sizeof(kAudNal)];
    writeAllStdout(packet.bytes, packet.length);
  }
}

static NSString *resolveDeveloperDir(void) {
  const char *envDir = getenv("DEVELOPER_DIR");
  if (envDir && envDir[0] != '\0' && access(envDir, R_OK | X_OK) == 0) {
    return [NSString stringWithUTF8String:envDir];
  }
  NSTask *task = [[NSTask alloc] init];
  task.executableURL = [NSURL fileURLWithPath:@"/usr/bin/xcode-select"];
  task.arguments = @[ @"-p" ];
  NSPipe *pipe = [NSPipe pipe];
  task.standardOutput = pipe;
  task.standardError = [NSPipe pipe];
  NSError *err = nil;
  if ([task launchAndReturnError:&err]) {
    [task waitUntilExit];
    if (task.terminationStatus == 0) {
      NSData *data = [[pipe fileHandleForReading] readDataToEndOfFile];
      NSString *path = [[[NSString alloc] initWithData:data encoding:NSUTF8StringEncoding]
        stringByTrimmingCharactersInSet:[NSCharacterSet whitespaceAndNewlineCharacterSet]];
      if (path.length > 0) return path;
    }
  }
  return @"/Applications/Xcode.app/Contents/Developer";
}

static int32_t computeTargetBitrate(int32_t width, int32_t height, int32_t fps) {
  if (gFixedBitrate > 0) {
    return gFixedBitrate;
  }
  int64_t scaled = (int64_t)((double)width * (double)height * (double)fps * gAutoBpp);
  int32_t minBr = gMinBitrate > 0 ? gMinBitrate : kAutoBitrateMin;
  if (gMaxBitrate > 0 && minBr > gMaxBitrate) minBr = gMaxBitrate;
  if (scaled < minBr) scaled = minBr;
  if (scaled > kAutoBitrateHardMax) scaled = kAutoBitrateHardMax;
  if (gMaxBitrate > 0 && scaled > gMaxBitrate) scaled = gMaxBitrate;
  return (int32_t)scaled;
}

static void computeEncodedDimensions(int32_t srcW, int32_t srcH, int32_t *outW, int32_t *outH) {
  int32_t w = srcW & ~1;
  int32_t h = srcH & ~1;
  if (gMaxDim > 0 && (w > gMaxDim || h > gMaxDim)) {
    double scale = (w >= h) ? ((double)gMaxDim / (double)w) : ((double)gMaxDim / (double)h);
    w = ((int32_t)llround((double)w * scale)) & ~1;
    h = ((int32_t)llround((double)h * scale)) & ~1;
    if (w < 2) w = 2;
    if (h < 2) h = 2;
  }
  *outW = w;
  *outH = h;
}

static VTCompressionSessionRef createEncoder(int32_t width, int32_t height, int32_t fps) {
  VTCompressionSessionRef session = NULL;
  NSDictionary *lowLatencySpec = @{
    (__bridge NSString *)kVTVideoEncoderSpecification_EnableLowLatencyRateControl: @YES,
  };
  OSStatus st = VTCompressionSessionCreate(
    kCFAllocatorDefault,
    width,
    height,
    kCMVideoCodecType_H264,
    (__bridge CFDictionaryRef)lowLatencySpec,
    NULL,
    NULL,
    vtOutputCallback,
    NULL,
    &session
  );
  if (st != noErr || !session) {
    /* Fallback if hardware rejects low-latency rate control specification. */
    session = NULL;
    st = VTCompressionSessionCreate(
      kCFAllocatorDefault,
      width,
      height,
      kCMVideoCodecType_H264,
      NULL,
      NULL,
      NULL,
      vtOutputCallback,
      NULL,
      &session
    );
  }
  if (st != noErr || !session) {
    fprintf(stderr, "VTCompressionSessionCreate failed (%d) for %dx%d\n", (int)st, width, height);
    return NULL;
  }

  VTSessionSetProperty(session, kVTCompressionPropertyKey_RealTime, kCFBooleanTrue);
  VTSessionSetProperty(session, kVTCompressionPropertyKey_AllowFrameReordering, kCFBooleanFalse);
  int32_t zeroDelay = 0;
  CFNumberRef delayNum = CFNumberCreate(kCFAllocatorDefault, kCFNumberSInt32Type, &zeroDelay);
  if (delayNum) {
    VTSessionSetProperty(session, kVTCompressionPropertyKey_MaxFrameDelayCount, delayNum);
    CFRelease(delayNum);
  }

  /* High profile gives noticeably sharper text/UI at the same bitrate; fall back to Baseline if rejected. */
  if (VTSessionSetProperty(session, kVTCompressionPropertyKey_ProfileLevel, kVTProfileLevel_H264_High_AutoLevel) != noErr) {
    VTSessionSetProperty(session, kVTCompressionPropertyKey_ProfileLevel, kVTProfileLevel_H264_Baseline_AutoLevel);
  }

  int32_t bitrate = computeTargetBitrate(width, height, fps);
  CFNumberRef brNum = CFNumberCreate(kCFAllocatorDefault, kCFNumberSInt32Type, &bitrate);
  if (brNum) {
    VTSessionSetProperty(session, kVTCompressionPropertyKey_AverageBitRate, brNum);
    CFRelease(brNum);
  }

  /* Cap instantaneous burst rate (1.25x target over a 0.25s window) to prevent TCP/tunnel bufferbloat. */
  int32_t burstBytesPerQuarterSec = (int32_t)((double)bitrate / 8.0 * 0.25 * 1.25);
  if (burstBytesPerQuarterSec < 32000) burstBytesPerQuarterSec = 32000;
  NSArray *dataRateLimits = @[ @(burstBytesPerQuarterSec), @(0.25) ];
  VTSessionSetProperty(session, kVTCompressionPropertyKey_DataRateLimits, (__bridge CFArrayRef)dataRateLimits);

  /* 2 s keyframe interval keeps motion smooth while allowing quick recovery on WAN drops. */
  int32_t maxKeyInterval = fps * 2;
  CFNumberRef kiNum = CFNumberCreate(kCFAllocatorDefault, kCFNumberSInt32Type, &maxKeyInterval);
  if (kiNum) {
    VTSessionSetProperty(session, kVTCompressionPropertyKey_MaxKeyFrameInterval, kiNum);
    CFRelease(kiNum);
  }

  double maxKeyDuration = 2.0;
  CFNumberRef kdNum = CFNumberCreate(kCFAllocatorDefault, kCFNumberDoubleType, &maxKeyDuration);
  if (kdNum) {
    VTSessionSetProperty(session, kVTCompressionPropertyKey_MaxKeyFrameIntervalDuration, kdNum);
    CFRelease(kdNum);
  }

  CFNumberRef fpsNum = CFNumberCreate(kCFAllocatorDefault, kCFNumberSInt32Type, &fps);
  if (fpsNum) {
    VTSessionSetProperty(session, kVTCompressionPropertyKey_ExpectedFrameRate, fpsNum);
    CFRelease(fpsNum);
  }

  VTCompressionSessionPrepareToEncodeFrames(session);
  return session;
}

static BOOL ensureTransferSession(void) {
  if (!gTransfer) {
    if (VTPixelTransferSessionCreate(kCFAllocatorDefault, &gTransfer) == noErr && gTransfer) {
      VTSessionSetProperty(gTransfer, kVTPixelTransferPropertyKey_ScalingMode, kVTScalingMode_Normal);
      VTSessionSetProperty(gTransfer, kVTPixelTransferPropertyKey_RealTime, kCFBooleanTrue);
    }
  }
  return gTransfer != NULL;
}

static CVPixelBufferRef createPooledBuffer(CVPixelBufferPoolRef *pool, int32_t *poolW, int32_t *poolH, int32_t w, int32_t h) {
  if (!*pool || *poolW != w || *poolH != h) {
    if (*pool) {
      CVPixelBufferPoolRelease(*pool);
      *pool = NULL;
    }
    NSDictionary *attrs = @{
      (__bridge NSString *)kCVPixelBufferPixelFormatTypeKey: @(kCVPixelFormatType_32BGRA),
      (__bridge NSString *)kCVPixelBufferWidthKey: @(w),
      (__bridge NSString *)kCVPixelBufferHeightKey: @(h),
      (__bridge NSString *)kCVPixelBufferIOSurfacePropertiesKey: @{},
    };
    if (CVPixelBufferPoolCreate(kCFAllocatorDefault, NULL, (__bridge CFDictionaryRef)attrs, pool) != kCVReturnSuccess || !*pool) {
      return NULL;
    }
    *poolW = w;
    *poolH = h;
  }
  CVPixelBufferRef buf = NULL;
  if (CVPixelBufferPoolCreatePixelBuffer(kCFAllocatorDefault, *pool, &buf) != kCVReturnSuccess || !buf) {
    return NULL;
  }
  return buf;
}

static CVPixelBufferRef copySurfaceToPooledBuffer(IOSurfaceRef surface, int32_t w, int32_t h) {
  NSDictionary *srcAttrs = @{
    (__bridge NSString *)kCVPixelBufferPixelFormatTypeKey: @(kCVPixelFormatType_32BGRA),
  };
  CVPixelBufferRef src = NULL;
  if (CVPixelBufferCreateWithIOSurface(kCFAllocatorDefault, surface, (__bridge CFDictionaryRef)srcAttrs, &src) != kCVReturnSuccess || !src) {
    return NULL;
  }

  CVPixelBufferRef dst = createPooledBuffer(&gPixelPool, &gPoolW, &gPoolH, w, h);
  if (!dst) {
    CFRelease(src);
    return NULL;
  }

  BOOL copied = NO;
  if (gRotateCW != 0) {
    if (!gRotator) {
      if (VTPixelRotationSessionCreate(kCFAllocatorDefault, &gRotator) == noErr && gRotator) {
        CFStringRef rotVal = kVTRotation_0;
        if (gRotateCW == 90) rotVal = kVTRotation_CW90;
        else if (gRotateCW == 180) rotVal = kVTRotation_180;
        else if (gRotateCW == 270) rotVal = kVTRotation_CCW90;
        VTSessionSetProperty(gRotator, kVTPixelRotationPropertyKey_Rotation, rotVal);
      }
    }
    if (gRotator) {
      int32_t srcW = (int32_t)CVPixelBufferGetWidth(src);
      int32_t srcH = (int32_t)CVPixelBufferGetHeight(src);
      int32_t rotW = (gRotateCW == 90 || gRotateCW == 270) ? srcH : srcW;
      int32_t rotH = (gRotateCW == 90 || gRotateCW == 270) ? srcW : srcH;
      /* VTPixelRotationSessionRotateImage requires destination dimensions to
       * match the exact rotated source dimensions; scale via VTPixelTransferSession
       * when downscaling for --max-dim. */
      if (rotW == w && rotH == h) {
        if (VTPixelRotationSessionRotateImage(gRotator, src, dst) == noErr) {
          copied = YES;
        }
      } else {
        CVPixelBufferRef rotBuf = createPooledBuffer(&gRotPool, &gRotPoolW, &gRotPoolH, rotW, rotH);
        if (rotBuf) {
          if (VTPixelRotationSessionRotateImage(gRotator, src, rotBuf) == noErr &&
              ensureTransferSession() &&
              VTPixelTransferSessionTransferImage(gTransfer, rotBuf, dst) == noErr) {
            copied = YES;
          }
          CFRelease(rotBuf);
        }
      }
    }
  } else {
    if (ensureTransferSession() && VTPixelTransferSessionTransferImage(gTransfer, src, dst) == noErr) {
      copied = YES;
    }
  }
  if (!copied && gRotateCW == 0 && (int32_t)CVPixelBufferGetWidth(src) == w && (int32_t)CVPixelBufferGetHeight(src) == h) {
    /* CPU fallback only when dimensions match 1:1. */
    CVPixelBufferLockBaseAddress(src, kCVPixelBufferLock_ReadOnly);
    CVPixelBufferLockBaseAddress(dst, 0);
    void *srcAddr = CVPixelBufferGetBaseAddress(src);
    void *dstAddr = CVPixelBufferGetBaseAddress(dst);
    if (srcAddr && dstAddr) {
      size_t srcStride = CVPixelBufferGetBytesPerRow(src);
      size_t dstStride = CVPixelBufferGetBytesPerRow(dst);
      size_t srcRows = CVPixelBufferGetHeight(src);
      size_t dstRows = CVPixelBufferGetHeight(dst);
      size_t rows = srcRows < dstRows ? srcRows : dstRows;
      size_t copyBytes = srcStride < dstStride ? srcStride : dstStride;
      if (srcStride == dstStride) {
        memcpy(dstAddr, srcAddr, srcStride * rows);
      } else {
        const uint8_t *s = (const uint8_t *)srcAddr;
        uint8_t *d = (uint8_t *)dstAddr;
        for (size_t row = 0; row < rows; row++) {
          memcpy(d + row * dstStride, s + row * srcStride, copyBytes);
        }
      }
      copied = YES;
    }
    CVPixelBufferUnlockBaseAddress(dst, 0);
    CVPixelBufferUnlockBaseAddress(src, kCVPixelBufferLock_ReadOnly);
  }
  CFRelease(src);

  if (!copied) {
    CFRelease(dst);
    return NULL;
  }
  return dst;
}

static CGSize readMainScreenSize(id device) {
  SEL dtSel = NSSelectorFromString(@"deviceType");
  if (![device respondsToSelector:dtSel]) return CGSizeZero;
  id deviceType = ((id (*)(id, SEL))objc_msgSend)(device, dtSel);
  if (!deviceType) return CGSizeZero;
  SEL sizeSel = NSSelectorFromString(@"mainScreenSize");
  if (![deviceType respondsToSelector:sizeSel]) return CGSizeZero;
  CGSize (*getSize)(id, SEL) = (CGSize (*)(id, SEL))[deviceType methodForSelector:sizeSel];
  if (!getSize) return CGSizeZero;
  CGSize sz = getSize(deviceType, sizeSel);
  if (!isfinite(sz.width) || !isfinite(sz.height) || sz.width <= 0 || sz.height <= 0) {
    return CGSizeZero;
  }
  return CGSizeMake(round(sz.width), round(sz.height));
}

static BOOL matchesExpectedSize(size_t w, size_t h) {
  if (gExpectedScreenSize.width <= 0 || gExpectedScreenSize.height <= 0) return NO;
  size_t ew = (size_t)gExpectedScreenSize.width;
  size_t eh = (size_t)gExpectedScreenSize.height;
  return (w == ew && h == eh) || (w == eh && h == ew);
}

static NSArray *findFramebufferDescriptors(id io) {
  NSMutableArray *result = [NSMutableArray array];
  NSArray *ports = nil;
  SEL devPortsSel = NSSelectorFromString(@"deviceIOPorts");
  if ([io respondsToSelector:devPortsSel]) {
    id p = ((id (*)(id, SEL))objc_msgSend)(io, devPortsSel);
    if ([p isKindOfClass:[NSArray class]]) ports = (NSArray *)p;
  }
  if (!ports && [io respondsToSelector:@selector(ioPorts)]) {
    id p = ((id (*)(id, SEL))objc_msgSend)(io, @selector(ioPorts));
    if ([p isKindOfClass:[NSArray class]]) ports = (NSArray *)p;
  }
  if (!ports) return result;

  SEL pidSel = NSSelectorFromString(@"portIdentifier");
  SEL descSel = NSSelectorFromString(@"descriptor");
  SEL surfSel = NSSelectorFromString(@"framebufferSurface");
  Protocol *ioSurfProto = objc_getProtocol("SimDisplayIOSurfaceRenderable");

  for (id port in ports) {
    if (![port respondsToSelector:descSel]) continue;
    id desc = ((id (*)(id, SEL))objc_msgSend)(port, descSel);
    if (!desc || ![desc respondsToSelector:surfSel]) continue;

    BOOL isDisplayPort = NO;
    if ([port respondsToSelector:pidSel]) {
      id pid = ((id (*)(id, SEL))objc_msgSend)(port, pidSel);
      if (pid && [[NSString stringWithFormat:@"%@", pid] isEqualToString:@"com.apple.framebuffer.display"]) {
        isDisplayPort = YES;
      }
    }
    if (!isDisplayPort && ioSurfProto && [desc conformsToProtocol:ioSurfProto]) {
      isDisplayPort = YES;
    }
    if (isDisplayPort) {
      [result addObject:desc];
    }
  }
  return result;
}

static void invalidateCachedSurface(void) {
  gCachedDescriptor = nil;
  if (gCachedSurface) {
    CFRelease(gCachedSurface);
    gCachedSurface = NULL;
  }
  gSourceResolvedAt = 0;
}

static int gScreenID = 0;

static int screenIDForDescriptor(id desc) {
  if (!desc) return 0;
  SEL spSel = NSSelectorFromString(@"screenProperties");
  if (![desc respondsToSelector:spSel]) return 0;
  id sp = ((id (*)(id, SEL))objc_msgSend)(desc, spSel);
  if (!sp) return 0;
  SEL idSel = NSSelectorFromString(@"screenID");
  if (![sp respondsToSelector:idSel]) return 0;
  return (int)((NSInteger (*)(id, SEL))objc_msgSend)(sp, idSel);
}

static IOSurfaceRef resolveActiveSurface(BOOL forceRefresh) {
  CFAbsoluteTime now = CFAbsoluteTimeGetCurrent();
  if (!forceRefresh && gCachedSurface && (now - gSourceResolvedAt) < kSourceCacheMaxAgeSec) {
    return gCachedSurface;
  }

  SEL surfSel = NSSelectorFromString(@"framebufferSurface");
  id bestDesc = nil;
  IOSurfaceRef bestSurf = NULL;
  int64_t bestArea = -1;
  BOOL bestMatchedExpected = NO;
  BOOL bestMatchedScreenID = NO;

  for (id desc in gDescriptors) {
    if (![desc respondsToSelector:surfSel]) continue;
    id surfObj = ((id (*)(id, SEL))objc_msgSend)(desc, surfSel);
    if (!surfObj) continue;
    IOSurfaceRef surf = (__bridge IOSurfaceRef)surfObj;
    size_t w = IOSurfaceGetWidth(surf);
    size_t h = IOSurfaceGetHeight(surf);
    if (w == 0 || h == 0) continue;

    BOOL matchedScreenID = (gScreenID > 0 && screenIDForDescriptor(desc) == gScreenID);
    BOOL matched = matchesExpectedSize(w, h);
    int64_t area = (int64_t)w * (int64_t)h;
    if (bestMatchedScreenID && !matchedScreenID) continue;
    if (!bestMatchedScreenID && matchedScreenID) {
      bestDesc = desc;
      bestSurf = surf;
      bestArea = area;
      bestMatchedExpected = matched;
      bestMatchedScreenID = YES;
      continue;
    }
    if (bestMatchedExpected && !matched) continue;
    if ((!bestMatchedExpected && matched) || area > bestArea) {
      bestDesc = desc;
      bestSurf = surf;
      bestArea = area;
      bestMatchedExpected = matched;
    }
  }

  if (bestSurf) {
    if (gCachedSurface != bestSurf) {
      if (gCachedSurface) CFRelease(gCachedSurface);
      gCachedSurface = bestSurf;
      CFRetain(gCachedSurface);
    }
    gCachedDescriptor = bestDesc;
    gSourceResolvedAt = now;
    return gCachedSurface;
  }

  invalidateCachedSurface();
  return NULL;
}

static BOOL captureAndEncode(BOOL force, BOOL forceKeyframe, BOOL refreshSurface) {
  if (atomic_load(&gStop)) return YES;

  IOSurfaceRef surface = resolveActiveSurface(refreshSurface);
  if (!surface) return YES;

  uint32_t surfID = IOSurfaceGetID(surface);
  uint32_t seed = IOSurfaceGetSeed(surface);
  BOOL changed = (!gHasEncodedAny) || (surfID != gLastSurfaceID) || (seed != gLastSurfaceSeed);
  if (!changed && !force && !forceKeyframe) {
    return NO;
  }

  int32_t srcW = (int32_t)IOSurfaceGetWidth(surface);
  int32_t srcH = (int32_t)IOSurfaceGetHeight(surface);
  int32_t effW = (gRotateCW == 90 || gRotateCW == 270) ? srcH : srcW;
  int32_t effH = (gRotateCW == 90 || gRotateCW == 270) ? srcW : srcH;
  int32_t curW = 0, curH = 0;
  computeEncodedDimensions(effW, effH, &curW, &curH);
  if (curW <= 0 || curH <= 0) return YES;

  BOOL needKeyframe = forceKeyframe || !gHasEncodedAny || gForceReconfigure;
  if (!gEncoder || gForceReconfigure || curW != gEncW || curH != gEncH) {
    gForceReconfigure = NO;
    if (gEncoder) {
      VTCompressionSessionCompleteFrames(gEncoder, kCMTimeInvalid);
      VTCompressionSessionInvalidate(gEncoder);
      CFRelease(gEncoder);
      gEncoder = NULL;
    }
    gEncW = curW;
    gEncH = curH;
    gEncoder = createEncoder(gEncW, gEncH, gTargetFps);
    if (!gEncoder) {
      requestShutdown();
      return YES;
    }
    fprintf(stderr, "ready %dx%d\n", gEncW, gEncH);
    fflush(stderr);
    needKeyframe = YES;
  }

  CVPixelBufferRef pb = copySurfaceToPooledBuffer(surface, gEncW, gEncH);
  if (!pb) return YES;

  gLastSurfaceID = surfID;
  gLastSurfaceSeed = seed;
  gHasEncodedAny = YES;

  CFAbsoluteTime now = CFAbsoluteTimeGetCurrent();
  gLastEncodeTime = now;
  CMTime pts = CMTimeMake((int64_t)((now - gStartTime) * 1000000.0), 1000000);
  CMTime dur = CMTimeMake(1, gTargetFps);
  CFDictionaryRef frameProps = needKeyframe ? (__bridge CFDictionaryRef)gKeyframeProps : NULL;
  VTCompressionSessionEncodeFrame(gEncoder, pb, pts, dur, frameProps, NULL, NULL);
  CFRelease(pb);
  return YES;
}

static void handleFrameCallback(id sourceDesc) {
  if (atomic_load(&gStop)) return;
  BOOL refresh = (gCachedDescriptor != nil && sourceDesc != nil && sourceDesc != gCachedDescriptor);
  gRecheckGeneration++;
  uint64_t gen = gRecheckGeneration;
  if (captureAndEncode(NO, NO, refresh)) {
    return;
  }
  /* Frame callback can arrive slightly ahead of the IOSurface seed bump. */
  dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 4 * NSEC_PER_MSEC), gCaptureQueue, ^{
    if (atomic_load(&gStop) || gRecheckGeneration != gen) return;
    captureAndEncode(NO, NO, NO);
  });
}

static void unregisterAllCallbacks(void) {
  SEL unregSel = NSSelectorFromString(@"unregisterScreenCallbacksWithUUID:");
  for (id desc in gDescriptors) {
    NSValue *key = [NSValue valueWithNonretainedObject:desc];
    NSUUID *uuid = gCallbackUUIDs[key];
    if (uuid && [desc respondsToSelector:unregSel]) {
      ((void (*)(id, SEL, id))objc_msgSend)(desc, unregSel, uuid);
    }
  }
  [gCallbackUUIDs removeAllObjects];
}

static BOOL wireUpFramebuffer(void) {
  SEL updateSel = NSSelectorFromString(@"updateIOPorts");
  if ([gIOClient respondsToSelector:updateSel]) {
    ((void (*)(id, SEL))objc_msgSend)(gIOClient, updateSel);
  }

  unregisterAllCallbacks();
  invalidateCachedSurface();
  gDescriptors = findFramebufferDescriptors(gIOClient);
  if (gDescriptors.count == 0) return NO;

  SEL regSel = NSSelectorFromString(@"registerScreenCallbacksWithUUID:callbackQueue:frameCallback:surfacesChangedCallback:propertiesChangedCallback:");
  typedef void (*RegisterCallbacksFn)(id, SEL, NSUUID *, dispatch_queue_t, dispatch_block_t, dispatch_block_t, dispatch_block_t);

  BOOL registeredAny = NO;
  for (id desc in gDescriptors) {
    if (![desc respondsToSelector:regSel]) continue;
    NSUUID *uuid = [NSUUID UUID];
    gCallbackUUIDs[[NSValue valueWithNonretainedObject:desc]] = uuid;

    __weak id weakDesc = desc;
    dispatch_block_t onFrame = ^{
      handleFrameCallback(weakDesc);
    };
    dispatch_block_t onSurfacesChanged = ^{
      captureAndEncode(YES, NO, YES);
    };
    dispatch_block_t onPropertiesChanged = ^{};

    RegisterCallbacksFn fn = (RegisterCallbacksFn)objc_msgSend;
    fn(desc, regSel, uuid, gCaptureQueue, onFrame, onSurfacesChanged, onPropertiesChanged);
    registeredAny = YES;
  }

  captureAndEncode(YES, YES, YES);
  return registeredAny;
}

static void handleStdinLine(const char *line) {
  if (!line) return;
  int maxDim = -1, maxBr = -1, minBr = -1, bppMillis = -1;
  if (sscanf(line, "quality %d %d %d %d", &maxDim, &maxBr, &minBr, &bppMillis) == 4) {
    if (maxDim == 0 || (maxDim >= 320 && maxDim <= 4096)) {
      gMaxDim = maxDim;
    }
    if (maxBr >= 400000 && maxBr <= kAutoBitrateHardMax) {
      gMaxBitrate = maxBr;
    }
    if (minBr >= 200000 && minBr <= kAutoBitrateHardMax) {
      gMinBitrate = minBr;
    }
    if (bppMillis >= 10 && bppMillis <= 250) {
      gAutoBpp = (double)bppMillis / 1000.0;
    }
    gFixedBitrate = 0;
    gForceReconfigure = YES;
    captureAndEncode(YES, YES, NO);
    return;
  }
  if (sscanf(line, "bitrate %d %d %d", &maxBr, &minBr, &bppMillis) == 3) {
    if (maxBr >= 400000 && maxBr <= kAutoBitrateHardMax) {
      gMaxBitrate = maxBr;
    }
    if (minBr >= 200000 && minBr <= kAutoBitrateHardMax) {
      gMinBitrate = minBr;
    }
    if (bppMillis >= 10 && bppMillis <= 250) {
      gAutoBpp = (double)bppMillis / 1000.0;
    }
    gFixedBitrate = 0;
    if (gEncoder) {
      int32_t bitrate = computeTargetBitrate(gEncW, gEncH, gTargetFps);
      CFNumberRef brNum = CFNumberCreate(kCFAllocatorDefault, kCFNumberSInt32Type, &bitrate);
      if (brNum) {
        VTSessionSetProperty(gEncoder, kVTCompressionPropertyKey_AverageBitRate, brNum);
        CFRelease(brNum);
      }
      int32_t burstBytesPerQuarterSec = (int32_t)((double)bitrate / 8.0 * 0.25 * 1.25);
      if (burstBytesPerQuarterSec < 32000) burstBytesPerQuarterSec = 32000;
      NSArray *dataRateLimits = @[ @(burstBytesPerQuarterSec), @(0.25) ];
      VTSessionSetProperty(gEncoder, kVTCompressionPropertyKey_DataRateLimits, (__bridge CFArrayRef)dataRateLimits);
    }
  }
}

static void setupStdinControl(void) {
  int flags = fcntl(STDIN_FILENO, F_GETFL, 0);
  if (flags < 0) return;
  if (fcntl(STDIN_FILENO, F_SETFL, flags | O_NONBLOCK) < 0) return;

  NSMutableData *pending = [NSMutableData data];
  gStdinSource = dispatch_source_create(DISPATCH_SOURCE_TYPE_READ, STDIN_FILENO, 0, gCaptureQueue);
  if (!gStdinSource) return;
  dispatch_source_set_event_handler(gStdinSource, ^{
    if (atomic_load(&gStop)) return;
    char buf[512];
    for (;;) {
      ssize_t n = read(STDIN_FILENO, buf, sizeof(buf));
      if (n > 0) {
        [pending appendBytes:buf length:(size_t)n];
        const char *bytes = (const char *)pending.bytes;
        NSUInteger len = pending.length;
        NSUInteger start = 0;
        for (NSUInteger i = 0; i < len; i++) {
          if (bytes[i] == '\n') {
            NSUInteger lineLen = i - start;
            if (lineLen > 0 && lineLen < 256) {
              char line[256];
              memcpy(line, bytes + start, lineLen);
              line[lineLen] = '\0';
              handleStdinLine(line);
            }
            start = i + 1;
          }
        }
        if (start > 0) {
          [pending replaceBytesInRange:NSMakeRange(0, start) withBytes:NULL length:0];
        } else if (pending.length > 1024) {
          [pending setLength:0];
        }
      } else if (n == 0) {
        if (gStdinSource) {
          dispatch_source_cancel(gStdinSource);
          gStdinSource = NULL;
        }
        break;
      } else {
        if (errno == EINTR) continue;
        break;
      }
    }
  });
  dispatch_resume(gStdinSource);
}

int main(int argc, char **argv) {
  @autoreleasepool {
    if (argc < 2) {
      fprintf(stderr, "Usage: ios-video-stream <udid> [--fps 60] [--bitrate 0] [--max-bitrate 5000000] [--max-dim 1440]\n");
      return 2;
    }

    NSString *udidString = [NSString stringWithUTF8String:argv[1]];
    for (int i = 2; i < argc; i++) {
      if (strcmp(argv[i], "--fps") == 0 && i + 1 < argc) {
        int v = atoi(argv[++i]);
        if (v >= 1 && v <= 120) gTargetFps = v;
      } else if (strcmp(argv[i], "--bitrate") == 0 && i + 1 < argc) {
        int v = atoi(argv[++i]);
        if (v == 0) {
          gFixedBitrate = 0;
        } else if (v >= 200000 && v <= kAutoBitrateHardMax) {
          gFixedBitrate = v;
        }
      } else if (strcmp(argv[i], "--max-bitrate") == 0 && i + 1 < argc) {
        int v = atoi(argv[++i]);
        if (v >= 1000000 && v <= kAutoBitrateHardMax) {
          gMaxBitrate = v;
        }
      } else if (strcmp(argv[i], "--max-dim") == 0 && i + 1 < argc) {
        int v = atoi(argv[++i]);
        if (v == 0 || (v >= 320 && v <= 4096)) {
          gMaxDim = v;
        }
      } else if (strcmp(argv[i], "--screen-id") == 0 && i + 1 < argc) {
        int v = atoi(argv[++i]);
        if (v > 0) gScreenID = v;
      } else if (strcmp(argv[i], "--rotate") == 0 && i + 1 < argc) {
        int v = atoi(argv[++i]);
        if (v == 90 || v == 180 || v == 270) gRotateCW = v;
      }
    }

    const char *envMaxBr = getenv("MOTE_VIDEO_MAX_BITRATE");
    if (envMaxBr && envMaxBr[0] != '\0') {
      int v = atoi(envMaxBr);
      if (v >= 1000000 && v <= kAutoBitrateHardMax) {
        gMaxBitrate = v;
      }
    }
    const char *envMaxDim = getenv("MOTE_VIDEO_MAX_DIM");
    if (envMaxDim && envMaxDim[0] != '\0') {
      int v = atoi(envMaxDim);
      if (v == 0 || (v >= 320 && v <= 4096)) {
        gMaxDim = v;
      }
    }

    signal(SIGPIPE, SIG_IGN);
    signal(SIGTERM, SIG_IGN);
    signal(SIGINT, SIG_IGN);
    signal(SIGUSR1, SIG_IGN);

    void *csHandle = dlopen("/Library/Developer/PrivateFrameworks/CoreSimulator.framework/CoreSimulator", RTLD_NOW);
    if (!csHandle) {
      fprintf(stderr, "Failed to load CoreSimulator.framework: %s\n", dlerror());
      return 1;
    }

    Class ctxCls = objc_getClass("SimServiceContext");
    if (!ctxCls) {
      fprintf(stderr, "SimServiceContext class unavailable\n");
      return 1;
    }

    NSString *devDir = resolveDeveloperDir();
    NSError *err = nil;
    id (*msgCtx)(id, SEL, id, NSError **) = (void *)objc_msgSend;
    id ctx = msgCtx(ctxCls, @selector(sharedServiceContextForDeveloperDir:error:), devDir, &err);
    if (!ctx) {
      fprintf(stderr, "SimServiceContext failed: %s\n", [[err localizedDescription] UTF8String]);
      return 1;
    }

    id (*msgSet)(id, SEL, NSError **) = (void *)objc_msgSend;
    id deviceSet = msgSet(ctx, @selector(defaultDeviceSetWithError:), &err);
    if (!deviceSet) {
      fprintf(stderr, "defaultDeviceSetWithError failed: %s\n", [[err localizedDescription] UTF8String]);
      return 1;
    }

    NSDictionary *devicesByUDID = ((id (*)(id, SEL))objc_msgSend)(deviceSet, @selector(devicesByUDID));
    NSUUID *uuid = [[NSUUID alloc] initWithUUIDString:udidString];
    id device = uuid ? devicesByUDID[uuid] : nil;
    if (!device) {
      fprintf(stderr, "Simulator %s not found\n", [udidString UTF8String]);
      return 1;
    }

    gExpectedScreenSize = readMainScreenSize(device);
    gIOClient = ((id (*)(id, SEL))objc_msgSend)(device, @selector(io));
    if (!gIOClient) {
      fprintf(stderr, "Simulator %s has no IO client\n", [udidString UTF8String]);
      return 1;
    }

    gCallbackUUIDs = [NSMutableDictionary dictionary];
    gKeyframeProps = @{ (__bridge NSString *)kVTEncodeFrameOptionKey_ForceKeyFrame: @YES };
    gStartTime = CFAbsoluteTimeGetCurrent();
    gShutdownSem = dispatch_semaphore_create(0);

    dispatch_queue_attr_t qAttr = dispatch_queue_attr_make_with_qos_class(DISPATCH_QUEUE_SERIAL, QOS_CLASS_USER_INTERACTIVE, 0);
    gCaptureQueue = dispatch_queue_create("dev.mote.ios-video-stream", qAttr);

    /* Wait up to 4 s for a live framebuffer descriptor to appear on freshly booted sims. */
    __block BOOL eventDriven = NO;
    for (int attempt = 0; attempt < 40 && !atomic_load(&gStop); attempt++) {
      __block BOOL foundSurface = NO;
      dispatch_sync(gCaptureQueue, ^{
        eventDriven = wireUpFramebuffer();
        foundSurface = (gEncoder != NULL);
      });
      if (foundSurface) break;
      usleep(100000);
    }
    if (!gEncoder) {
      dispatch_sync(gCaptureQueue, ^{
        unregisterAllCallbacks();
        invalidateCachedSurface();
      });
      fprintf(stderr, "No active IOSurface found for simulator %s\n", [udidString UTF8String]);
      return 1;
    }

    /* Signal handlers on gCaptureQueue so SIGUSR1 forces an immediate IDR with zero timer delay. */
    gSigUsr1Source = dispatch_source_create(DISPATCH_SOURCE_TYPE_SIGNAL, SIGUSR1, 0, gCaptureQueue);
    dispatch_source_set_event_handler(gSigUsr1Source, ^{
      captureAndEncode(YES, YES, NO);
    });
    dispatch_resume(gSigUsr1Source);

    setupStdinControl();

    gSigTermSource = dispatch_source_create(DISPATCH_SOURCE_TYPE_SIGNAL, SIGTERM, 0, gCaptureQueue);
    dispatch_source_set_event_handler(gSigTermSource, ^{ requestShutdown(); });
    dispatch_resume(gSigTermSource);

    gSigIntSource = dispatch_source_create(DISPATCH_SOURCE_TYPE_SIGNAL, SIGINT, 0, gCaptureQueue);
    dispatch_source_set_event_handler(gSigIntSource, ^{ requestShutdown(); });
    dispatch_resume(gSigIntSource);

    /* 5 fps idle floor keeps static streams alive and self-heals stale descriptors. */
    gIdleTimer = dispatch_source_create(DISPATCH_SOURCE_TYPE_TIMER, 0, 0, gCaptureQueue);
    dispatch_source_set_timer(
      gIdleTimer,
      dispatch_time(DISPATCH_TIME_NOW, (int64_t)(kIdleIntervalSec * NSEC_PER_SEC)),
      (uint64_t)(kIdleIntervalSec * NSEC_PER_SEC),
      (uint64_t)(10 * NSEC_PER_MSEC)
    );
    dispatch_source_set_event_handler(gIdleTimer, ^{
      if (atomic_load(&gStop)) return;
      CFAbsoluteTime now = CFAbsoluteTimeGetCurrent();
      if ((now - gLastEncodeTime) >= kIdleIntervalSec) {
        captureAndEncode(YES, NO, NO);
        if (!gHasEncodedAny && (++gIdleZeroFrameTicks % 5 == 0)) {
          wireUpFramebuffer();
        }
      }
    });
    dispatch_resume(gIdleTimer);

    /* Fallback 60 fps timer only when registerScreenCallbacks is unavailable. */
    if (!eventDriven) {
      uint64_t intervalNs = (uint64_t)(NSEC_PER_SEC / (uint64_t)gTargetFps);
      gPollTimer = dispatch_source_create(DISPATCH_SOURCE_TYPE_TIMER, 0, 0, gCaptureQueue);
      dispatch_source_set_timer(
        gPollTimer,
        dispatch_time(DISPATCH_TIME_NOW, (int64_t)intervalNs),
        intervalNs,
        (uint64_t)(1 * NSEC_PER_MSEC)
      );
      dispatch_source_set_event_handler(gPollTimer, ^{
        if (atomic_load(&gStop)) return;
        captureAndEncode(NO, NO, NO);
      });
      dispatch_resume(gPollTimer);
    }

    /* Block main thread until SIGTERM/SIGINT or stdout pipe closes. */
    dispatch_semaphore_wait(gShutdownSem, DISPATCH_TIME_FOREVER);

    dispatch_sync(gCaptureQueue, ^{
      if (gIdleTimer) { dispatch_source_cancel(gIdleTimer); gIdleTimer = NULL; }
      if (gPollTimer) { dispatch_source_cancel(gPollTimer); gPollTimer = NULL; }
      if (gSigUsr1Source) { dispatch_source_cancel(gSigUsr1Source); gSigUsr1Source = NULL; }
      if (gStdinSource) { dispatch_source_cancel(gStdinSource); gStdinSource = NULL; }
      if (gSigTermSource) { dispatch_source_cancel(gSigTermSource); gSigTermSource = NULL; }
      if (gSigIntSource) { dispatch_source_cancel(gSigIntSource); gSigIntSource = NULL; }
      unregisterAllCallbacks();
      invalidateCachedSurface();
      if (gEncoder) {
        VTCompressionSessionCompleteFrames(gEncoder, kCMTimeInvalid);
        VTCompressionSessionInvalidate(gEncoder);
        CFRelease(gEncoder);
        gEncoder = NULL;
      }
      if (gTransfer) {
        VTPixelTransferSessionInvalidate(gTransfer);
        CFRelease(gTransfer);
        gTransfer = NULL;
      }
      if (gRotator) {
        VTPixelRotationSessionInvalidate(gRotator);
        CFRelease(gRotator);
        gRotator = NULL;
      }
      if (gPixelPool) {
        CVPixelBufferPoolRelease(gPixelPool);
        gPixelPool = NULL;
      }
      if (gRotPool) {
        CVPixelBufferPoolRelease(gRotPool);
        gRotPool = NULL;
      }
    });
  }
  return 0;
}
