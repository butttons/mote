/*
 * Zero-dependency macOS CoreSimulator IOSurface -> ImageIO / parallel PNG fast
 * screenshot helper.
 *
 * Reads the booted iOS simulator's live GPU framebuffer IOSurface directly from
 * CoreSimulator.framework (`SimDisplayIOSurfaceRenderable.framebufferSurface`)
 * and encodes it directly to PNG or JPEG in ~10-20ms (vs. ~500ms-1.5s for
 * `xcrun simctl io screenshot`).
 *
 * - For standard 32-bit BGRA/RGBA linear IOSurfaces requesting PNG, uses a
 *   standard RFC-1950/1951 8-slice GCD parallel zlib encoder (~14ms at 1206x2622).
 * - For JPEG or any non-BGRA/HDR/compressed IOSurface, uses ImageIO
 *   (`CGImageDestination`) with CoreImage fallback.
 *
 * Usage:
 *   ios-screenshot <udid> [--format png|jpeg] [--quality 0.85] [--out <path>]
 *   ios-screenshot <udid> --daemon
 *
 * Daemon mode protocol (stdin -> stdout):
 *   - Writes "ready\n" to stderr once CoreSimulator + IOSurface are initialized.
 *   - Each stdin line is optional JSON: {"format":"png"|"jpeg","quality":0.85,"out":"/path"}
 *     (an empty line or "{}" captures PNG and streams raw bytes on stdout).
 *   - On stdout:
 *     * If "out" was supplied: writes one JSON line:
 *       {"ok":true,"width":W,"height":H,"bytes":N,"format":"png","elapsedMs":M}\n
 *     * If "out" was omitted: writes one JSON header line followed immediately
 *       by N raw image bytes (zero base64 overhead).
 *     * On error: writes {"ok":false,"error":"...","elapsedMs":M}\n (0 trailing bytes).
 *
 * Compile:
 *   clang -O3 -fobjc-arc -framework Foundation -framework CoreGraphics \
 *     -framework ImageIO -framework IOSurface -framework CoreImage -lz \
 *     -o /tmp/ios-screenshot apps/cli/internal/daemon/native/ios-screenshot.m
 */

#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>
#import <CoreImage/CoreImage.h>
#import <ImageIO/ImageIO.h>
#import <IOSurface/IOSurface.h>
#import <objc/runtime.h>
#import <objc/message.h>
#import <dlfcn.h>
#import <errno.h>
#import <mach/mach_time.h>
#import <math.h>
#import <signal.h>
#import <stdatomic.h>
#import <stdio.h>
#import <stdlib.h>
#import <string.h>
#import <unistd.h>
#import <zlib.h>

/* SimDevice.state == 3 is Booted */
enum {
  kSimDeviceStateBooted = 3,
};

static _Atomic int gStop = 0;

static void handleTermSignal(int sig) {
  (void)sig;
  atomic_store(&gStop, 1);
}

static double nowMs(void) {
  static mach_timebase_info_data_t info;
  if (info.denom == 0) {
    mach_timebase_info(&info);
  }
  return (double)mach_absolute_time() * (double)info.numer / (double)info.denom / 1e6;
}

static double round2(double v) {
  if (!isfinite(v)) return 0.0;
  double r = round(v * 100.0) / 100.0;
  return (r == -0.0) ? 0.0 : r;
}

static BOOL writeAllFd(int fd, const void *buf, size_t len) {
  const uint8_t *p = (const uint8_t *)buf;
  while (len > 0) {
    ssize_t written = write(fd, p, len);
    if (written <= 0) {
      if (errno == EINTR) continue;
      atomic_store(&gStop, 1);
      return NO;
    }
    p += written;
    len -= (size_t)written;
  }
  return YES;
}

static BOOL writeJsonLineFd(int fd, NSDictionary *payload) {
  NSError *err = nil;
  NSData *json = [NSJSONSerialization dataWithJSONObject:payload options:0 error:&err];
  if (!json) {
    const char *fallback = "{\"ok\":false,\"elapsedMs\":0,\"error\":\"JSON serialization failed\"}\n";
    return writeAllFd(fd, fallback, strlen(fallback));
  }
  if (!writeAllFd(fd, json.bytes, json.length)) return NO;
  const char nl = '\n';
  return writeAllFd(fd, &nl, 1);
}

static NSString *resolveDeveloperDir(void) {
  const char *envDir = getenv("DEVELOPER_DIR");
  if (envDir && envDir[0] != '\0' && access(envDir, R_OK | X_OK) == 0) {
    return [NSString stringWithUTF8String:envDir];
  }
  const char *defaultXcode = "/Applications/Xcode.app/Contents/Developer";
  if (access(defaultXcode, R_OK | X_OK) == 0) {
    return [NSString stringWithUTF8String:defaultXcode];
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
  return [NSString stringWithUTF8String:defaultXcode];
}

static void *loadCoreSimulator(NSString *devDir) {
  NSArray<NSString *> *candidates = @[
    @"/Library/Developer/PrivateFrameworks/CoreSimulator.framework/CoreSimulator",
    [devDir stringByAppendingPathComponent:@"Library/PrivateFrameworks/CoreSimulator.framework/CoreSimulator"],
    @"/Applications/Xcode.app/Contents/Developer/Library/PrivateFrameworks/CoreSimulator.framework/CoreSimulator",
  ];
  for (NSString *candidate in candidates) {
    void *handle = dlopen([candidate UTF8String], RTLD_NOW);
    if (handle) return handle;
  }
  return NULL;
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

static IOSurfaceRef findActiveSurface(id io, id *outDisplayDesc) {
  Protocol *ioSurfProto = objc_getProtocol("SimDisplayIOSurfaceRenderable");
  if (!ioSurfProto) return NULL;
  NSArray *ports = ((id (*)(id, SEL))objc_msgSend)(io, @selector(ioPorts));
  id fallbackDesc = nil;
  IOSurfaceRef fallbackSurf = NULL;
  for (id port in ports) {
    id desc = ((id (*)(id, SEL))objc_msgSend)(port, @selector(descriptor));
    if (!desc || ![desc conformsToProtocol:ioSurfProto]) continue;
    id surfObj = ((id (*)(id, SEL))objc_msgSend)(desc, @selector(framebufferSurface));
    if (!surfObj) continue;
    IOSurfaceRef surf = (__bridge IOSurfaceRef)surfObj;
    if (IOSurfaceGetWidth(surf) > 0 && IOSurfaceGetHeight(surf) > 0) {
      if (gScreenID > 0) {
        if (screenIDForDescriptor(desc) == gScreenID) {
          if (outDisplayDesc) *outDisplayDesc = desc;
          CFRetain(surf);
          return surf;
        }
        if (!fallbackSurf) {
          fallbackDesc = desc;
          fallbackSurf = surf;
          CFRetain(fallbackSurf);
        }
        continue;
      }
      if (outDisplayDesc) *outDisplayDesc = desc;
      CFRetain(surf);
      return surf;
    }
  }
  if (fallbackSurf && gScreenID <= 0) {
    if (outDisplayDesc) *outDisplayDesc = fallbackDesc;
    return fallbackSurf;
  }
  if (fallbackSurf) {
    if (outDisplayDesc) *outDisplayDesc = fallbackDesc;
    return fallbackSurf;
  }
  return NULL;
}

static IOSurfaceRef currentSurface(id io, id *ioDisplayDesc) {
  if (ioDisplayDesc && *ioDisplayDesc) {
    if (gScreenID <= 0 || screenIDForDescriptor(*ioDisplayDesc) == gScreenID) {
      id surfObj = ((id (*)(id, SEL))objc_msgSend)(*ioDisplayDesc, @selector(framebufferSurface));
      if (surfObj) {
        IOSurfaceRef surf = (__bridge IOSurfaceRef)surfObj;
        if (IOSurfaceGetWidth(surf) > 0 && IOSurfaceGetHeight(surf) > 0) {
          CFRetain(surf);
          return surf;
        }
      }
    }
  }
  return findActiveSurface(io, ioDisplayDesc);
}

static inline void writeBE32(uint8_t *p, uint32_t v) {
  p[0] = (uint8_t)((v >> 24) & 0xFF);
  p[1] = (uint8_t)((v >> 16) & 0xFF);
  p[2] = (uint8_t)((v >> 8) & 0xFF);
  p[3] = (uint8_t)(v & 0xFF);
}

static void appendPngChunk(NSMutableData *out, const char type[4], const void *data, size_t len) {
  uint8_t hdr[8];
  writeBE32(hdr, (uint32_t)len);
  memcpy(hdr + 4, type, 4);
  [out appendBytes:hdr length:8];
  if (len > 0) [out appendBytes:data length:len];
  uLong crc = crc32(0L, Z_NULL, 0);
  crc = crc32(crc, (const Bytef *)type, 4);
  if (len > 0) crc = crc32(crc, (const Bytef *)data, (uInt)len);
  uint8_t crcBuf[4];
  writeBE32(crcBuf, (uint32_t)crc);
  [out appendBytes:crcBuf length:4];
}

typedef struct {
  uint8_t *outBuf;
  size_t outLen;
  uLong adler;
  size_t rawLen;
  int ok;
} PngSliceResult;

static NSMutableData *encodeFastParallelPNG(const uint8_t *base,
                                            size_t w,
                                            size_t h,
                                            size_t bpr,
                                            BOOL isBGRA) {
  const size_t numSlices = (h >= 256) ? 8 : 1;
  PngSliceResult slices[8];
  memset(slices, 0, sizeof(slices));
  PngSliceResult *slicesPtr = slices;
  const size_t rowBytes = 1 + w * 3;

  dispatch_apply(numSlices, dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^(size_t idx) {
    size_t yStart = (h * idx) / numSlices;
    size_t yEnd = (h * (idx + 1)) / numSlices;
    size_t rows = yEnd - yStart;
    size_t rawLen = rows * rowBytes;
    uint8_t *raw = (uint8_t *)malloc(rawLen);
    if (!raw) return;

    for (size_t r = 0; r < rows; r++) {
      const uint8_t *src = base + (yStart + r) * bpr;
      uint8_t *dst = raw + r * rowBytes;
      *dst++ = 0; /* PNG filter type 0 (None) */
      if (isBGRA) {
        for (size_t x = 0; x < w; x++) {
          dst[0] = src[2];
          dst[1] = src[1];
          dst[2] = src[0];
          dst += 3;
          src += 4;
        }
      } else {
        for (size_t x = 0; x < w; x++) {
          dst[0] = src[0];
          dst[1] = src[1];
          dst[2] = src[2];
          dst += 3;
          src += 4;
        }
      }
    }

    uLong adler = adler32(1L, raw, (uInt)rawLen);
    z_stream zs;
    memset(&zs, 0, sizeof(zs));
    /* Raw deflate stream (windowBits = -15), Z_BEST_SPEED (level 1) */
    if (deflateInit2(&zs, 1, Z_DEFLATED, -15, 8, Z_DEFAULT_STRATEGY) != Z_OK) {
      free(raw);
      return;
    }
    size_t cap = (size_t)deflateBound(&zs, (uLong)rawLen) + 64;
    uint8_t *out = (uint8_t *)malloc(cap);
    if (!out) {
      deflateEnd(&zs);
      free(raw);
      return;
    }
    zs.next_in = raw;
    zs.avail_in = (uInt)rawLen;
    zs.next_out = out;
    zs.avail_out = (uInt)cap;
    int flush = (idx + 1 == numSlices) ? Z_FINISH : Z_SYNC_FLUSH;
    int rc = deflate(&zs, flush);
    size_t outLen = zs.total_out;
    deflateEnd(&zs);
    free(raw);

    if ((flush == Z_FINISH && rc == Z_STREAM_END) || (flush == Z_SYNC_FLUSH && rc == Z_OK)) {
      slicesPtr[idx].outBuf = out;
      slicesPtr[idx].outLen = outLen;
      slicesPtr[idx].adler = adler;
      slicesPtr[idx].rawLen = rawLen;
      slicesPtr[idx].ok = 1;
    } else {
      free(out);
    }
  });

  size_t totalZlibLen = 2 + 4; /* 2-byte zlib header + 4-byte Adler-32 trailer */
  for (size_t i = 0; i < numSlices; i++) {
    if (!slices[i].ok) {
      for (size_t j = 0; j < numSlices; j++) free(slices[j].outBuf);
      return nil;
    }
    totalZlibLen += slices[i].outLen;
  }

  NSMutableData *png = [NSMutableData dataWithCapacity:totalZlibLen + 64];
  static const uint8_t kPngSig[8] = { 0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A };
  [png appendBytes:kPngSig length:8];

  uint8_t ihdr[13];
  writeBE32(ihdr, (uint32_t)w);
  writeBE32(ihdr + 4, (uint32_t)h);
  ihdr[8] = 8; /* bit depth */
  ihdr[9] = 2; /* color type: truecolor RGB */
  ihdr[10] = 0;
  ihdr[11] = 0;
  ihdr[12] = 0;
  appendPngChunk(png, "IHDR", ihdr, sizeof(ihdr));

  uint8_t idatHdr[10];
  writeBE32(idatHdr, (uint32_t)totalZlibLen);
  memcpy(idatHdr + 4, "IDAT", 4);
  idatHdr[8] = 0x78; /* CMF: deflate, 32K window */
  idatHdr[9] = 0x01; /* FLG: fastest level, FCHECK valid (0x7801 % 31 == 0) */
  [png appendBytes:idatHdr length:10];

  uLong crc = crc32(0L, Z_NULL, 0);
  crc = crc32(crc, (const Bytef *)(idatHdr + 4), 6);

  uLong combinedAdler = slices[0].adler;
  for (size_t i = 0; i < numSlices; i++) {
    [png appendBytes:slices[i].outBuf length:slices[i].outLen];
    crc = crc32(crc, slices[i].outBuf, (uInt)slices[i].outLen);
    if (i > 0) {
      combinedAdler = adler32_combine(combinedAdler, slices[i].adler, (z_off_t)slices[i].rawLen);
    }
    free(slices[i].outBuf);
  }

  uint8_t adlerBuf[4];
  writeBE32(adlerBuf, (uint32_t)combinedAdler);
  [png appendBytes:adlerBuf length:4];
  crc = crc32(crc, adlerBuf, 4);

  uint8_t crcBuf[4];
  writeBE32(crcBuf, (uint32_t)crc);
  [png appendBytes:crcBuf length:4];

  appendPngChunk(png, "IEND", NULL, 0);
  return png;
}

static int gRotateCW = 0;

static uint8_t *rotateBGRA90CW(const uint8_t *src, size_t w, size_t h, size_t srcBpr) {
  size_t dstW = h;
  size_t dstH = w;
  uint8_t *dst = (uint8_t *)malloc(dstW * dstH * 4);
  if (!dst) return NULL;
  for (size_t y = 0; y < h; y++) {
    const uint32_t *srcRow = (const uint32_t *)(src + y * srcBpr);
    size_t dstX = h - 1 - y;
    for (size_t x = 0; x < w; x++) {
      ((uint32_t *)dst)[x * dstW + dstX] = srcRow[x];
    }
  }
  return dst;
}

static BOOL encodeSurface(IOSurfaceRef surface,
                          NSString *format,
                          double quality,
                          CGColorSpaceRef srgbSpace,
                          CIContext * __strong *ciCtxSlot,
                          NSMutableData * __strong *outData,
                          size_t *outWidth,
                          size_t *outHeight,
                          NSString * __strong *outError) {
  if (!surface) {
    if (outError) *outError = @"No active IOSurface";
    return NO;
  }

  size_t width = IOSurfaceGetWidth(surface);
  size_t height = IOSurfaceGetHeight(surface);
  if (width == 0 || height == 0) {
    if (outError) *outError = @"IOSurface has zero dimensions";
    return NO;
  }

  BOOL isJpeg = [format isEqualToString:@"jpeg"] || [format isEqualToString:@"jpg"];
  OSType pixFmt = IOSurfaceGetPixelFormat(surface);
  BOOL isBGRA = (pixFmt == 0x42475241); /* 'BGRA' / kCVPixelFormatType_32BGRA */
  BOOL isRGBA = (pixFmt == 0x52474241); /* 'RGBA' / kCVPixelFormatType_32RGBA */

  /* Ultra-fast parallel lossless PNG path for linear 32-bit BGRA/RGBA IOSurfaces (~14ms) */
  if (!isJpeg && (isBGRA || isRGBA)) {
    if (IOSurfaceLock(surface, kIOSurfaceLockReadOnly, NULL) == kIOReturnSuccess) {
      const uint8_t *base = (const uint8_t *)IOSurfaceGetBaseAddress(surface);
      size_t bpr = IOSurfaceGetBytesPerRow(surface);
      size_t allocSize = IOSurfaceGetAllocSize(surface);
      NSMutableData *fastPng = nil;
      if (base != NULL && bpr >= width * 4 && allocSize >= bpr * height) {
        if (gRotateCW == 90) {
          uint8_t *rotBuf = rotateBGRA90CW(base, width, height, bpr);
          if (rotBuf) {
            fastPng = encodeFastParallelPNG(rotBuf, height, width, height * 4, isBGRA);
            free(rotBuf);
            if (fastPng && fastPng.length > 0) {
              IOSurfaceUnlock(surface, kIOSurfaceLockReadOnly, NULL);
              if (outData) *outData = fastPng;
              if (outWidth) *outWidth = height;
              if (outHeight) *outHeight = width;
              return YES;
            }
          }
        } else {
          fastPng = encodeFastParallelPNG(base, width, height, bpr, isBGRA);
        }
      }
      IOSurfaceUnlock(surface, kIOSurfaceLockReadOnly, NULL);
      if (fastPng && fastPng.length > 0) {
        if (outData) *outData = fastPng;
        if (outWidth) *outWidth = width;
        if (outHeight) *outHeight = height;
        return YES;
      }
    }
  }

  /* ImageIO CGImageDestination path (JPEG, or non-BGRA/HDR/compressed IOSurface fallback) */
  CGImageRef cgImage = NULL;
  BOOL lockedForDirect = NO;

  if (isBGRA || isRGBA) {
    if (IOSurfaceLock(surface, kIOSurfaceLockReadOnly, NULL) == kIOReturnSuccess) {
      void *base = IOSurfaceGetBaseAddress(surface);
      size_t bpr = IOSurfaceGetBytesPerRow(surface);
      size_t allocSize = IOSurfaceGetAllocSize(surface);
      if (base != NULL && bpr >= width * 4 && allocSize >= bpr * height) {
        CGBitmapInfo bitmapInfo = isBGRA
          ? (kCGBitmapByteOrder32Little | kCGImageAlphaNoneSkipFirst)
          : (kCGBitmapByteOrder32Big | kCGImageAlphaNoneSkipLast);
        CGDataProviderRef provider = CGDataProviderCreateWithData(NULL, base, bpr * height, NULL);
        if (provider) {
          cgImage = CGImageCreate(
            width,
            height,
            8,
            32,
            bpr,
            srgbSpace,
            bitmapInfo,
            provider,
            NULL,
            false,
            kCGRenderingIntentDefault
          );
          CGDataProviderRelease(provider);
        }
      }
      if (cgImage) {
        lockedForDirect = YES;
      } else {
        IOSurfaceUnlock(surface, kIOSurfaceLockReadOnly, NULL);
      }
    }
  }

  if (!cgImage) {
    if (!*ciCtxSlot) {
      *ciCtxSlot = [CIContext contextWithOptions:@{
        kCIContextWorkingColorSpace: (__bridge id)srgbSpace,
        kCIContextOutputColorSpace: (__bridge id)srgbSpace,
      }];
    }
    CIImage *ciImage = [CIImage imageWithIOSurface:surface];
    if (ciImage) {
      cgImage = [*ciCtxSlot createCGImage:ciImage fromRect:ciImage.extent];
    }
  }

  if (!cgImage) {
    if (lockedForDirect) {
      IOSurfaceUnlock(surface, kIOSurfaceLockReadOnly, NULL);
    }
    if (outError) *outError = @"Failed to create CGImage from IOSurface";
    return NO;
  }

  CFStringRef uti = isJpeg ? CFSTR("public.jpeg") : CFSTR("public.png");
  NSMutableData *buf = [NSMutableData dataWithCapacity:isJpeg ? (256 * 1024) : (512 * 1024)];
  CGImageDestinationRef dest = CGImageDestinationCreateWithData((__bridge CFMutableDataRef)buf, uti, 1, NULL);
  if (!dest) {
    CGImageRelease(cgImage);
    if (lockedForDirect) {
      IOSurfaceUnlock(surface, kIOSurfaceLockReadOnly, NULL);
    }
    if (outError) *outError = @"CGImageDestinationCreateWithData failed";
    return NO;
  }

  NSDictionary *props = nil;
  if (isJpeg) {
    double q = (quality > 0.0 && quality <= 1.0) ? quality : 0.85;
    props = @{
      (__bridge NSString *)kCGImageDestinationLossyCompressionQuality: @(q),
    };
  } else {
    props = @{
      (__bridge NSString *)kCGImagePropertyPNGDictionary: @{
        (__bridge NSString *)kCGImagePropertyPNGCompressionFilter: @(IMAGEIO_PNG_FILTER_NONE),
      },
    };
  }

  CGImageDestinationAddImage(dest, cgImage, (__bridge CFDictionaryRef)props);
  BOOL ok = CGImageDestinationFinalize(dest);
  CFRelease(dest);
  CGImageRelease(cgImage);
  if (lockedForDirect) {
    IOSurfaceUnlock(surface, kIOSurfaceLockReadOnly, NULL);
  }

  if (!ok || buf.length == 0) {
    if (outError) *outError = @"CGImageDestinationFinalize failed";
    return NO;
  }

  if (outData) *outData = buf;
  if (outWidth) *outWidth = width;
  if (outHeight) *outHeight = height;
  return YES;
}

int main(int argc, char **argv) {
  @autoreleasepool {
    double procStartMs = nowMs();

    if (argc < 2) {
      fprintf(stderr, "Usage: ios-screenshot <udid> [--daemon] [--format png|jpeg] [--quality 0.85] [--out <path>]\n");
      return 2;
    }

    NSString *udidString = [NSString stringWithUTF8String:argv[1]];
    BOOL daemonMode = NO;
    NSString *format = @"png";
    double quality = 0.85;
    NSString *outPath = nil;

    for (int i = 2; i < argc; i++) {
      if (strcmp(argv[i], "--daemon") == 0) {
        daemonMode = YES;
      } else if (strcmp(argv[i], "--format") == 0 && i + 1 < argc) {
        NSString *f = [[NSString stringWithUTF8String:argv[++i]] lowercaseString];
        if ([f isEqualToString:@"jpeg"] || [f isEqualToString:@"jpg"]) {
          format = @"jpeg";
        } else {
          format = @"png";
        }
      } else if (strcmp(argv[i], "--quality") == 0 && i + 1 < argc) {
        double q = atof(argv[++i]);
        if (isfinite(q) && q > 0.0 && q <= 1.0) quality = q;
      } else if (strcmp(argv[i], "--out") == 0 && i + 1 < argc) {
        outPath = [NSString stringWithUTF8String:argv[++i]];
      } else if (strcmp(argv[i], "--screen-id") == 0 && i + 1 < argc) {
        int sid = atoi(argv[++i]);
        if (sid > 0) gScreenID = sid;
      } else if (strcmp(argv[i], "--rotate") == 0 && i + 1 < argc) {
        int rot = atoi(argv[++i]);
        if (rot == 0 || rot == 90 || rot == 180 || rot == 270) gRotateCW = rot;
      }
    }

    signal(SIGPIPE, SIG_IGN);
    struct sigaction sa;
    memset(&sa, 0, sizeof(sa));
    sa.sa_handler = handleTermSignal;
    sa.sa_flags = 0; /* Do not set SA_RESTART so SIGTERM/SIGINT unblocks fgets() */
    sigaction(SIGTERM, &sa, NULL);
    sigaction(SIGINT, &sa, NULL);

    NSString *devDir = resolveDeveloperDir();
    void *csHandle = loadCoreSimulator(devDir);
    if (!csHandle) {
      fprintf(stderr, "Failed to load CoreSimulator.framework\n");
      return 1;
    }

    Class ctxCls = objc_getClass("SimServiceContext");
    if (!ctxCls) {
      fprintf(stderr, "SimServiceContext class unavailable\n");
      return 1;
    }

    NSError *err = nil;
    id ctx = ((id (*)(id, SEL, id, NSError **))objc_msgSend)(
      ctxCls, @selector(sharedServiceContextForDeveloperDir:error:), devDir, &err
    );
    if (!ctx) {
      fprintf(stderr, "SimServiceContext failed: %s\n", [[err localizedDescription] UTF8String]);
      return 1;
    }

    id deviceSet = ((id (*)(id, SEL, NSError **))objc_msgSend)(ctx, @selector(defaultDeviceSetWithError:), &err);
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

    if ([device respondsToSelector:@selector(state)]) {
      NSUInteger state = ((NSUInteger (*)(id, SEL))objc_msgSend)(device, @selector(state));
      if (state != kSimDeviceStateBooted) {
        fprintf(stderr, "Simulator %s is not booted (state=%lu)\n", [udidString UTF8String], (unsigned long)state);
        return 1;
      }
    }

    id io = ((id (*)(id, SEL))objc_msgSend)(device, @selector(io));
    if (!io) {
      fprintf(stderr, "Simulator %s has no IO client\n", [udidString UTF8String]);
      return 1;
    }

    id displayDesc = nil;
    IOSurfaceRef initialSurf = NULL;
    for (int attempt = 0; attempt < 30 && !atomic_load(&gStop); attempt++) {
      initialSurf = findActiveSurface(io, &displayDesc);
      if (initialSurf) break;
      usleep(100000);
    }
    if (!initialSurf) {
      fprintf(stderr, "No active IOSurface found for simulator %s\n", [udidString UTF8String]);
      return 1;
    }

    CGColorSpaceRef srgbSpace = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
    if (!srgbSpace) {
      srgbSpace = CGColorSpaceCreateDeviceRGB();
    }
    CIContext *ciCtx = nil;

    if (!daemonMode) {
      NSMutableData *imgData = nil;
      size_t width = 0, height = 0;
      NSString *encErr = nil;
      BOOL ok = encodeSurface(initialSurf, format, quality, srgbSpace, &ciCtx, &imgData, &width, &height, &encErr);
      CFRelease(initialSurf);
      CGColorSpaceRelease(srgbSpace);
      if (!ok) {
        fprintf(stderr, "Screenshot encode failed: %s\n", [encErr UTF8String]);
        return 1;
      }
      if (outPath) {
        NSError *writeErr = nil;
        if (![imgData writeToFile:outPath options:0 error:&writeErr]) {
          fprintf(stderr, "Failed to write %s: %s\n", [outPath UTF8String], [[writeErr localizedDescription] UTF8String]);
          return 1;
        }
        writeJsonLineFd(STDOUT_FILENO, @{
          @"ok": @YES,
          @"width": @(width),
          @"height": @(height),
          @"bytes": @(imgData.length),
          @"format": format,
          @"elapsedMs": @(round2(nowMs() - procStartMs)),
        });
      } else {
        if (!writeAllFd(STDOUT_FILENO, imgData.bytes, imgData.length)) {
          return 1;
        }
      }
      return 0;
    }

    CFRelease(initialSurf);

    /* Persistent daemon mode: ready on stderr, NDJSON requests on stdin */
    fprintf(stderr, "ready\n");
    fflush(stderr);

    char lineBuf[4096];
    while (!atomic_load(&gStop) && fgets(lineBuf, sizeof(lineBuf), stdin) != NULL) {
      @autoreleasepool {
        double reqStartMs = nowMs();
        NSString *reqFormat = @"png";
        double reqQuality = 0.85;
        NSString *reqOutPath = nil;

        NSString *lineStr = [[NSString stringWithUTF8String:lineBuf]
          stringByTrimmingCharactersInSet:[NSCharacterSet whitespaceAndNewlineCharacterSet]];
        if (lineStr.length > 0 && [lineStr hasPrefix:@"{"]) {
          NSData *lineData = [lineStr dataUsingEncoding:NSUTF8StringEncoding];
          id parsed = [NSJSONSerialization JSONObjectWithData:lineData options:0 error:nil];
          if ([parsed isKindOfClass:[NSDictionary class]]) {
            NSDictionary *dict = (NSDictionary *)parsed;
            id fObj = dict[@"format"];
            if ([fObj isKindOfClass:[NSString class]]) {
              NSString *fl = [(NSString *)fObj lowercaseString];
              if ([fl isEqualToString:@"jpeg"] || [fl isEqualToString:@"jpg"]) {
                reqFormat = @"jpeg";
              }
            }
            id qObj = dict[@"quality"];
            if ([qObj isKindOfClass:[NSNumber class]]) {
              double q = [(NSNumber *)qObj doubleValue];
              if (isfinite(q) && q > 0.0 && q <= 1.0) reqQuality = q;
            }
            id oObj = dict[@"out"];
            if ([oObj isKindOfClass:[NSString class]] && [(NSString *)oObj length] > 0) {
              reqOutPath = (NSString *)oObj;
            }
            id sidObj = dict[@"screenId"];
            if ([sidObj isKindOfClass:[NSNumber class]]) {
              int sid = [(NSNumber *)sidObj intValue];
              if (sid >= 0) gScreenID = sid;
            }
            id rotObj = dict[@"rotate"];
            if ([rotObj isKindOfClass:[NSNumber class]]) {
              int rot = [(NSNumber *)rotObj intValue];
              if (rot == 0 || rot == 90 || rot == 180 || rot == 270) gRotateCW = rot;
            } else {
              gRotateCW = 0;
            }
          }
        }

        IOSurfaceRef surf = currentSurface(io, &displayDesc);
        if (!surf) {
          writeJsonLineFd(STDOUT_FILENO, @{
            @"ok": @NO,
            @"elapsedMs": @(round2(nowMs() - reqStartMs)),
            @"error": @"No active IOSurface for simulator",
          });
          continue;
        }

        NSMutableData *imgData = nil;
        size_t width = 0, height = 0;
        NSString *encErr = nil;
        BOOL ok = encodeSurface(surf, reqFormat, reqQuality, srgbSpace, &ciCtx, &imgData, &width, &height, &encErr);
        CFRelease(surf);

        if (!ok) {
          writeJsonLineFd(STDOUT_FILENO, @{
            @"ok": @NO,
            @"elapsedMs": @(round2(nowMs() - reqStartMs)),
            @"error": encErr ?: @"Screenshot encode failed",
          });
          continue;
        }

        if (reqOutPath) {
          NSError *writeErr = nil;
          if (![imgData writeToFile:reqOutPath options:0 error:&writeErr]) {
            writeJsonLineFd(STDOUT_FILENO, @{
              @"ok": @NO,
              @"elapsedMs": @(round2(nowMs() - reqStartMs)),
              @"error": writeErr ? [writeErr localizedDescription] : @"Failed to write output file",
            });
            continue;
          }
          writeJsonLineFd(STDOUT_FILENO, @{
            @"ok": @YES,
            @"width": @(width),
            @"height": @(height),
            @"bytes": @(imgData.length),
            @"format": reqFormat,
            @"elapsedMs": @(round2(nowMs() - reqStartMs)),
          });
        } else {
          BOOL hdrOk = writeJsonLineFd(STDOUT_FILENO, @{
            @"ok": @YES,
            @"width": @(width),
            @"height": @(height),
            @"bytes": @(imgData.length),
            @"format": reqFormat,
            @"elapsedMs": @(round2(nowMs() - reqStartMs)),
          });
          if (!hdrOk || !writeAllFd(STDOUT_FILENO, imgData.bytes, imgData.length)) {
            break;
          }
        }
      }
    }

    CGColorSpaceRelease(srgbSpace);
  }
  return 0;
}
