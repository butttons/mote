/*
 * Zero-dependency macOS CoreSimulator / SimulatorKit IOSurface framebuffer
 * capture helper.
 *
 * Attaches to a booted iOS simulator's SimDevice framebuffer via dynamically
 * loaded CoreSimulator.framework + SimulatorKit.framework
 * (`SimDisplayIOSurfaceRenderable.framebufferSurface`) and writes a PNG via
 * ImageIO.
 *
 * Usage:
 *   ios-frame-capture <udid> <out.png>
 *
 * Success writes one JSON line to stdout:
 *   {"ok":true,"out":"...","width":W,"height":H,"bytes":N,"elapsedMs":M}
 *
 * Any failure (including an unavailable framebuffer) writes one JSON error
 * line to stdout and exits non-zero so the daemon can fall back to
 * `xcrun simctl io screenshot`:
 *   {"ok":false,"error":"...","elapsedMs":M}
 *
 * Exit codes:
 *   0  success
 *   1  capture / encode / write failure
 *   2  usage error
 *
 * Compile:
 *   clang -O2 -fobjc-arc -framework Foundation -framework CoreGraphics \
 *     -framework ImageIO -framework IOSurface \
 *     -o /tmp/ios-frame-capture \
 *     apps/cli/internal/daemon/native/ios-frame-capture.m
 */

#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>
#import <ImageIO/ImageIO.h>
#import <IOSurface/IOSurface.h>
#import <objc/runtime.h>
#import <objc/message.h>
#import <dlfcn.h>
#import <mach/mach_time.h>
#import <math.h>
#import <signal.h>
#import <stdio.h>
#import <stdlib.h>
#import <string.h>
#import <unistd.h>

/* SimDevice.state == 3 is Booted */
enum {
  kSimDeviceStateBooted = 3,
};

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

static void writeJsonLine(NSDictionary *payload) {
  NSError *err = nil;
  NSData *json = [NSJSONSerialization dataWithJSONObject:payload options:0 error:&err];
  if (json) {
    fwrite(json.bytes, 1, json.length, stdout);
  } else {
    fputs("{\"ok\":false,\"error\":\"JSON serialization failed\"}", stdout);
  }
  fputc('\n', stdout);
  fflush(stdout);
}

static void writeErrorJson(double startMs, NSString *message) {
  writeJsonLine(@{
    @"ok": @NO,
    @"error": message ?: @"Unknown error",
    @"elapsedMs": @(round2(nowMs() - startMs)),
  });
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

static void *loadSimulatorKit(NSString *devDir) {
  NSString *contentsDir = [devDir stringByDeletingLastPathComponent];
  NSArray<NSString *> *candidates = @[
    [contentsDir stringByAppendingPathComponent:@"SharedFrameworks/SimulatorKit.framework/SimulatorKit"],
    [devDir stringByAppendingPathComponent:@"Library/PrivateFrameworks/SimulatorKit.framework/SimulatorKit"],
    @"/Applications/Xcode.app/Contents/SharedFrameworks/SimulatorKit.framework/SimulatorKit",
    @"/Library/Developer/PrivateFrameworks/SimulatorKit.framework/SimulatorKit",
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
  if (![io respondsToSelector:@selector(ioPorts)]) return NULL;
  id portsObj = ((id (*)(id, SEL))objc_msgSend)(io, @selector(ioPorts));
  if (![portsObj isKindOfClass:[NSArray class]]) return NULL;

  Protocol *ioSurfProto = objc_getProtocol("SimDisplayIOSurfaceRenderable");
  id fallbackDesc = nil;
  IOSurfaceRef fallbackSurf = NULL;
  for (id port in (NSArray *)portsObj) {
    if (![port respondsToSelector:@selector(descriptor)]) continue;
    id desc = ((id (*)(id, SEL))objc_msgSend)(port, @selector(descriptor));
    if (!desc) continue;
    if (ioSurfProto && ![desc conformsToProtocol:ioSurfProto]) continue;
    if (![desc respondsToSelector:@selector(framebufferSurface)]) continue;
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
  if (fallbackSurf) {
    if (outDisplayDesc) *outDisplayDesc = fallbackDesc;
    return fallbackSurf;
  }
  return NULL;
}

static BOOL writeSurfacePNG(IOSurfaceRef surface,
                            NSString *outPath,
                            size_t *outWidth,
                            size_t *outHeight,
                            size_t *outBytes,
                            NSString **outError) {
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

  OSType pixFmt = IOSurfaceGetPixelFormat(surface);
  BOOL isBGRA = (pixFmt == 0x42475241); /* 'BGRA' */
  BOOL isRGBA = (pixFmt == 0x52474241); /* 'RGBA' */
  if (!isBGRA && !isRGBA) {
    if (outError) {
      *outError = [NSString stringWithFormat:@"Unsupported IOSurface pixel format 0x%08x",
                                                 (unsigned int)pixFmt];
    }
    return NO;
  }

  IOReturn lockStatus = IOSurfaceLock(surface, kIOSurfaceLockReadOnly, NULL);
  if (lockStatus != kIOReturnSuccess) {
    if (outError) {
      *outError = [NSString stringWithFormat:@"Failed to lock IOSurface (0x%x)", (unsigned int)lockStatus];
    }
    return NO;
  }

  BOOL ok = NO;
  CGColorSpaceRef colorSpace = NULL;
  CGDataProviderRef provider = NULL;
  CGImageRef image = NULL;
  CGImageDestinationRef dest = NULL;
  NSMutableData *buf = nil;
  NSDictionary *props = nil;
  NSError *writeErr = nil;

  void *base = IOSurfaceGetBaseAddress(surface);
  size_t bpr = IOSurfaceGetBytesPerRow(surface);
  size_t allocSize = IOSurfaceGetAllocSize(surface);
  if (base == NULL || bpr < width * 4 || allocSize < bpr * height) {
    if (outError) *outError = @"IOSurface memory layout is invalid";
    goto cleanup;
  }

  colorSpace = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
  if (!colorSpace) colorSpace = CGColorSpaceCreateDeviceRGB();
  if (!colorSpace) {
    if (outError) *outError = @"Failed to create color space";
    goto cleanup;
  }

  CGBitmapInfo bitmapInfo = isBGRA
    ? (kCGBitmapByteOrder32Little | kCGImageAlphaNoneSkipFirst)
    : (kCGBitmapByteOrder32Big | kCGImageAlphaNoneSkipLast);

  provider = CGDataProviderCreateWithData(NULL, base, bpr * height, NULL);
  if (!provider) {
    if (outError) *outError = @"Failed to create CGDataProvider from IOSurface";
    goto cleanup;
  }

  image = CGImageCreate(
    width,
    height,
    8,
    32,
    bpr,
    colorSpace,
    bitmapInfo,
    provider,
    NULL,
    false,
    kCGRenderingIntentDefault
  );
  if (!image) {
    if (outError) *outError = @"Failed to create CGImage from IOSurface";
    goto cleanup;
  }

  buf = [NSMutableData dataWithCapacity:512 * 1024];
  dest = CGImageDestinationCreateWithData((__bridge CFMutableDataRef)buf, CFSTR("public.png"), 1, NULL);
  if (!dest) {
    if (outError) *outError = @"CGImageDestinationCreateWithData failed";
    goto cleanup;
  }

  props = @{
    (__bridge NSString *)kCGImagePropertyPNGDictionary: @{
      (__bridge NSString *)kCGImagePropertyPNGCompressionFilter: @(IMAGEIO_PNG_FILTER_NONE),
    },
  };
  CGImageDestinationAddImage(dest, image, (__bridge CFDictionaryRef)props);
  if (!CGImageDestinationFinalize(dest) || buf.length == 0) {
    if (outError) *outError = @"CGImageDestinationFinalize failed";
    goto cleanup;
  }

  if (![buf writeToFile:outPath options:NSDataWritingAtomic error:&writeErr]) {
    if (outError) {
      *outError = [NSString stringWithFormat:@"Failed to write %@: %@",
                                             outPath,
                                             writeErr.localizedDescription ?: @"write failed"];
    }
    goto cleanup;
  }

  if (outWidth) *outWidth = width;
  if (outHeight) *outHeight = height;
  if (outBytes) *outBytes = buf.length;
  ok = YES;

cleanup:
  if (dest) CFRelease(dest);
  if (image) CGImageRelease(image);
  if (provider) CGDataProviderRelease(provider);
  if (colorSpace) CGColorSpaceRelease(colorSpace);
  IOSurfaceUnlock(surface, kIOSurfaceLockReadOnly, NULL);
  return ok;
}

int main(int argc, char **argv) {
  @autoreleasepool {
    double startMs = nowMs();

    if (argc < 3) {
      fprintf(stderr, "Usage: ios-frame-capture <udid> <out.png>\n");
      writeErrorJson(startMs, @"Usage: ios-frame-capture <udid> <out.png>");
      return 2;
    }

    NSString *udidString = [NSString stringWithUTF8String:argv[1]];
    NSString *outPath = [NSString stringWithUTF8String:argv[2]];
    for (int i = 3; i < argc; i++) {
      if (strcmp(argv[i], "--screen-id") == 0 && i + 1 < argc) {
        int sid = atoi(argv[++i]);
        if (sid > 0) gScreenID = sid;
      }
    }
    if (udidString.length == 0 || outPath.length == 0) {
      writeErrorJson(startMs, @"Usage: ios-frame-capture <udid> <out.png>");
      return 2;
    }

    signal(SIGPIPE, SIG_IGN);

    @try {
      NSString *devDir = resolveDeveloperDir();
      if (!loadCoreSimulator(devDir)) {
        writeErrorJson(startMs, @"Failed to load CoreSimulator.framework");
        return 1;
      }
      if (!loadSimulatorKit(devDir)) {
        writeErrorJson(startMs, @"Failed to load SimulatorKit.framework");
        return 1;
      }

      Class ctxCls = objc_getClass("SimServiceContext");
      if (!ctxCls) {
        writeErrorJson(startMs, @"SimServiceContext class unavailable");
        return 1;
      }

      NSError *err = nil;
      id ctx = ((id (*)(id, SEL, id, NSError **))objc_msgSend)(
        ctxCls, @selector(sharedServiceContextForDeveloperDir:error:), devDir, &err
      );
      if (!ctx) {
        writeErrorJson(startMs, [NSString stringWithFormat:@"SimServiceContext failed: %@",
                                                           err.localizedDescription ?: @"unknown error"]);
        return 1;
      }

      id deviceSet = ((id (*)(id, SEL, NSError **))objc_msgSend)(
        ctx, @selector(defaultDeviceSetWithError:), &err
      );
      if (!deviceSet) {
        writeErrorJson(startMs, [NSString stringWithFormat:@"defaultDeviceSetWithError failed: %@",
                                                           err.localizedDescription ?: @"unknown error"]);
        return 1;
      }

      NSDictionary *devicesByUDID = ((id (*)(id, SEL))objc_msgSend)(deviceSet, @selector(devicesByUDID));
      NSUUID *uuid = [[NSUUID alloc] initWithUUIDString:udidString];
      id device = (uuid && [devicesByUDID isKindOfClass:[NSDictionary class]]) ? devicesByUDID[uuid] : nil;
      if (!device) {
        writeErrorJson(startMs, [NSString stringWithFormat:@"Simulator %@ not found", udidString]);
        return 1;
      }

      if ([device respondsToSelector:@selector(state)]) {
        NSUInteger state = ((NSUInteger (*)(id, SEL))objc_msgSend)(device, @selector(state));
        if (state != kSimDeviceStateBooted) {
          writeErrorJson(startMs, [NSString stringWithFormat:@"Simulator %@ is not booted (state=%lu)",
                                                             udidString, (unsigned long)state]);
          return 1;
        }
      }

      if (![device respondsToSelector:@selector(io)]) {
        writeErrorJson(startMs, [NSString stringWithFormat:@"Simulator %@ has no IO client", udidString]);
        return 1;
      }
      id io = ((id (*)(id, SEL))objc_msgSend)(device, @selector(io));
      if (!io) {
        writeErrorJson(startMs, [NSString stringWithFormat:@"Simulator %@ has no IO client", udidString]);
        return 1;
      }

      IOSurfaceRef surface = NULL;
      id displayDesc = nil;
      for (int attempt = 0; attempt < 20; attempt++) {
        surface = findActiveSurface(io, &displayDesc);
        if (surface) break;
        usleep(100000);
      }
      if (!surface) {
        writeErrorJson(startMs, [NSString stringWithFormat:@"No active IOSurface found for simulator %@", udidString]);
        return 1;
      }

      size_t width = 0;
      size_t height = 0;
      size_t bytes = 0;
      NSString *encodeError = nil;
      BOOL ok = writeSurfacePNG(surface, outPath, &width, &height, &bytes, &encodeError);
      CFRelease(surface);

      if (!ok) {
        writeErrorJson(startMs, encodeError ?: @"Failed to encode framebuffer PNG");
        return 1;
      }

      writeJsonLine(@{
        @"ok": @YES,
        @"out": outPath,
        @"width": @(width),
        @"height": @(height),
        @"bytes": @(bytes),
        @"elapsedMs": @(round2(nowMs() - startMs)),
      });
      return 0;
    } @catch (NSException *ex) {
      writeErrorJson(startMs, [NSString stringWithFormat:@"Exception: %@",
                                                         ex.reason ?: ex.name ?: @"unknown"]);
      return 1;
    }
  }
}
