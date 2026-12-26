/*
 * Persistent macOS CoreSimulator / SimulatorKit / AXPTranslator iOS device
 * driver (one long-lived process per booted simulator).
 *
 * Eliminates per-call dlopen(CoreSimulator.framework) + XPC reconnect +
 * SimDevice rebinding overhead by keeping the SimDevice, AX translation
 * classes, IndigoHID client, and framebuffer display descriptor bound for the
 * lifetime of the process.
 *
 * Usage:
 *   ios-driver <simulator-udid>
 *
 * Startup prints one JSON line on stdout once everything is bound:
 *   {"ready":true,"udid":"..."}
 *
 * Then reads newline-delimited JSON-RPC commands from stdin and writes one
 * JSON line per command to stdout:
 *   {"id":1,"cmd":"ping"}                                  -> {"id":1,"ok":true}
 *   {"id":2,"cmd":"dump"}                                  -> {"id":2,"ok":true,"elements":[...]}
 *   {"id":3,"cmd":"tap","x":200,"y":400}                   -> HID tap
 *   {"id":4,"cmd":"swipe","x1":200,"y1":600,"x2":200,"y2":200,"durationMs":300}
 *   {"id":5,"cmd":"screenshot","out":"/tmp/out.png"}       -> IOSurface framebuffer PNG capture
 *   {"id":6,"cmd":"quit"}                                  -> exits 0 cleanly
 *
 * EOF on stdin exits 0 cleanly (no orphan processes).
 *
 * Compile:
 *   clang -O2 -fobjc-arc -framework Foundation -framework CoreGraphics \
 *     -framework ImageIO -framework IOSurface \
 *     -o /tmp/ios-driver apps/cli/internal/daemon/native/ios-driver.m
 */

#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>
#import <ImageIO/ImageIO.h>
#import <IOSurface/IOSurface.h>
#import <objc/runtime.h>
#import <objc/message.h>
#import <dlfcn.h>
#import <libproc.h>
#import <mach/mach.h>
#import <mach/mach_time.h>
#import <math.h>
#import <os/lock.h>
#import <signal.h>
#import <stdatomic.h>
#import <stdio.h>
#import <stdlib.h>
#import <string.h>
#import <unistd.h>
#import <xpc/xpc.h>

/* =========================================================================
 * Shared constants
 * ========================================================================= */

/* SimDevice.state == 3 is Booted */
enum {
  kSimDeviceStateBooted = 3,
};

/* AXPTranslatorRequest.requestType values verified against AccessibilityPlatformTranslation */
enum {
  kAXPRequestApplicationObject = 1,
  kAXPRequestAttribute = 2,
  kAXPRequestFrontMostApp = 4,
  kAXPRequestMultipleAttributes = 5,
  kAXPRequestHitTest = 6,
};

/* AXPAttributeType values verified against AXPMacPlatformElement */
enum {
  kAXPAttrChildren = 8,
  kAXPAttrChildrenInNavigationOrder = 9,
  kAXPAttrFrame = 21,
  kAXPAttrHelp = 23,
  kAXPAttrIdentifier = 25,
  kAXPAttrIsElement = 26,
  kAXPAttrEnabled = 27,
  kAXPAttrIsSelected = 30,
  kAXPAttrDescription = 33,
  kAXPAttrPlaceholderValue = 42,
  kAXPAttrRole = 45,
  kAXPAttrSubrole = 51,
  kAXPAttrValue = 53,
  kAXPAttrTraits = 77,
};

/* AXRole enum values (matched to axRoleNameFromEnum) */
enum {
  kAXRoleApplication = 1,
  kAXRoleGroup = 5,
  kAXRoleScrollArea = 10,
  kAXRoleTabGroup = 12,
  kAXRoleSlider = 13,
  kAXRoleWebArea = 16,
  kAXRoleSheet = 20,
  kAXRoleGrid = 21,
};

/* NSEventType constants (avoid linking AppKit) */
enum {
  kNSEventTypeLeftMouseDown = 1,
  kNSEventTypeLeftMouseUp = 2,
  kNSEventTypeLeftMouseDragged = 6,
};

/* IndigoHID constants verified against iOS backboardd known targets */
enum {
  kIndigoHIDTargetTouch = 0x32,    /* 50: iOS primary touchscreen */
  kIndigoHIDTargetHardware = 0x33, /* 51: iOS hardware buttons */
};

/* CoreDevice.DigitizerEventType / DigitizerTarget raw values (dtuhidd IndigoDigitizerEvent). */
enum {
  kDigitizerEventStart = 0,
  kDigitizerEventPosition = 1,
  kDigitizerEventEnd = 2,
  kDigitizerTargetMainScreen = 0,
};

/* USB HID Consumer Page (0x0C) usage codes for dtuhidd IndigoButtonEvent. */
enum {
  kHidUsagePageConsumer = 0x0C,
  kHidUsageConsumerPower = 0x30,
  kHidUsageConsumerMenu = 0x40,
};

enum {
  kIndigoButtonHome = 0,
  kIndigoButtonLock = 1,
  kIndigoButtonOpDown = 1,
  kIndigoButtonOpUp = 2,
};

static const int kAxMaxDepth = 64;
static const int kAxMaxNodes = 2500;
static const int kAxMaxConcurrentRPCs = 32;

/* AXRuntime AXTraits / UIAccessibilityTraits bits. */
static const uint64_t kAXTraitButton = 1ULL << 0;
static const uint64_t kAXTraitLink = 1ULL << 1;
static const uint64_t kAXTraitSelected = 1ULL << 3;
static const uint64_t kAXTraitSelectedCompat = 1ULL << 10;
static const uint64_t kAXTraitTabBar = 1ULL << 15;
static const uint64_t kAXTraitWebContent = 1ULL << 17;
static const uint64_t kAXTraitRadioButton = 1ULL << 20;
static const uint64_t kAXTraitTabButton = 1ULL << 28;
static const uint64_t kAXTraitToggle = 1ULL << 53;

/* =========================================================================
 * Process / driver state (bound once at startup)
 * ========================================================================= */

static _Atomic int gStop = 0;

static NSString *gUdid = nil;
static id gDevice = nil;
static id gHidClient = nil;
static id gIO = nil;
static id gDisplayDesc = nil;
static dispatch_queue_t gAxQueue = nil;
static dispatch_queue_t gHidQueue = nil;
static Class gReqCls = Nil;
static Class gObjCls = Nil;
static NSDictionary *gRootAttrParams = nil;
static NSDictionary *gLeafAttrParams = nil;
static NSDictionary *gChildrenOnlyParams = nil;
static NSDictionary *gDisplay0Params = nil;
static double gLogicalW = 402.0;
static double gLogicalH = 874.0;
static double gPixelW = 1206.0;
static double gPixelH = 2622.0;
static double gPointScale = 3.0;
static int gActiveScreenID = 0;

typedef void *(*IndigoHIDMessageForMouseNSEventFn)(
  CGPoint *point0,
  CGPoint *point1,
  uint32_t target,
  NSUInteger eventType,
  CGSize screenSize,
  uint32_t edge
);

static IndigoHIDMessageForMouseNSEventFn gMouseFn = NULL;

typedef void *(*IndigoHIDMessageForButtonFn)(
  uint32_t buttonKeyCode,
  uint32_t op,
  uint32_t target
);

static IndigoHIDMessageForButtonFn gButtonFn = NULL;

typedef void *(*IndigoHIDMessageForKeyboardArbitraryFn)(
  uint32_t keyCode,
  uint32_t op
);

static IndigoHIDMessageForKeyboardArbitraryFn gKeyFn = NULL;
static BOOL gHardwareKeyboardEnabled = NO;
static BOOL gLegacyKeyboardIgnored = NO;

typedef xpc_object_t (*EndpointFromPortFn)(mach_port_t port, uint64_t unknown1, uint64_t unknown2);
typedef void (*EnableSimToHostFn)(xpc_connection_t connection);

static const char *kHidServiceName = "com.apple.coredevice.feature.remote.hid.digitizer";
static xpc_connection_t gHidService = NULL;
static _Atomic int gHidServiceBroken = 0;

static int deviceRuntimeMajorVersion(id device) {
  if (!device || ![device respondsToSelector:@selector(runtime)]) return 0;
  id rt = ((id (*)(id, SEL))objc_msgSend)(device, @selector(runtime));
  if (!rt) return 0;
  if ([rt respondsToSelector:@selector(versionString)]) {
    id verObj = ((id (*)(id, SEL))objc_msgSend)(rt, @selector(versionString));
    if ([verObj isKindOfClass:[NSString class]] && [(NSString *)verObj length] > 0) {
      int major = [(NSString *)verObj intValue];
      if (major > 0) return major;
    }
  }
  if ([rt respondsToSelector:@selector(version)]) {
    uint32_t ver = ((uint32_t (*)(id, SEL))objc_msgSend)(rt, @selector(version));
    int major = (int)(ver >> 16);
    if (major > 0) return major;
  }
  return 0;
}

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

static double clamp01(double v) {
  if (!isfinite(v)) return 0.0;
  if (v < 0.0) return 0.0;
  if (v > 1.0) return 1.0;
  return v;
}

static void writeJsonObject(NSDictionary *payload) {
  NSError *err = nil;
  NSData *json = [NSJSONSerialization dataWithJSONObject:payload options:0 error:&err];
  if (json) {
    fwrite(json.bytes, 1, json.length, stdout);
    fputc('\n', stdout);
  } else {
    fputs("{\"ok\":false,\"error\":\"JSON serialization failed\"}\n", stdout);
  }
  fflush(stdout);
}

static int failStartup(NSString *message) {
  NSString *msg = message ?: @"Unknown error";
  writeJsonObject(@{ @"ok": @NO, @"error": msg });
  fprintf(stderr, "ios-driver: %s\n", [msg UTF8String]);
  return 1;
}

/* =========================================================================
 * Framework / class loading (same lookup logic as ios-ax-tree / ios-hid-input)
 * ========================================================================= */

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

/* =========================================================================
 * Accessibility tree (verbatim logic from ios-ax-tree.m)
 * ========================================================================= */

static NSString *axRoleNameFromEnum(NSUInteger roleEnum) {
  switch (roleEnum) {
    case 1:  return @"AXApplication";
    case 2:  return @"AXButton";
    case 3:  return @"AXCheckBox";
    case 4:  return @"AXGenericElement";
    case 5:  return @"AXGroup";
    case 6:  return @"AXHeading";
    case 7:  return @"AXImage";
    case 8:  return @"AXLink";
    case 9:  return @"AXRadioButton";
    case 10: return @"AXScrollArea";
    case 11: return @"AXScrollBar";
    case 12: return @"AXTabGroup";
    case 13: return @"AXSlider";
    case 14: return @"AXStaticText";
    case 15: return @"AXTextField";
    case 16: return @"AXWebArea";
    case 17: return @"AXTextArea";
    case 18: return @"AXSplitter";
    case 19: return @"AXPopUpButton";
    case 20: return @"AXSheet";
    case 21: return @"AXGrid";
    case 22: return @"AXIncrementor";
    default: return @"AXUnknown";
  }
}

static inline BOOL isContainerRole(NSUInteger roleEnum) {
  switch (roleEnum) {
    case kAXRoleApplication:
    case kAXRoleGroup:
    case kAXRoleScrollArea:
    case kAXRoleTabGroup:
    case kAXRoleWebArea:
    case kAXRoleSheet:
    case kAXRoleGrid:
      return YES;
    default:
      return NO;
  }
}

static NSString *axRoleForNode(NSUInteger roleEnum, uint64_t traits) {
  NSString *role = axRoleNameFromEnum(roleEnum);
  BOOL canPromote = [role isEqualToString:@"AXGenericElement"] ||
                    [role isEqualToString:@"AXStaticText"] ||
                    [role isEqualToString:@"AXUnknown"];
  if (canPromote) {
    if (traits & (kAXTraitButton | kAXTraitTabButton)) return @"AXButton";
    if (traits & kAXTraitLink) return @"AXLink";
    if (traits & kAXTraitRadioButton) return @"AXRadioButton";
    if (traits & kAXTraitToggle) return @"AXButton";
  }
  return role;
}

static NSString *axSubroleNameFromEnum(NSUInteger subroleEnum) {
  switch (subroleEnum) {
    case 1: return @"AXSearchField";
    case 2: return @"AXTabButton";
    case 3: return @"AXSwitch";
    case 4: return @"AXMapArea";
    case 5: return @"AXSecureTextField";
    case 6: return @"AXMapItem";
    default: return nil;
  }
}

static id sendAXRequestSync(id device, dispatch_queue_t queue, id request, double timeoutSec, BOOL *outTimedOut) {
  if (outTimedOut) *outTimedOut = NO;
  dispatch_semaphore_t sem = dispatch_semaphore_create(0);
  __block id outResponse = nil;

  void (^handler)(id) = ^(id response) {
    outResponse = response;
    dispatch_semaphore_signal(sem);
  };

  ((void (*)(id, SEL, id, dispatch_queue_t, void (^)(id)))objc_msgSend)(
    device,
    @selector(sendAccessibilityRequestAsync:completionQueue:completionHandler:),
    request,
    queue,
    handler
  );

  long waitResult = dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(timeoutSec * NSEC_PER_SEC)));
  if (waitResult != 0) {
    if (outTimedOut) *outTimedOut = YES;
    return nil;
  }
  return outResponse;
}

static NSString *coerceString(id val) {
  if (!val || val == [NSNull null]) return @"";
  if ([val isKindOfClass:[NSString class]]) {
    NSString *s = (NSString *)val;
    NSUInteger len = s.length;
    if (len == 0) return @"";
    unichar c0 = [s characterAtIndex:0];
    if (c0 > ' ' && c0 < 0x7F) return s;
    if ([[s stringByTrimmingCharactersInSet:[NSCharacterSet whitespaceAndNewlineCharacterSet]] length] == 0) {
      return @"";
    }
    return s;
  }
  if ([val isKindOfClass:[NSAttributedString class]]) {
    return [(NSAttributedString *)val string] ?: @"";
  }
  if ([val isKindOfClass:[NSNumber class]]) {
    return [(NSNumber *)val stringValue] ?: @"";
  }
  return @"";
}

static BOOL labelIndicatesContainer(NSDictionary *attrs) {
  if (!attrs) return NO;
  NSString *label = coerceString(attrs[@(kAXPAttrDescription)]);
  if (label.length == 0) {
    label = coerceString(attrs[@(kAXPAttrPlaceholderValue)]);
  }
  if (label.length == 0) return NO;
  static NSSet<NSString *> *containerLabels = nil;
  static dispatch_once_t onceToken;
  dispatch_once(&onceToken, ^{
    containerLabels = [NSSet setWithArray:@[
      @"tab bar", @"toolbar", @"navigation bar", @"status bar",
      @"bottom sheet", @"bottom sheet handle"
    ]];
  });
  return [containerLabels containsObject:[label lowercaseString]];
}

static BOOL extractRect(id val, CGRect *outRect) {
  if (!val || ![val isKindOfClass:[NSValue class]]) return NO;
  NSValue *nsv = (NSValue *)val;
  const char *objCType = [nsv objCType];
  if (!objCType) return NO;
  if (strncmp(objCType, "{CGRect=", 8) == 0 || strncmp(objCType, "{_NSRect=", 9) == 0 ||
      strncmp(objCType, "{NSRect=", 8) == 0) {
    CGRect r = CGRectZero;
    [nsv getValue:&r];
    if (!isfinite(r.origin.x) || !isfinite(r.origin.y) ||
        !isfinite(r.size.width) || !isfinite(r.size.height)) {
      return NO;
    }
    if (outRect) *outRect = r;
    return YES;
  }
  return NO;
}

static BOOL shouldFetchChildrenForNode(NSDictionary *attrs) {
  if (!attrs) return NO;

  NSUInteger roleEnum = [attrs[@(kAXPAttrRole)] isKindOfClass:[NSNumber class]]
    ? [attrs[@(kAXPAttrRole)] unsignedIntegerValue] : 0;
  uint64_t traits = [attrs[@(kAXPAttrTraits)] isKindOfClass:[NSNumber class]]
    ? [attrs[@(kAXPAttrTraits)] unsignedLongLongValue] : 0;

  /* Containers always recurse, including labeled Tab Bar/Toolbar/Bottom Sheet
   * groups, AXUnknown/AXGenericElement (remote web content containers),
   * AXSlider (e.g. @gorhom/bottom-sheet sets accessibilityRole="adjustable"
   * with isElement=YES on its sheet container while hosting child controls),
   * and zero-size wrappers, so React Native tab items, bottom-sheet controls,
   * and WebArea descendants are never pruned just because the container itself
   * reports an empty frame, unknown role, or isElement=YES. WebKit
   * headings/links can also report isElement=YES while containing child
   * AXStaticText nodes. */
  if (isContainerRole(roleEnum) || labelIndicatesContainer(attrs) ||
      roleEnum == 0 /* AXUnknown */ || roleEnum == 4 /* AXGenericElement */ ||
      roleEnum == 6 /* AXHeading */ || roleEnum == 8 /* AXLink */ ||
      roleEnum == kAXRoleSlider /* AXSlider */ ||
      (traits & kAXTraitWebContent) != 0) {
    return YES;
  }

  CGRect frame = CGRectZero;
  BOOL hasFrame = extractRect(attrs[@(kAXPAttrFrame)], &frame);
  BOOL zeroSize = hasFrame && (frame.size.width <= 0.0 || frame.size.height <= 0.0);

  id isElObj = attrs[@(kAXPAttrIsElement)];
  if ([isElObj isKindOfClass:[NSNumber class]] && [(NSNumber *)isElObj boolValue]) {
    return NO;
  }

  return !zeroSize;
}

@interface AXTreeNode : NSObject
@property (nonatomic, strong) id translationObject;
@property (nonatomic, strong) NSDictionary *attributes;
@property (nonatomic, strong) NSMutableArray<AXTreeNode *> *children;
@property (nonatomic, assign) int depth;
@end

@implementation AXTreeNode
- (instancetype)initWithTranslationObject:(id)obj depth:(int)depth {
  self = [super init];
  if (self) {
    _translationObject = obj;
    _depth = depth;
    _children = [NSMutableArray array];
  }
  return self;
}
@end

static void initReusableParams(void) {
  NSArray<NSNumber *> *rootAttrs = @[
    @(kAXPAttrRole),
    @(kAXPAttrSubrole),
    @(kAXPAttrDescription),
    @(kAXPAttrHelp),
    @(kAXPAttrValue),
    @(kAXPAttrPlaceholderValue),
    @(kAXPAttrIdentifier),
    @(kAXPAttrFrame),
    @(kAXPAttrEnabled),
    @(kAXPAttrIsSelected),
    @(kAXPAttrTraits),
    @(kAXPAttrChildren),
    @(kAXPAttrChildrenInNavigationOrder),
  ];
  NSArray<NSNumber *> *leafAttrs = @[
    @(kAXPAttrRole),
    @(kAXPAttrSubrole),
    @(kAXPAttrDescription),
    @(kAXPAttrHelp),
    @(kAXPAttrValue),
    @(kAXPAttrPlaceholderValue),
    @(kAXPAttrIdentifier),
    @(kAXPAttrFrame),
    @(kAXPAttrEnabled),
    @(kAXPAttrIsElement),
    @(kAXPAttrIsSelected),
    @(kAXPAttrTraits),
  ];
  gRootAttrParams = @{ @"attributes": rootAttrs };
  gLeafAttrParams = @{ @"attributes": leafAttrs };
  gChildrenOnlyParams = @{
    @"attributes": @[ @(kAXPAttrChildren), @(kAXPAttrChildrenInNavigationOrder) ]
  };
}

static id fetchRootTranslationObject(id device,
                                     dispatch_queue_t queue,
                                     Class reqCls,
                                     Class objCls,
                                     NSDictionary *display0Params,
                                     NSString **outError) {
  BOOL timedOut = NO;

  for (int attempt = 0; attempt < 2; attempt++) {
    id req = [[reqCls alloc] init];
    ((void (*)(id, SEL, NSUInteger))objc_msgSend)(req, @selector(setRequestType:), kAXPRequestFrontMostApp);
    ((void (*)(id, SEL, id))objc_msgSend)(req, @selector(setTranslation:), [[objCls alloc] init]);
    id resp = sendAXRequestSync(device, queue, req, 4.0, &timedOut);
    id root = resp ? ((id (*)(id, SEL))objc_msgSend)(resp, @selector(translationResponse)) : nil;
    if (root) return root;

    id reqD0 = [[reqCls alloc] init];
    ((void (*)(id, SEL, NSUInteger))objc_msgSend)(reqD0, @selector(setRequestType:), kAXPRequestFrontMostApp);
    ((void (*)(id, SEL, id))objc_msgSend)(reqD0, @selector(setTranslation:), [[objCls alloc] init]);
    ((void (*)(id, SEL, id))objc_msgSend)(reqD0, @selector(setParameters:), display0Params);
    resp = sendAXRequestSync(device, queue, reqD0, 3.0, &timedOut);
    root = resp ? ((id (*)(id, SEL))objc_msgSend)(resp, @selector(translationResponse)) : nil;
    if (root) return root;

    if (attempt == 0) usleep(200000);
  }

  id reqApp = [[reqCls alloc] init];
  ((void (*)(id, SEL, NSUInteger))objc_msgSend)(reqApp, @selector(setRequestType:), kAXPRequestApplicationObject);
  ((void (*)(id, SEL, id))objc_msgSend)(reqApp, @selector(setTranslation:), [[objCls alloc] init]);
  id resp = sendAXRequestSync(device, queue, reqApp, 3.0, &timedOut);
  id root = resp ? ((id (*)(id, SEL))objc_msgSend)(resp, @selector(translationResponse)) : nil;
  if (root) return root;

  if (outError) {
    *outError = timedOut
      ? @"Accessibility request timed out (simulator may still be booting or unresponsive)"
      : @"Failed to resolve frontmost accessibility application";
  }
  return nil;
}

static BOOL isSpringBoardPid(int pid) {
  if (pid <= 0) return NO;
  char pathBuf[PROC_PIDPATHINFO_MAXSIZE];
  pathBuf[0] = '\0';
  int len = proc_pidpath(pid, pathBuf, sizeof(pathBuf));
  if (len <= 0) return NO;
  return strstr(pathBuf, "/SpringBoard.app/SpringBoard") != NULL;
}

static NSDictionary *fetchNodeAttributesSync(id device,
                                             dispatch_queue_t queue,
                                             Class reqCls,
                                             id translationObj,
                                             NSDictionary *attrParams,
                                             double timeoutSec) {
  id mr = ((id (*)(id, SEL, id))objc_msgSend)(reqCls, @selector(requestWithTranslation:), translationObj);
  ((void (*)(id, SEL, NSUInteger))objc_msgSend)(mr, @selector(setRequestType:), kAXPRequestMultipleAttributes);
  ((void (*)(id, SEL, id))objc_msgSend)(mr, @selector(setParameters:), attrParams);
  id resp = sendAXRequestSync(device, queue, mr, timeoutSec, NULL);
  id rd = resp ? ((id (*)(id, SEL))objc_msgSend)(resp, @selector(resultData)) : nil;
  return [rd isKindOfClass:[NSDictionary class]] ? (NSDictionary *)rd : nil;
}

static void flattenPreOrder(AXTreeNode *node, NSMutableArray<NSDictionary *> *outElements) {
  NSDictionary *dict = node.attributes;
  if (dict) {
    NSUInteger roleEnum = [dict[@(kAXPAttrRole)] isKindOfClass:[NSNumber class]]
      ? [dict[@(kAXPAttrRole)] unsignedIntegerValue] : 0;
    NSUInteger subroleEnum = [dict[@(kAXPAttrSubrole)] isKindOfClass:[NSNumber class]]
      ? [dict[@(kAXPAttrSubrole)] unsignedIntegerValue] : 0;

    NSString *role = axRoleNameFromEnum(roleEnum);
    uint64_t traits = 0;
    id traitObj = dict[@(kAXPAttrTraits)];
    if ([traitObj isKindOfClass:[NSNumber class]]) {
      traits = [(NSNumber *)traitObj unsignedLongLongValue];
    }
    role = axRoleForNode(roleEnum, traits);
    NSString *subrole = axSubroleNameFromEnum(subroleEnum);
    NSString *label = coerceString(dict[@(kAXPAttrDescription)]);
    NSString *value = coerceString(dict[@(kAXPAttrValue)]);
    NSString *identifier = coerceString(dict[@(kAXPAttrIdentifier)]);
    NSString *hint = coerceString(dict[@(kAXPAttrHelp)]);

    if (label.length == 0) {
      NSString *placeholder = coerceString(dict[@(kAXPAttrPlaceholderValue)]);
      if (placeholder.length > 0) label = placeholder;
    }
    if (label.length == 0 && hint.length > 0) {
      label = hint;
    }
    if (label.length == 0 && identifier.length > 0) {
      label = identifier;
    }
    if (label.length == 0 && value.length > 0 &&
        ([role isEqualToString:@"AXHeading"] ||
         [role isEqualToString:@"AXStaticText"] ||
         [role isEqualToString:@"AXLink"] ||
         [role isEqualToString:@"AXWebArea"])) {
      label = value;
    }

    CGRect frame = CGRectZero;
    extractRect(dict[@(kAXPAttrFrame)], &frame);

    BOOL enabled = YES;
    id enObj = dict[@(kAXPAttrEnabled)];
    if ([enObj isKindOfClass:[NSNumber class]]) {
      enabled = [enObj boolValue];
    }

    BOOL selected = (traits & (kAXTraitSelected | kAXTraitSelectedCompat)) != 0;
    id selObj = dict[@(kAXPAttrIsSelected)];
    if (!selected && [selObj isKindOfClass:[NSNumber class]]) {
      selected = [selObj boolValue];
    }

    NSString *ref = [NSString stringWithFormat:@"@e%lu", (unsigned long)(outElements.count + 1)];
    NSMutableDictionary *entry = [NSMutableDictionary dictionaryWithCapacity:10];
    entry[@"ref"] = ref;
    entry[@"role"] = role;
    entry[@"label"] = label;
    entry[@"value"] = value;
    entry[@"frame"] = @{
      @"x": @(round2(frame.origin.x)),
      @"y": @(round2(frame.origin.y)),
      @"w": @(round2(frame.size.width)),
      @"h": @(round2(frame.size.height)),
    };
    entry[@"enabled"] = @(enabled);
    if (selected) {
      entry[@"selected"] = @YES;
    }
    if (subrole.length > 0) {
      entry[@"subrole"] = subrole;
    }
    if (identifier.length > 0) {
      entry[@"identifier"] = identifier;
    }
    if (hint.length > 0) {
      entry[@"hint"] = hint;
    }
    if (traits != 0) {
      entry[@"traits"] = @(traits);
    }
    [outElements addObject:entry];
  }

  for (AXTreeNode *child in node.children) {
    flattenPreOrder(child, outElements);
  }
}

static NSString *visitedKeyForTranslationObject(id obj) {
  if (!obj) return nil;
  int pid = 0;
  if ([obj respondsToSelector:@selector(pid)]) {
    pid = ((int (*)(id, SEL))objc_msgSend)(obj, @selector(pid));
  }
  NSUInteger oid = 0;
  if ([obj respondsToSelector:@selector(objectID)]) {
    oid = ((NSUInteger (*)(id, SEL))objc_msgSend)(obj, @selector(objectID));
  }
  if (oid != 0) {
    return [NSString stringWithFormat:@"%d:%lu", pid, (unsigned long)oid];
  }
  if ([obj respondsToSelector:@selector(remoteToken)]) {
    id tok = ((id (*)(id, SEL))objc_msgSend)(obj, @selector(remoteToken));
    if ([tok isKindOfClass:[NSData class]] && [(NSData *)tok length] > 0) {
      return [NSString stringWithFormat:@"%d:tok:%@", pid, [(NSData *)tok base64EncodedStringWithOptions:0]];
    }
  }
  return nil;
}

static BOOL isRemoteTranslationObject(id obj, int rootPid) {
  if (!obj) return NO;
  if ([obj respondsToSelector:@selector(pid)]) {
    int pid = ((int (*)(id, SEL))objc_msgSend)(obj, @selector(pid));
    if (pid != 0 && rootPid != 0 && pid != rootPid) {
      return YES;
    }
  }
  if ([obj respondsToSelector:@selector(remoteToken)]) {
    id tok = ((id (*)(id, SEL))objc_msgSend)(obj, @selector(remoteToken));
    if ([tok isKindOfClass:[NSData class]] && [(NSData *)tok length] > 0) {
      return YES;
    }
  }
  return NO;
}

@interface AXTreeWalker : NSObject
@property (nonatomic, strong) id device;
@property (nonatomic, strong) dispatch_queue_t queue;
@property (nonatomic, assign) Class reqCls;
@property (nonatomic, strong) NSDictionary *leafAttrParams;
@property (nonatomic, strong) NSDictionary *childrenOnlyParams;
@property (nonatomic, strong) NSMutableSet<NSString *> *visited;
@property (nonatomic, strong) dispatch_group_t group;
@property (nonatomic, assign) int totalNodes;
@property (nonatomic, assign) int rootPid;
@end

@implementation AXTreeWalker {
  os_unfair_lock _lock;
  int _inFlight;
  NSMutableArray<AXTreeNode *> *_pendingAttrs;
  NSMutableArray<AXTreeNode *> *_pendingChildren;
}

- (instancetype)initWithDevice:(id)device
                         queue:(dispatch_queue_t)queue
                        reqCls:(Class)reqCls
                leafAttrParams:(NSDictionary *)leafAttrParams
            childrenOnlyParams:(NSDictionary *)childrenOnlyParams {
  self = [super init];
  if (self) {
    _device = device;
    _queue = queue;
    _reqCls = reqCls;
    _leafAttrParams = leafAttrParams;
    _childrenOnlyParams = childrenOnlyParams;
    _visited = [NSMutableSet setWithCapacity:64];
    _group = dispatch_group_create();
    _totalNodes = 1;
    _inFlight = 0;
    _pendingAttrs = [NSMutableArray arrayWithCapacity:64];
    _pendingChildren = [NSMutableArray arrayWithCapacity:16];
    _lock = OS_UNFAIR_LOCK_INIT;
  }
  return self;
}

- (void)drainQueue {
  while (YES) {
    AXTreeNode *node = nil;
    BOOL isChildrenFetch = NO;

    os_unfair_lock_lock(&_lock);
    if (_inFlight < kAxMaxConcurrentRPCs) {
      if (_pendingChildren.count > 0) {
        node = _pendingChildren[0];
        [_pendingChildren removeObjectAtIndex:0];
        isChildrenFetch = YES;
        _inFlight++;
      } else if (_pendingAttrs.count > 0) {
        node = _pendingAttrs[0];
        [_pendingAttrs removeObjectAtIndex:0];
        isChildrenFetch = NO;
        _inFlight++;
      }
    }
    os_unfair_lock_unlock(&_lock);

    if (!node) break;

    if (isChildrenFetch) {
      [self dispatchChildrenRPC:node];
    } else {
      [self dispatchAttrsRPC:node];
    }
  }
}

- (void)enqueueChildren:(NSArray *)childObjs forParent:(AXTreeNode *)parent {
  if (![childObjs isKindOfClass:[NSArray class]] || childObjs.count == 0) return;
  int nextDepth = parent.depth + 1;
  if (nextDepth >= kAxMaxDepth) return;

  os_unfair_lock_lock(&_lock);
  for (id childObj in childObjs) {
    if (_totalNodes >= kAxMaxNodes) break;
    NSString *key = visitedKeyForTranslationObject(childObj);
    if (key) {
      if ([_visited containsObject:key]) continue;
      [_visited addObject:key];
    }
    AXTreeNode *childNode = [[AXTreeNode alloc] initWithTranslationObject:childObj depth:nextDepth];
    [parent.children addObject:childNode];
    [_pendingAttrs addObject:childNode];
    dispatch_group_enter(_group);
    _totalNodes++;
  }
  os_unfair_lock_unlock(&_lock);

  [self drainQueue];
}

- (void)dispatchAttrsRPC:(AXTreeNode *)node {
  id mr = ((id (*)(id, SEL, id))objc_msgSend)(_reqCls, @selector(requestWithTranslation:), node.translationObject);
  ((void (*)(id, SEL, NSUInteger))objc_msgSend)(mr, @selector(setRequestType:), kAXPRequestMultipleAttributes);
  ((void (*)(id, SEL, id))objc_msgSend)(mr, @selector(setParameters:), _leafAttrParams);

  ((void (*)(id, SEL, id, dispatch_queue_t, void (^)(id)))objc_msgSend)(
    _device,
    @selector(sendAccessibilityRequestAsync:completionQueue:completionHandler:),
    mr,
    _queue,
    ^(id resp) {
      id rd = resp ? ((id (*)(id, SEL))objc_msgSend)(resp, @selector(resultData)) : nil;
      NSDictionary *attrs = [rd isKindOfClass:[NSDictionary class]] ? (NSDictionary *)rd : nil;
      node.attributes = attrs;

      BOOL isRemote = isRemoteTranslationObject(node.translationObject, self.rootPid);
      BOOL needsKids = (node.depth + 1 < kAxMaxDepth) && (isRemote || shouldFetchChildrenForNode(attrs));
      os_unfair_lock_lock(&self->_lock);
      self->_inFlight--;
      if (needsKids && self->_totalNodes < kAxMaxNodes) {
        [self->_pendingChildren addObject:node];
        dispatch_group_enter(self->_group);
      }
      os_unfair_lock_unlock(&self->_lock);

      [self drainQueue];
      dispatch_group_leave(self->_group);
    }
  );
}

- (void)dispatchChildrenRPC:(AXTreeNode *)node {
  id mr = ((id (*)(id, SEL, id))objc_msgSend)(_reqCls, @selector(requestWithTranslation:), node.translationObject);
  ((void (*)(id, SEL, NSUInteger))objc_msgSend)(mr, @selector(setRequestType:), kAXPRequestMultipleAttributes);
  ((void (*)(id, SEL, id))objc_msgSend)(mr, @selector(setParameters:), _childrenOnlyParams);

  ((void (*)(id, SEL, id, dispatch_queue_t, void (^)(id)))objc_msgSend)(
    _device,
    @selector(sendAccessibilityRequestAsync:completionQueue:completionHandler:),
    mr,
    _queue,
    ^(id resp) {
      id rd = resp ? ((id (*)(id, SEL))objc_msgSend)(resp, @selector(resultData)) : nil;
      NSDictionary *rdDict = [rd isKindOfClass:[NSDictionary class]] ? (NSDictionary *)rd : nil;
      NSArray *kids = nil;
      if (rdDict) {
        id direct = rdDict[@(kAXPAttrChildren)];
        id ordered = rdDict[@(kAXPAttrChildrenInNavigationOrder)];
        if ([direct isKindOfClass:[NSArray class]] && [direct count] > 0) {
          kids = direct;
        } else if ([ordered isKindOfClass:[NSArray class]] && [ordered count] > 0) {
          kids = ordered;
        } else if ([direct isKindOfClass:[NSArray class]]) {
          kids = direct;
        }
      }

      os_unfair_lock_lock(&self->_lock);
      self->_inFlight--;
      os_unfair_lock_unlock(&self->_lock);

      if (kids.count > 0) {
        [self enqueueChildren:kids forParent:node];
      } else {
        [self drainQueue];
      }
      dispatch_group_leave(self->_group);
    }
  );
}

@end

static NSDictionary *captureAppTree(double startMs) {
  NSString *rootErr = nil;
  id rootObj = fetchRootTranslationObject(gDevice, gAxQueue, gReqCls, gObjCls, gDisplay0Params, &rootErr);
  if (!rootObj) {
    return @{
      @"ok": @NO,
      @"error": rootErr ?: @"No accessibility root",
      @"elapsedMs": @(round2(nowMs() - startMs)),
    };
  }

  AXTreeNode *rootNode = [[AXTreeNode alloc] initWithTranslationObject:rootObj depth:0];
  NSDictionary *rootAttrs = fetchNodeAttributesSync(gDevice, gAxQueue, gReqCls, rootObj, gRootAttrParams, 5.0);

  NSArray *rootKids = [rootAttrs[@(kAXPAttrChildren)] isKindOfClass:[NSArray class]]
    ? rootAttrs[@(kAXPAttrChildren)] : nil;
  if (rootKids.count == 0 && [rootAttrs[@(kAXPAttrChildrenInNavigationOrder)] isKindOfClass:[NSArray class]]) {
    rootKids = rootAttrs[@(kAXPAttrChildrenInNavigationOrder)];
  }
  if (!rootAttrs || rootKids.count == 0) {
    usleep(200000);
    id retryRoot = fetchRootTranslationObject(gDevice, gAxQueue, gReqCls, gObjCls, gDisplay0Params, NULL);
    if (retryRoot) {
      rootObj = retryRoot;
      rootNode.translationObject = retryRoot;
    }
    NSDictionary *retryAttrs = fetchNodeAttributesSync(gDevice, gAxQueue, gReqCls, rootObj, gRootAttrParams, 4.0);
    if (retryAttrs) {
      rootAttrs = retryAttrs;
      rootKids = [rootAttrs[@(kAXPAttrChildren)] isKindOfClass:[NSArray class]]
        ? rootAttrs[@(kAXPAttrChildren)] : nil;
      if (rootKids.count == 0 && [rootAttrs[@(kAXPAttrChildrenInNavigationOrder)] isKindOfClass:[NSArray class]]) {
        rootKids = rootAttrs[@(kAXPAttrChildrenInNavigationOrder)];
      }
    }
  }

  rootNode.attributes = rootAttrs;

  AXTreeWalker *walker = [[AXTreeWalker alloc] initWithDevice:gDevice
                                                        queue:gAxQueue
                                                       reqCls:gReqCls
                                               leafAttrParams:gLeafAttrParams
                                           childrenOnlyParams:gChildrenOnlyParams];
  int rootPid = 0;
  if ([rootObj respondsToSelector:@selector(pid)]) {
    rootPid = ((int (*)(id, SEL))objc_msgSend)(rootObj, @selector(pid));
  }
  walker.rootPid = rootPid;
  NSString *rootKey = visitedKeyForTranslationObject(rootObj);
  if (rootKey) {
    [walker.visited addObject:rootKey];
  }

  if (rootKids.count > 0) {
    [walker enqueueChildren:rootKids forParent:rootNode];
    dispatch_group_wait(walker.group, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(12 * NSEC_PER_SEC)));
  }

  NSMutableArray<NSDictionary *> *elements = [NSMutableArray arrayWithCapacity:(NSUInteger)walker.totalNodes];
  flattenPreOrder(rootNode, elements);

  return @{
    @"ok": @YES,
    @"rootPid": @(rootPid),
    @"isSpringBoard": @(isSpringBoardPid(rootPid)),
    @"elements": elements,
    @"elapsedMs": @(round2(nowMs() - startMs)),
  };
}

static id hitTestPointSync(double x, double y, double timeoutSec) {
  id req = [[gReqCls alloc] init];
  ((void (*)(id, SEL, NSUInteger))objc_msgSend)(req, @selector(setRequestType:), kAXPRequestHitTest);
  ((void (*)(id, SEL, id))objc_msgSend)(req, @selector(setTranslation:), [[gObjCls alloc] init]);
  ((void (*)(id, SEL, id))objc_msgSend)(req, @selector(setParameters:), @{
    @"displayId": @0,
    @"point": [NSValue valueWithPoint:NSMakePoint(x, y)],
  });
  id resp = sendAXRequestSync(gDevice, gAxQueue, req, timeoutSec, NULL);
  return resp ? ((id (*)(id, SEL))objc_msgSend)(resp, @selector(translationResponse)) : nil;
}

static int translationPid(id obj) {
  if (!obj || ![obj respondsToSelector:@selector(pid)]) return 0;
  return ((int (*)(id, SEL))objc_msgSend)(obj, @selector(pid));
}

/*
 * Fast SpringBoard overlay probe.
 *
 * Verified empirically on live iOS 26.4 (Maps Location & Health Notifications
 * alerts):
 *   - kAXPRequestApplicationObject (reqType=1) with a SpringBoard PID ignores
 *     the PID and returns the empty system-wide AX object.
 *   - kAXPRequestFrontMostApp (reqType=4) returns SpringBoard in ~2-3ms with
 *     the complete alert tree (exact titles, buttons, frames) whenever a
 *     system alert is presented, and returns the foreground app PID in ~2-3ms
 *     when no alert is up.
 *   - kAXPRequestHitTest (reqType=6) can miss real SpringBoard alerts (returned
 *     pid=-1 on Maps' center) and stalls during app launch transitions.
 *
 * Strategy: check FrontMostApp first (~2-3ms). If it resolves to SpringBoard,
 * capture the exact alert tree (~20ms). If it resolves to a non-SpringBoard
 * app, return isSpringBoard=NO immediately. Fall back to the HitTest sweep only
 * if FrontMostApp cannot resolve a PID.
 */
static NSDictionary *probeSpringBoardOverlay(double startMs) {
  id fmReq = [[gReqCls alloc] init];
  ((void (*)(id, SEL, NSUInteger))objc_msgSend)(fmReq, @selector(setRequestType:), kAXPRequestFrontMostApp);
  ((void (*)(id, SEL, id))objc_msgSend)(fmReq, @selector(setTranslation:), [[gObjCls alloc] init]);
  id fmResp = sendAXRequestSync(gDevice, gAxQueue, fmReq, 0.25, NULL);
  id fmObj = fmResp ? ((id (*)(id, SEL))objc_msgSend)(fmResp, @selector(translationResponse)) : nil;
  int fmPid = translationPid(fmObj);
  if (fmPid > 0) {
    if (isSpringBoardPid(fmPid)) {
      return captureAppTree(startMs);
    }
    return @{
      @"ok": @YES,
      @"rootPid": @(fmPid),
      @"isSpringBoard": @NO,
      @"elements": @[],
      @"elapsedMs": @(round2(nowMs() - startMs)),
    };
  }

  double w = (gLogicalW > 100.0) ? gLogicalW : 402.0;
  double h = (gLogicalH > 100.0) ? gLogicalH : 874.0;

  double probeYs[3] = { h * 0.40, h * 0.46, h * 0.52 };
  __block int sbPid = 0;
  dispatch_group_t checkGroup = dispatch_group_create();
  for (int i = 0; i < 3; i++) {
    double py = probeYs[i];
    dispatch_group_enter(checkGroup);
    dispatch_async(gAxQueue, ^{
      id hit = hitTestPointSync(w * 0.50, py, 0.20);
      int pid = translationPid(hit);
      if (isSpringBoardPid(pid)) {
        @synchronized (gReqCls) {
          if (sbPid == 0) sbPid = pid;
        }
      }
      dispatch_group_leave(checkGroup);
    });
  }
  dispatch_group_wait(checkGroup, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(250 * NSEC_PER_MSEC)));

  if (sbPid == 0) {
    return @{
      @"ok": @YES,
      @"rootPid": @0,
      @"isSpringBoard": @NO,
      @"elements": @[],
      @"elapsedMs": @(round2(nowMs() - startMs)),
    };
  }

  static const double kXs[3] = { 0.28, 0.50, 0.72 };
  static const int kRows = 9;
  NSMutableSet<NSString *> *seen = [NSMutableSet setWithCapacity:16];
  NSMutableArray<AXTreeNode *> *nodes = [NSMutableArray arrayWithCapacity:16];
  dispatch_group_t sweepGroup = dispatch_group_create();

  for (int r = 0; r < kRows; r++) {
    double py = h * (0.28 + 0.05 * r);
    for (int c = 0; c < 3; c++) {
      double px = w * kXs[c];
      dispatch_group_enter(sweepGroup);
      dispatch_async(gAxQueue, ^{
        id hit = hitTestPointSync(px, py, 0.5);
        int pid = translationPid(hit);
        if (hit && isSpringBoardPid(pid)) {
          NSString *key = visitedKeyForTranslationObject(hit);
          BOOL shouldFetch = NO;
          @synchronized (seen) {
            if (!key || ![seen containsObject:key]) {
              if (key) [seen addObject:key];
              shouldFetch = YES;
            }
          }
          if (shouldFetch) {
            NSDictionary *attrs = fetchNodeAttributesSync(gDevice, gAxQueue, gReqCls, hit, gLeafAttrParams, 0.5);
            if (attrs) {
              AXTreeNode *node = [[AXTreeNode alloc] initWithTranslationObject:hit depth:0];
              node.attributes = attrs;
              @synchronized (nodes) {
                [nodes addObject:node];
              }
            }
          }
        }
        dispatch_group_leave(sweepGroup);
      });
    }
  }
  dispatch_group_wait(sweepGroup, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(1 * NSEC_PER_SEC)));

  [nodes sortUsingComparator:^NSComparisonResult(AXTreeNode *a, AXTreeNode *b) {
    CGRect fa = CGRectZero, fb = CGRectZero;
    extractRect(a.attributes[@(kAXPAttrFrame)], &fa);
    extractRect(b.attributes[@(kAXPAttrFrame)], &fb);
    if (fabs(fa.origin.y - fb.origin.y) > 4.0) {
      return fa.origin.y < fb.origin.y ? NSOrderedAscending : NSOrderedDescending;
    }
    if (fabs(fa.origin.x - fb.origin.x) > 4.0) {
      return fa.origin.x < fb.origin.x ? NSOrderedAscending : NSOrderedDescending;
    }
    return NSOrderedSame;
  }];

  NSMutableArray<NSDictionary *> *elements = [NSMutableArray arrayWithCapacity:nodes.count];
  for (AXTreeNode *node in nodes) {
    flattenPreOrder(node, elements);
  }

  return @{
    @"ok": @YES,
    @"rootPid": @(sbPid),
    @"isSpringBoard": @YES,
    @"elements": elements,
    @"elapsedMs": @(round2(nowMs() - startMs)),
  };
}

/* =========================================================================
 * HID input: CoreDevice dtuhidd (Xcode 27+ / iOS 27+) with legacy
 * SimulatorKit IndigoHID fallback (Xcode 26.x / older hosts).
 * ========================================================================= */

static xpc_object_t makeDtuhiddBarrierMessage(void) {
  xpc_object_t message = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_bool(message, "isBarrier", true);
  xpc_dictionary_set_string(message, "featureIdentifier", kHidServiceName);
  return message;
}

static xpc_object_t makeDtuhiddDigitizerMessage(double nx, double ny, uint64_t eventType) {
  xpc_object_t pt1 = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_double(pt1, "x", clamp01(nx));
  xpc_dictionary_set_double(pt1, "y", clamp01(ny));

  xpc_object_t payload = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_value(payload, "pointOne", pt1);
  xpc_dictionary_set_uint64(payload, "eventType", eventType);
  xpc_dictionary_set_uint64(payload, "edge", 0);
  xpc_dictionary_set_uint64(payload, "target", kDigitizerTargetMainScreen);

  xpc_object_t message = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_string(message, "messageType", "IndigoDigitizerEvent");
  xpc_dictionary_set_bool(message, "isBarrier", false);
  xpc_dictionary_set_string(message, "featureIdentifier", kHidServiceName);
  xpc_dictionary_set_value(message, "payload", payload);
  return message;
}

static BOOL dtuhiddBarrier(xpc_connection_t connection, int timeoutMs, NSString **outError) {
  dispatch_semaphore_t replied = dispatch_semaphore_create(0);
  __block BOOL failed = NO;
  xpc_connection_send_message_with_reply(
    connection,
    makeDtuhiddBarrierMessage(),
    dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0),
    ^(xpc_object_t reply) {
      failed = xpc_get_type(reply) == XPC_TYPE_ERROR;
      dispatch_semaphore_signal(replied);
    }
  );
  if (dispatch_semaphore_wait(replied, dispatch_time(DISPATCH_TIME_NOW, (int64_t)timeoutMs * NSEC_PER_MSEC)) != 0) {
    if (outError) *outError = @"dtuhidd HID service timed out";
    return NO;
  }
  if (failed) {
    if (outError) *outError = @"dtuhidd HID service refused the connection";
    return NO;
  }
  return YES;
}

static BOOL connectHidService(id device) {
  EndpointFromPortFn endpointFromPort = (EndpointFromPortFn)dlsym(RTLD_DEFAULT, "xpc_endpoint_create_mach_port_4sim");
  EnableSimToHostFn enableSimToHost = (EnableSimToHostFn)dlsym(RTLD_DEFAULT, "xpc_connection_enable_sim2host_4sim");
  if (!endpointFromPort || !enableSimToHost) return NO;
  if (![device respondsToSelector:@selector(lookup:error:)]) return NO;
  mach_port_t (*lookup)(id, SEL, id, NSError **) = (void *)objc_msgSend;
  NSString *serviceName = [NSString stringWithUTF8String:kHidServiceName];
  for (int attempt = 1; attempt <= 3; attempt++) {
    NSError *error = nil;
    mach_port_t port = lookup(device, @selector(lookup:error:), serviceName, &error);
    if (port == MACH_PORT_NULL) return NO;
    xpc_object_t endpoint = endpointFromPort(port, 0, 0);
    if (!endpoint) return NO;
    xpc_connection_t connection = xpc_connection_create_from_endpoint(endpoint);
    enableSimToHost(connection);
    xpc_connection_set_event_handler(connection, ^(xpc_object_t event) {
      if (xpc_get_type(event) == XPC_TYPE_ERROR) {
        atomic_store(&gHidServiceBroken, 1);
      }
    });
    xpc_connection_activate(connection);
    if (dtuhiddBarrier(connection, 3000, NULL)) {
      atomic_store(&gHidServiceBroken, 0);
      gHidService = connection;
      return YES;
    }
    xpc_connection_cancel(connection);
    if (attempt < 3) sleep(1);
  }
  return NO;
}

static BOOL ensureHidService(void) {
  if (!gHidService) return NO;
  if (!atomic_load(&gHidServiceBroken)) return YES;
  xpc_connection_cancel(gHidService);
  gHidService = NULL;
  atomic_store(&gHidServiceBroken, 0);
  return connectHidService(gDevice);
}

/* =========================================================================
 * Coordinate normalization (mirrors daemon normalizeCoordPoint semantics)
 * ========================================================================= */

static int gRotateCW = 0;

static void applyDisplayRotationToUnit(double *u, double *v) {
  if (gRotateCW == 90) {
    double rx = *v;
    double ry = 1.0 - *u;
    *u = clamp01(rx);
    *v = clamp01(ry);
  } else if (gRotateCW == 180) {
    *u = clamp01(1.0 - *u);
    *v = clamp01(1.0 - *v);
  } else if (gRotateCW == 270) {
    double rx = 1.0 - *v;
    double ry = *u;
    *u = clamp01(rx);
    *v = clamp01(ry);
  }
}

static void normalizePointToUnit(double x, double y, double *outX, double *outY) {
  if (x >= 0.0 && y >= 0.0 && x <= 1.0 && y <= 1.0) {
    *outX = clamp01(x);
    *outY = clamp01(y);
    applyDisplayRotationToUnit(outX, outY);
    return;
  }
  if (x <= gLogicalW && y <= gLogicalH) {
    *outX = clamp01(x / (gLogicalW > 0 ? gLogicalW : 1.0));
    *outY = clamp01(y / (gLogicalH > 0 ? gLogicalH : 1.0));
    applyDisplayRotationToUnit(outX, outY);
    return;
  }
  if (x <= gPixelW && y <= gPixelH) {
    *outX = clamp01(x / (gPixelW > 0 ? gPixelW : 1.0));
    *outY = clamp01(y / (gPixelH > 0 ? gPixelH : 1.0));
    applyDisplayRotationToUnit(outX, outY);
    return;
  }
  *outX = clamp01(x / (gLogicalW > 0 ? gLogicalW : 1.0));
  *outY = clamp01(y / (gLogicalH > 0 ? gLogicalH : 1.0));
  applyDisplayRotationToUnit(outX, outY);
}

static void normalizeSwipeToUnit(double x1, double y1, double x2, double y2,
                                 double *ox1, double *oy1, double *ox2, double *oy2) {
  if (x1 >= 0.0 && y1 >= 0.0 && x2 >= 0.0 && y2 >= 0.0 &&
      x1 <= 1.0 && y1 <= 1.0 && x2 <= 1.0 && y2 <= 1.0) {
    *ox1 = clamp01(x1);
    *oy1 = clamp01(y1);
    *ox2 = clamp01(x2);
    *oy2 = clamp01(y2);
    applyDisplayRotationToUnit(ox1, oy1);
    applyDisplayRotationToUnit(ox2, oy2);
    return;
  }
  double maxX = fmax(x1, x2);
  double maxY = fmax(y1, y2);
  double denomW = gLogicalW > 0 ? gLogicalW : 1.0;
  double denomH = gLogicalH > 0 ? gLogicalH : 1.0;
  if (!(maxX <= gLogicalW && maxY <= gLogicalH) && (maxX <= gPixelW && maxY <= gPixelH)) {
    denomW = gPixelW > 0 ? gPixelW : 1.0;
    denomH = gPixelH > 0 ? gPixelH : 1.0;
  }
  *ox1 = clamp01(x1 / denomW);
  *oy1 = clamp01(y1 / denomH);
  *ox2 = clamp01(x2 / denomW);
  *oy2 = clamp01(y2 / denomH);
  applyDisplayRotationToUnit(ox1, oy1);
  applyDisplayRotationToUnit(ox2, oy2);
}

static BOOL enqueueTouchPoint(id hidClient,
                              dispatch_queue_t completionQueue,
                              dispatch_group_t group,
                              uint32_t touchTarget,
                              double nx,
                              double ny,
                              NSUInteger eventType,
                              BOOL allowCoalesce,
                              void (^onError)(NSString *errMsg),
                              NSString **outError) {
  if (!hidClient || !gMouseFn) {
    if (outError) *outError = @"Legacy IndigoHID client unavailable";
    return NO;
  }
  CGPoint pt = CGPointMake(clamp01(nx), clamp01(ny));
  CGSize unitSize = CGSizeMake(1.0, 1.0);
  void *msg = gMouseFn(&pt, NULL, touchTarget, eventType, unitSize, 0);
  if (!msg) {
    if (allowCoalesce) {
      /* SimulatorKit coalesces drags faster than ~60Hz by returning NULL. */
      return YES;
    }
    if (outError) *outError = @"IndigoHIDMessageForMouseNSEvent returned NULL";
    return NO;
  }
  if (group) dispatch_group_enter(group);
  void (^completion)(NSError *) = ^(NSError *error) {
    if (error && onError) {
      onError([error localizedDescription] ?: @"IndigoHID send failed");
    }
    if (group) dispatch_group_leave(group);
  };
  SEL sendSel = @selector(sendWithMessage:freeWhenDone:completionQueue:completion:);
  void (*msgSend)(id, SEL, void *, BOOL, dispatch_queue_t, void (^)(NSError *)) = (void *)objc_msgSend;
  msgSend(hidClient, sendSel, msg, YES, completionQueue, completion);
  return YES;
}

static BOOL waitForLegacyTouchGroup(dispatch_group_t group, int timeoutMs, NSString *firstErr, NSString **outError) {
  long timedOut = dispatch_group_wait(group, dispatch_time(DISPATCH_TIME_NOW, (int64_t)timeoutMs * NSEC_PER_MSEC));
  if (timedOut != 0) {
    if (outError) *outError = @"IndigoHID send timed out";
    return NO;
  }
  if (firstErr) {
    if (outError) *outError = firstErr;
    return NO;
  }
  return YES;
}

static xpc_object_t makeDtuhiddButtonMessage(uint16_t usagePage, uint16_t usageCode, uint64_t state) {
  xpc_object_t payload = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_uint64(payload, "usagePage", usagePage);
  xpc_dictionary_set_uint64(payload, "usageCode", usageCode);
  xpc_dictionary_set_uint64(payload, "state", state);

  xpc_object_t message = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_string(message, "messageType", "IndigoButtonEvent");
  xpc_dictionary_set_bool(message, "isBarrier", false);
  xpc_dictionary_set_string(message, "featureIdentifier", kHidServiceName);
  xpc_dictionary_set_value(message, "payload", payload);
  return message;
}

static void ensureHardwareKeyboardEnabled(void) {
  if (gHardwareKeyboardEnabled || !gDevice) return;
  gHardwareKeyboardEnabled = YES;
  if ([gDevice respondsToSelector:@selector(setHardwareKeyboardEnabled:keyboardType:error:)]) {
    BOOL (*setHardwareKeyboard)(id, SEL, BOOL, unsigned char, NSError **) = (void *)objc_msgSend;
    setHardwareKeyboard(gDevice, @selector(setHardwareKeyboardEnabled:keyboardType:error:), YES, 0, NULL);
  }
}

static xpc_object_t makeDtuhiddKeyboardMessage(uint32_t usage, uint64_t state) {
  xpc_object_t payload = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_uint64(payload, "usageCode", usage);
  xpc_dictionary_set_uint64(payload, "state", state);

  xpc_object_t message = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_string(message, "messageType", "IndigoKeyboardButtonEvent");
  xpc_dictionary_set_bool(message, "isBarrier", false);
  xpc_dictionary_set_string(message, "featureIdentifier", kHidServiceName);
  xpc_dictionary_set_value(message, "payload", payload);
  return message;
}

static BOOL performKeyEvents(NSArray<NSDictionary *> *events, NSString **outError) {
  if (!events || events.count == 0) return YES;
  ensureHardwareKeyboardEnabled();

  if (ensureHidService()) {
    BOOL needBarrier = NO;
    for (NSDictionary *ev in events) {
      NSNumber *codeNum = [ev[@"code"] isKindOfClass:[NSNumber class]] ? ev[@"code"] : nil;
      if (!codeNum) continue;
      uint32_t code = [codeNum unsignedIntValue];
      NSString *phase = [ev[@"phase"] isKindOfClass:[NSString class]] ? ev[@"phase"] : @"";
      if ([phase isEqualToString:@"down"]) {
        xpc_connection_send_message(gHidService, makeDtuhiddKeyboardMessage(code, kIndigoButtonOpDown));
      } else if ([phase isEqualToString:@"up"]) {
        xpc_connection_send_message(gHidService, makeDtuhiddKeyboardMessage(code, kIndigoButtonOpUp));
        needBarrier = YES;
      } else {
        xpc_connection_send_message(gHidService, makeDtuhiddKeyboardMessage(code, kIndigoButtonOpDown));
        usleep(2000);
        xpc_connection_send_message(gHidService, makeDtuhiddKeyboardMessage(code, kIndigoButtonOpUp));
        needBarrier = YES;
      }
      usleep(2000);
    }
    if (needBarrier) {
      return dtuhiddBarrier(gHidService, 2000, outError);
    }
    return YES;
  }

  if (gLegacyKeyboardIgnored) {
    if (outError) *outError = @"Keyboard HID unavailable: simulator requires dtuhidd keyboard service";
    return NO;
  }
  if (!gHidClient || !gKeyFn) {
    if (outError) *outError = @"Keyboard HID unavailable";
    return NO;
  }

  dispatch_group_t group = dispatch_group_create();
  __block NSString *firstErr = nil;
  SEL sendSel = @selector(sendWithMessage:freeWhenDone:completionQueue:completion:);
  void (*msgSend)(id, SEL, void *, BOOL, dispatch_queue_t, void (^)(NSError *)) = (void *)objc_msgSend;

  for (NSDictionary *ev in events) {
    NSNumber *codeNum = [ev[@"code"] isKindOfClass:[NSNumber class]] ? ev[@"code"] : nil;
    if (!codeNum) continue;
    uint32_t code = [codeNum unsignedIntValue];
    NSString *phase = [ev[@"phase"] isKindOfClass:[NSString class]] ? ev[@"phase"] : @"";
    BOOL sendDown = ![phase isEqualToString:@"up"];
    BOOL sendUp = ![phase isEqualToString:@"down"];
    if (sendDown) {
      void *downMsg = gKeyFn(code, kIndigoButtonOpDown);
      if (downMsg) {
        dispatch_group_enter(group);
        msgSend(gHidClient, sendSel, downMsg, YES, gHidQueue, ^(NSError *error) {
          if (error && !firstErr) firstErr = [error localizedDescription] ?: @"IndigoHID key down failed";
          dispatch_group_leave(group);
        });
      }
      if (sendUp) usleep(2000);
    }
    if (sendUp) {
      void *upMsg = gKeyFn(code, kIndigoButtonOpUp);
      if (upMsg) {
        dispatch_group_enter(group);
        msgSend(gHidClient, sendSel, upMsg, YES, gHidQueue, ^(NSError *error) {
          if (error && !firstErr) firstErr = [error localizedDescription] ?: @"IndigoHID key up failed";
          dispatch_group_leave(group);
        });
      }
    }
    usleep(2000);
  }
  return waitForLegacyTouchGroup(group, 3000, firstErr, outError);
}

static BOOL performButtonCode(uint32_t buttonCode, useconds_t holdUs, NSString **outError) {
  if (ensureHidService()) {
    uint16_t usageCode = (buttonCode == kIndigoButtonLock) ? kHidUsageConsumerPower : kHidUsageConsumerMenu;
    xpc_connection_send_message(gHidService, makeDtuhiddButtonMessage(kHidUsagePageConsumer, usageCode, kIndigoButtonOpDown));
    if (holdUs > 0) usleep(holdUs);
    xpc_connection_send_message(gHidService, makeDtuhiddButtonMessage(kHidUsagePageConsumer, usageCode, kIndigoButtonOpUp));
    return dtuhiddBarrier(gHidService, 2000, outError);
  }
  if (!gHidClient || !gButtonFn) {
    if (outError) *outError = @"Hardware button HID unavailable";
    return NO;
  }
  void *downMsg = gButtonFn(buttonCode, kIndigoButtonOpDown, kIndigoHIDTargetHardware);
  void *upMsg = gButtonFn(buttonCode, kIndigoButtonOpUp, kIndigoHIDTargetHardware);
  if (!downMsg || !upMsg) {
    if (outError) *outError = @"IndigoHIDMessageForButton returned NULL";
    return NO;
  }
  dispatch_group_t group = dispatch_group_create();
  __block NSString *firstErr = nil;
  SEL sendSel = @selector(sendWithMessage:freeWhenDone:completionQueue:completion:);
  void (*msgSend)(id, SEL, void *, BOOL, dispatch_queue_t, void (^)(NSError *)) = (void *)objc_msgSend;

  dispatch_group_enter(group);
  msgSend(gHidClient, sendSel, downMsg, YES, gHidQueue, ^(NSError *error) {
    if (error && !firstErr) firstErr = [error localizedDescription] ?: @"IndigoHID button down failed";
    dispatch_group_leave(group);
  });
  if (holdUs > 0) usleep(holdUs);
  dispatch_group_enter(group);
  msgSend(gHidClient, sendSel, upMsg, YES, gHidQueue, ^(NSError *error) {
    if (error && !firstErr) firstErr = [error localizedDescription] ?: @"IndigoHID button up failed";
    dispatch_group_leave(group);
  });
  return waitForLegacyTouchGroup(group, 2000, firstErr, outError);
}

static BOOL performButton(NSString *name, NSString **outError) {
  if ([name isEqualToString:@"home"]) {
    return performButtonCode(kIndigoButtonHome, 20000, outError);
  }
  if ([name isEqualToString:@"lock"]) {
    return performButtonCode(kIndigoButtonLock, 20000, outError);
  }
  if ([name isEqualToString:@"app_switcher"]) {
    if (!performButtonCode(kIndigoButtonHome, 25000, outError)) return NO;
    usleep(50000);
    return performButtonCode(kIndigoButtonHome, 25000, outError);
  }
  if (outError) *outError = [NSString stringWithFormat:@"Unsupported button \"%@\"", name ?: @""];
  return NO;
}

static BOOL performTap(double x, double y, NSString **outError) {
  double nx = 0.0, ny = 0.0;
  normalizePointToUnit(x, y, &nx, &ny);
  if (ensureHidService()) {
    xpc_connection_send_message(gHidService, makeDtuhiddDigitizerMessage(nx, ny, kDigitizerEventStart));
    usleep(20000);
    xpc_connection_send_message(gHidService, makeDtuhiddDigitizerMessage(nx, ny, kDigitizerEventEnd));
    return dtuhiddBarrier(gHidService, 2000, outError);
  }
  /* Pipeline down + up on the legacy IndigoHID client and wait once for both
   * completions instead of blocking for a full app-side ACK round-trip per phase. */
  dispatch_group_t group = dispatch_group_create();
  __block NSString *firstErr = nil;
  void (^onError)(NSString *) = ^(NSString *msg) {
    if (!firstErr) firstErr = msg;
  };
  if (!enqueueTouchPoint(gHidClient, gHidQueue, group, kIndigoHIDTargetTouch, nx, ny, kNSEventTypeLeftMouseDown, NO, onError, outError)) {
    return NO;
  }
  if (!enqueueTouchPoint(gHidClient, gHidQueue, group, kIndigoHIDTargetTouch, nx, ny, kNSEventTypeLeftMouseUp, NO, onError, outError)) {
    dispatch_group_wait(group, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(2 * NSEC_PER_SEC)));
    return NO;
  }
  return waitForLegacyTouchGroup(group, 2000, firstErr, outError);
}

static BOOL performSwipe(double x1, double y1, double x2, double y2, double durationMs, NSString **outError) {
  double nx1 = 0.0, ny1 = 0.0, nx2 = 0.0, ny2 = 0.0;
  normalizeSwipeToUnit(x1, y1, x2, y2, &nx1, &ny1, &nx2, &ny2);

  double dur = durationMs;
  if (!isfinite(dur)) dur = 260.0;
  dur = round(dur);
  if (dur < 50.0) dur = 50.0;
  if (dur > 5000.0) dur = 5000.0;

  int steps = (int)round(dur / 18.0);
  if (steps < 4) steps = 4;
  if (steps > 18) steps = 18;
  useconds_t stepDelayUs = (useconds_t)(lround(dur / (double)steps) * 1000.0);

  if (ensureHidService()) {
    double startMs = nowMs();
    xpc_connection_send_message(gHidService, makeDtuhiddDigitizerMessage(nx1, ny1, kDigitizerEventStart));
    for (int i = 1; i <= steps; i++) {
      double t = (double)i / (double)steps;
      double mx = nx1 + (nx2 - nx1) * t;
      double my = ny1 + (ny2 - ny1) * t;
      double sleepMs = (startMs + dur * t) - nowMs();
      if (sleepMs > 0.0) usleep((useconds_t)(sleepMs * 1000.0));
      xpc_connection_send_message(gHidService, makeDtuhiddDigitizerMessage(mx, my, kDigitizerEventPosition));
    }
    xpc_connection_send_message(gHidService, makeDtuhiddDigitizerMessage(nx2, ny2, kDigitizerEventEnd));
    return dtuhiddBarrier(gHidService, 2000, outError);
  }

  /* Pipeline down/move/up events on the legacy IndigoHID client using a single
   * dispatch_group barrier at the end, matching the dtuhidd path. Blocking on
   * every intermediate completion turns a 260ms swipe into 1.4s-1.9s inside
   * active UIKit apps (16 sequential ACK round-trips). */
  (void)stepDelayUs;
  dispatch_group_t group = dispatch_group_create();
  __block NSString *firstErr = nil;
  void (^onError)(NSString *) = ^(NSString *msg) {
    if (!firstErr) firstErr = msg;
  };
  double startMs = nowMs();
  if (!enqueueTouchPoint(gHidClient, gHidQueue, group, kIndigoHIDTargetTouch, nx1, ny1, kNSEventTypeLeftMouseDown, NO, onError, outError)) {
    return NO;
  }
  for (int i = 1; i <= steps; i++) {
    double t = (double)i / (double)steps;
    double mx = nx1 + (nx2 - nx1) * t;
    double my = ny1 + (ny2 - ny1) * t;
    double sleepMs = (startMs + dur * t) - nowMs();
    if (sleepMs > 0.0) usleep((useconds_t)(sleepMs * 1000.0));
    /* IndigoHIDMessageForMouseNSEvent rejects LeftMouseDragged (6) by returning NULL;
     * both begin and move must pass LeftMouseDown (1). */
    if (!enqueueTouchPoint(gHidClient, gHidQueue, group, kIndigoHIDTargetTouch, mx, my, kNSEventTypeLeftMouseDown, YES, onError, outError)) {
      dispatch_group_wait(group, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(2 * NSEC_PER_SEC)));
      return NO;
    }
  }
  if (!enqueueTouchPoint(gHidClient, gHidQueue, group, kIndigoHIDTargetTouch, nx2, ny2, kNSEventTypeLeftMouseUp, NO, onError, outError)) {
    dispatch_group_wait(group, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(2 * NSEC_PER_SEC)));
    return NO;
  }
  return waitForLegacyTouchGroup(group, 2000, firstErr, outError);
}

/* =========================================================================
 * IOSurface framebuffer PNG capture (verbatim logic from ios-frame-capture.m)
 * ========================================================================= */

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
      if (gActiveScreenID > 0) {
        if (screenIDForDescriptor(desc) == gActiveScreenID) {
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

static IOSurfaceRef currentSurface(id io, id *ioDisplayDesc) {
  if (ioDisplayDesc && *ioDisplayDesc) {
    if (gActiveScreenID <= 0 || screenIDForDescriptor(*ioDisplayDesc) == gActiveScreenID) {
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
  uint8_t *rotBuf = NULL;

  void *base = IOSurfaceGetBaseAddress(surface);
  size_t bpr = IOSurfaceGetBytesPerRow(surface);
  size_t allocSize = IOSurfaceGetAllocSize(surface);
  if (base == NULL || bpr < width * 4 || allocSize < bpr * height) {
    if (outError) *outError = @"IOSurface memory layout is invalid";
    goto cleanup;
  }

  size_t imgW = width;
  size_t imgH = height;
  size_t imgBpr = bpr;
  const void *imgBase = base;
  if (gRotateCW == 90) {
    imgW = height;
    imgH = width;
    imgBpr = imgW * 4;
    rotBuf = (uint8_t *)malloc(imgBpr * imgH);
    if (!rotBuf) {
      if (outError) *outError = @"Out of memory rotating screenshot";
      goto cleanup;
    }
    const uint8_t *srcBytes = (const uint8_t *)base;
    for (size_t y = 0; y < height; y++) {
      const uint32_t *srcRow = (const uint32_t *)(srcBytes + y * bpr);
      size_t dstX = height - 1 - y;
      for (size_t x = 0; x < width; x++) {
        ((uint32_t *)rotBuf)[x * imgW + dstX] = srcRow[x];
      }
    }
    imgBase = rotBuf;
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

  provider = CGDataProviderCreateWithData(NULL, imgBase, imgBpr * imgH, NULL);
  if (!provider) {
    if (outError) *outError = @"Failed to create CGDataProvider from IOSurface";
    goto cleanup;
  }

  image = CGImageCreate(
    imgW,
    imgH,
    8,
    32,
    imgBpr,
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

  if (outWidth) *outWidth = imgW;
  if (outHeight) *outHeight = imgH;
  if (outBytes) *outBytes = buf.length;
  ok = YES;

cleanup:
  if (dest) CFRelease(dest);
  if (image) CGImageRelease(image);
  if (provider) CGDataProviderRelease(provider);
  if (colorSpace) CGColorSpaceRelease(colorSpace);
  if (rotBuf) free(rotBuf);
  IOSurfaceUnlock(surface, kIOSurfaceLockReadOnly, NULL);
  return ok;
}

static BOOL performScreenshot(NSString *outPath,
                              size_t *outWidth,
                              size_t *outHeight,
                              size_t *outBytes,
                              NSString **outError) {
  if (!gIO) {
    if (outError) *outError = @"Simulator has no IO client";
    return NO;
  }

  id desc = gDisplayDesc;
  IOSurfaceRef surface = currentSurface(gIO, &desc);
  gDisplayDesc = desc;
  if (!surface) {
    if (outError) *outError = @"No active IOSurface for simulator";
    return NO;
  }

  BOOL ok = writeSurfacePNG(surface, outPath, outWidth, outHeight, outBytes, outError);
  CFRelease(surface);
  return ok;
}

/* =========================================================================
 * JSON-RPC command handling
 * ========================================================================= */

static NSNumber *numberFromCommand(NSDictionary *cmd, NSString *key, BOOL *found) {
  id val = cmd[key];
  if ([val isKindOfClass:[NSNumber class]]) {
    if (found) *found = YES;
    return (NSNumber *)val;
  }
  if (found) *found = NO;
  return nil;
}

static NSString *stringFromCommand(NSDictionary *cmd, NSString *key) {
  id val = cmd[key];
  return [val isKindOfClass:[NSString class]] ? (NSString *)val : nil;
}

static id normalizedRequestId(id rawId) {
  if ([rawId isKindOfClass:[NSNumber class]] || [rawId isKindOfClass:[NSString class]]) {
    return rawId;
  }
  return [NSNull null];
}

/* Returns YES when the daemon should exit cleanly (quit). */
static BOOL handleCommand(NSDictionary *request) {
  id reqId = normalizedRequestId(request[@"id"]);
  NSString *cmd = stringFromCommand(request, @"cmd");

  if (!cmd) {
    writeJsonObject(@{
      @"id": reqId,
      @"ok": @NO,
      @"error": @"Command requires string \"cmd\"",
    });
    return NO;
  }

  if ([cmd isEqualToString:@"ping"]) {
    writeJsonObject(@{ @"id": reqId, @"ok": @YES });
    return NO;
  }

  if ([cmd isEqualToString:@"dump"]) {
    double startMs = nowMs();
    NSDictionary *result = captureAppTree(startMs);
    BOOL ok = [result[@"ok"] boolValue];
    NSMutableDictionary *resp = [NSMutableDictionary dictionaryWithCapacity:6];
    resp[@"id"] = reqId;
    resp[@"ok"] = @(ok);
    resp[@"elapsedMs"] = result[@"elapsedMs"] ?: @(round2(nowMs() - startMs));
    if (ok) {
      resp[@"elements"] = result[@"elements"] ?: @[];
      if (result[@"rootPid"]) resp[@"rootPid"] = result[@"rootPid"];
      if (result[@"isSpringBoard"]) resp[@"isSpringBoard"] = result[@"isSpringBoard"];
    } else {
      resp[@"error"] = result[@"error"] ?: @"Snapshot failed";
    }
    writeJsonObject(resp);
    return NO;
  }

  if ([cmd isEqualToString:@"overlay"]) {
    double startMs = nowMs();
    NSDictionary *result = probeSpringBoardOverlay(startMs);
    BOOL ok = [result[@"ok"] boolValue];
    NSMutableDictionary *resp = [NSMutableDictionary dictionaryWithCapacity:6];
    resp[@"id"] = reqId;
    resp[@"ok"] = @(ok);
    resp[@"elapsedMs"] = result[@"elapsedMs"] ?: @(round2(nowMs() - startMs));
    if (ok) {
      resp[@"elements"] = result[@"elements"] ?: @[];
      if (result[@"rootPid"]) resp[@"rootPid"] = result[@"rootPid"];
      if (result[@"isSpringBoard"]) resp[@"isSpringBoard"] = result[@"isSpringBoard"];
    } else {
      resp[@"error"] = result[@"error"] ?: @"Overlay probe failed";
    }
    writeJsonObject(resp);
    return NO;
  }

  if ([cmd isEqualToString:@"tap"]) {
    double startMs = nowMs();
    BOOL hasX = NO, hasY = NO;
    NSNumber *xNum = numberFromCommand(request, @"x", &hasX);
    NSNumber *yNum = numberFromCommand(request, @"y", &hasY);
    if (!hasX || !hasY || !xNum || !yNum) {
      writeJsonObject(@{
        @"id": reqId,
        @"ok": @NO,
        @"error": @"tap requires numeric \"x\" and \"y\"",
        @"elapsedMs": @(round2(nowMs() - startMs)),
      });
      return NO;
    }
    NSString *hidErr = nil;
    BOOL ok = performTap([xNum doubleValue], [yNum doubleValue], &hidErr);
    if (ok) {
      writeJsonObject(@{
        @"id": reqId,
        @"ok": @YES,
        @"elapsedMs": @(round2(nowMs() - startMs)),
      });
    } else {
      writeJsonObject(@{
        @"id": reqId,
        @"ok": @NO,
        @"error": hidErr ?: @"HID tap failed",
        @"elapsedMs": @(round2(nowMs() - startMs)),
      });
    }
    return NO;
  }

  if ([cmd isEqualToString:@"swipe"]) {
    double startMs = nowMs();
    BOOL hx1 = NO, hy1 = NO, hx2 = NO, hy2 = NO;
    NSNumber *x1Num = numberFromCommand(request, @"x1", &hx1);
    NSNumber *y1Num = numberFromCommand(request, @"y1", &hy1);
    NSNumber *x2Num = numberFromCommand(request, @"x2", &hx2);
    NSNumber *y2Num = numberFromCommand(request, @"y2", &hy2);
    if (!hx1 || !hy1 || !hx2 || !hy2 || !x1Num || !y1Num || !x2Num || !y2Num) {
      writeJsonObject(@{
        @"id": reqId,
        @"ok": @NO,
        @"error": @"swipe requires numeric \"x1\", \"y1\", \"x2\", and \"y2\"",
        @"elapsedMs": @(round2(nowMs() - startMs)),
      });
      return NO;
    }
    double durationMs = 260.0;
    BOOL hasDuration = NO;
    NSNumber *durNum = numberFromCommand(request, @"durationMs", &hasDuration);
    if (hasDuration && durNum) {
      durationMs = [durNum doubleValue];
    }
    NSString *hidErr = nil;
    BOOL ok = performSwipe([x1Num doubleValue], [y1Num doubleValue],
                           [x2Num doubleValue], [y2Num doubleValue],
                           durationMs, &hidErr);
    if (ok) {
      writeJsonObject(@{
        @"id": reqId,
        @"ok": @YES,
        @"elapsedMs": @(round2(nowMs() - startMs)),
      });
    } else {
      writeJsonObject(@{
        @"id": reqId,
        @"ok": @NO,
        @"error": hidErr ?: @"HID swipe failed",
        @"elapsedMs": @(round2(nowMs() - startMs)),
      });
    }
    return NO;
  }

  if ([cmd isEqualToString:@"button"]) {
    double startMs = nowMs();
    NSString *name = stringFromCommand(request, @"name");
    if (!name || name.length == 0) {
      writeJsonObject(@{
        @"id": reqId,
        @"ok": @NO,
        @"error": @"button requires non-empty string \"name\"",
        @"elapsedMs": @(round2(nowMs() - startMs)),
      });
      return NO;
    }
    NSString *hidErr = nil;
    BOOL ok = performButton(name, &hidErr);
    if (ok) {
      writeJsonObject(@{
        @"id": reqId,
        @"ok": @YES,
        @"elapsedMs": @(round2(nowMs() - startMs)),
      });
    } else {
      writeJsonObject(@{
        @"id": reqId,
        @"ok": @NO,
        @"error": hidErr ?: @"HID button failed",
        @"elapsedMs": @(round2(nowMs() - startMs)),
      });
    }
    return NO;
  }

  if ([cmd isEqualToString:@"key"]) {
    double startMs = nowMs();
    BOOL hasCode = NO;
    NSNumber *codeNum = numberFromCommand(request, @"code", &hasCode);
    if (!hasCode || !codeNum) {
      writeJsonObject(@{
        @"id": reqId,
        @"ok": @NO,
        @"error": @"key requires numeric \"code\"",
        @"elapsedMs": @(round2(nowMs() - startMs)),
      });
      return NO;
    }
    NSString *phase = stringFromCommand(request, @"phase") ?: @"";
    NSString *hidErr = nil;
    BOOL ok = performKeyEvents(@[@{ @"code": codeNum, @"phase": phase }], &hidErr);
    if (ok) {
      writeJsonObject(@{ @"id": reqId, @"ok": @YES, @"elapsedMs": @(round2(nowMs() - startMs)) });
    } else {
      writeJsonObject(@{ @"id": reqId, @"ok": @NO, @"error": hidErr ?: @"HID key failed", @"elapsedMs": @(round2(nowMs() - startMs)) });
    }
    return NO;
  }

  if ([cmd isEqualToString:@"keys"]) {
    double startMs = nowMs();
    id rawEvents = request[@"events"];
    if (![rawEvents isKindOfClass:[NSArray class]]) {
      writeJsonObject(@{
        @"id": reqId,
        @"ok": @NO,
        @"error": @"keys requires array \"events\"",
        @"elapsedMs": @(round2(nowMs() - startMs)),
      });
      return NO;
    }
    NSString *hidErr = nil;
    BOOL ok = performKeyEvents((NSArray<NSDictionary *> *)rawEvents, &hidErr);
    if (ok) {
      writeJsonObject(@{ @"id": reqId, @"ok": @YES, @"elapsedMs": @(round2(nowMs() - startMs)) });
    } else {
      writeJsonObject(@{ @"id": reqId, @"ok": @NO, @"error": hidErr ?: @"HID keys failed", @"elapsedMs": @(round2(nowMs() - startMs)) });
    }
    return NO;
  }

  if ([cmd isEqualToString:@"screenshot"]) {
    double startMs = nowMs();
    NSString *outPath = stringFromCommand(request, @"out");
    if (!outPath || outPath.length == 0) {
      writeJsonObject(@{
        @"id": reqId,
        @"ok": @NO,
        @"error": @"screenshot requires non-empty string \"out\"",
        @"elapsedMs": @(round2(nowMs() - startMs)),
      });
      return NO;
    }
    size_t width = 0, height = 0, bytes = 0;
    NSString *shotErr = nil;
    BOOL ok = performScreenshot(outPath, &width, &height, &bytes, &shotErr);
    if (ok) {
      writeJsonObject(@{
        @"id": reqId,
        @"ok": @YES,
        @"out": outPath,
        @"width": @(width),
        @"height": @(height),
        @"bytes": @(bytes),
        @"elapsedMs": @(round2(nowMs() - startMs)),
      });
    } else {
      writeJsonObject(@{
        @"id": reqId,
        @"ok": @NO,
        @"error": shotErr ?: @"Screenshot failed",
        @"elapsedMs": @(round2(nowMs() - startMs)),
      });
    }
    return NO;
  }

  if ([cmd isEqualToString:@"display"]) {
    int sid = 0;
    id sidObj = request[@"screenId"];
    if (!sidObj) sidObj = request[@"displayId"];
    if ([sidObj isKindOfClass:[NSNumber class]]) {
      sid = [(NSNumber *)sidObj intValue];
    }
    if (sid < 0 || sid > 999) {
      writeJsonObject(@{ @"id": reqId, @"ok": @NO, @"error": @"screenId must be between 0 and 999" });
      return NO;
    }
    int rot = 0;
    id rotObj = request[@"rotate"];
    if ([rotObj isKindOfClass:[NSNumber class]]) {
      int rv = [(NSNumber *)rotObj intValue];
      if (rv == 0 || rv == 90 || rv == 180 || rv == 270) rot = rv;
    }
    gActiveScreenID = sid;
    gRotateCW = rot;
    gDisplayDesc = nil;
    if (!gIO) {
      writeJsonObject(@{ @"id": reqId, @"ok": @NO, @"error": @"Simulator has no IO client" });
      return NO;
    }
    id desc = nil;
    IOSurfaceRef surf = findActiveSurface(gIO, &desc);
    if (!surf) {
      writeJsonObject(@{ @"id": reqId, @"ok": @NO, @"error": @"No matching active IOSurface for display" });
      return NO;
    }
    gDisplayDesc = desc;
    size_t sw = IOSurfaceGetWidth(surf);
    size_t sh = IOSurfaceGetHeight(surf);
    CFRelease(surf);
    double s = (gPointScale > 0.5) ? gPointScale : 3.0;
    if (gRotateCW == 90 || gRotateCW == 270) {
      gPixelW = (double)sh;
      gPixelH = (double)sw;
    } else {
      gPixelW = (double)sw;
      gPixelH = (double)sh;
    }
    gLogicalW = gPixelW / s;
    gLogicalH = gPixelH / s;
    writeJsonObject(@{
      @"id": reqId,
      @"ok": @YES,
      @"screenId": @(screenIDForDescriptor(desc)),
      @"width": @(sw),
      @"height": @(sh),
      @"logicalWidth": @(gLogicalW),
      @"logicalHeight": @(gLogicalH),
    });
    return NO;
  }

  if ([cmd isEqualToString:@"quit"]) {
    writeJsonObject(@{ @"id": reqId, @"ok": @YES });
    return YES;
  }

  writeJsonObject(@{
    @"id": reqId,
    @"ok": @NO,
    @"error": [NSString stringWithFormat:@"Unsupported command \"%@\"", cmd],
  });
  return NO;
}

/* =========================================================================
 * Screen geometry probing
 * ========================================================================= */

static void probeScreenGeometry(id device) {
  id deviceType = nil;
  if ([device respondsToSelector:@selector(deviceType)]) {
    deviceType = ((id (*)(id, SEL))objc_msgSend)(device, @selector(deviceType));
  }
  if (!deviceType) return;

  CGSize size = CGSizeZero;
  if ([deviceType respondsToSelector:@selector(mainScreenSize)]) {
    size = ((CGSize (*)(id, SEL))objc_msgSend)(deviceType, @selector(mainScreenSize));
  }
  float scale = 1.0f;
  if ([deviceType respondsToSelector:@selector(mainScreenScale)]) {
    scale = ((float (*)(id, SEL))objc_msgSend)(deviceType, @selector(mainScreenScale));
  }
  if (size.width > 0 && size.height > 0) {
    gPixelW = size.width;
    gPixelH = size.height;
    double s = (scale > 0.5f) ? (double)scale : 1.0;
    gPointScale = s;
    gLogicalW = size.width / s;
    gLogicalH = size.height / s;
  }
}

/* =========================================================================
 * main
 * ========================================================================= */

int main(int argc, char **argv) {
  @autoreleasepool {
    if (argc < 2) {
      fprintf(stderr, "Usage: ios-driver <simulator-udid>\n");
      return 2;
    }

    NSString *udidString = [NSString stringWithUTF8String:argv[1]];
    if (udidString.length == 0) {
      fprintf(stderr, "Usage: ios-driver <simulator-udid>\n");
      return 2;
    }
    gUdid = udidString;

    signal(SIGPIPE, SIG_IGN);
    struct sigaction sa;
    memset(&sa, 0, sizeof(sa));
    sa.sa_handler = handleTermSignal;
    sa.sa_flags = 0; /* Do not set SA_RESTART so SIGTERM/SIGINT unblocks getline() */
    sigaction(SIGTERM, &sa, NULL);
    sigaction(SIGINT, &sa, NULL);

    NSString *devDir = resolveDeveloperDir();
    if (!loadCoreSimulator(devDir)) {
      return failStartup(@"Failed to load CoreSimulator.framework");
    }

    void *axpHandle = dlopen(
      "/System/Library/PrivateFrameworks/AccessibilityPlatformTranslation.framework/AccessibilityPlatformTranslation",
      RTLD_NOW
    );
    if (!axpHandle) {
      return failStartup(@"Failed to load AccessibilityPlatformTranslation.framework");
    }

    Class ctxCls = objc_getClass("SimServiceContext");
    gReqCls = objc_getClass("AXPTranslatorRequest");
    gObjCls = objc_getClass("AXPTranslationObject");
    if (!ctxCls || !gReqCls || !gObjCls) {
      return failStartup(@"Required CoreSimulator or AXP classes unavailable");
    }

    NSError *err = nil;
    id ctx = ((id (*)(id, SEL, id, NSError **))objc_msgSend)(
      ctxCls, @selector(sharedServiceContextForDeveloperDir:error:), devDir, &err
    );
    if (!ctx) {
      return failStartup(err ? [err localizedDescription] : @"SimServiceContext init failed");
    }

    id deviceSet = ((id (*)(id, SEL, NSError **))objc_msgSend)(ctx, @selector(defaultDeviceSetWithError:), &err);
    if (!deviceSet) {
      return failStartup(err ? [err localizedDescription] : @"defaultDeviceSetWithError failed");
    }

    NSDictionary *devicesByUDID = ((id (*)(id, SEL))objc_msgSend)(deviceSet, @selector(devicesByUDID));
    NSUUID *uuid = [[NSUUID alloc] initWithUUIDString:udidString];
    id device = (uuid && [devicesByUDID isKindOfClass:[NSDictionary class]]) ? devicesByUDID[uuid] : nil;
    if (!device) {
      return failStartup([NSString stringWithFormat:@"Simulator %@ not found", udidString]);
    }

    if ([device respondsToSelector:@selector(state)]) {
      NSUInteger state = ((NSUInteger (*)(id, SEL))objc_msgSend)(device, @selector(state));
      if (state != kSimDeviceStateBooted) {
        return failStartup([NSString stringWithFormat:@"Simulator %@ is not booted (state=%lu)",
                                                      udidString, (unsigned long)state]);
      }
    }

    if (![device respondsToSelector:@selector(sendAccessibilityRequestAsync:completionQueue:completionHandler:)]) {
      return failStartup(@"SimDevice missing sendAccessibilityRequestAsync selector");
    }
    gDevice = device;

    probeScreenGeometry(device);

    /* Gate dtuhidd touch transport strictly to iOS 27+ runtimes (where backboardd's
     * SimHIDVirtualServiceManager disconnects legacy SimulatorHID services once
     * dtuhidd activates). Keep iOS <= 26.x strictly on the unmodified legacy
     * SimulatorKit IndigoHID path, and also fall back to legacy if dtuhidd fails. */
    int runtimeMajor = deviceRuntimeMajorVersion(device);
    BOOL hasDtuhidd = (runtimeMajor >= 27) && connectHidService(device);
    if (!hasDtuhidd) {
      void *skHandle = loadSimulatorKit(devDir);
      if (!skHandle) {
        return failStartup(@"Failed to load SimulatorKit.framework");
      }
      gMouseFn = (IndigoHIDMessageForMouseNSEventFn)dlsym(skHandle, "IndigoHIDMessageForMouseNSEvent");
      if (!gMouseFn) {
        return failStartup(@"IndigoHIDMessageForMouseNSEvent symbol unavailable");
      }
      gButtonFn = (IndigoHIDMessageForButtonFn)dlsym(skHandle, "IndigoHIDMessageForButton");
      gKeyFn = (IndigoHIDMessageForKeyboardArbitraryFn)dlsym(skHandle, "IndigoHIDMessageForKeyboardArbitrary");
      NSBundle *csBundle = [NSBundle bundleWithPath:@"/Library/Developer/PrivateFrameworks/CoreSimulator.framework"];
      NSString *csVersion = csBundle.infoDictionary[@"CFBundleVersion"] ?: @"0";
      gLegacyKeyboardIgnored = [csVersion compare:@"1155.4" options:NSNumericSearch] != NSOrderedAscending;

      /* Bind IndigoHID client once for the lifetime of the driver. */
      Class hidClientCls = objc_getClass("_TtC12SimulatorKit24SimDeviceLegacyHIDClient");
      if (!hidClientCls) hidClientCls = objc_getClass("SimulatorKit.SimDeviceLegacyHIDClient");
      if (!hidClientCls) hidClientCls = objc_getClass("SimDeviceLegacyHIDClient");
      if (!hidClientCls) {
        return failStartup(@"SimDeviceLegacyHIDClient class unavailable");
      }

      id allocObj = ((id (*)(id, SEL))objc_msgSend)((id)hidClientCls, @selector(alloc));
      id (*initWithDevice)(id, SEL, id, NSError **) = (void *)objc_msgSend;
      id hidClient = initWithDevice(allocObj, @selector(initWithDevice:error:), device, &err);
      if (!hidClient) {
        return failStartup([NSString stringWithFormat:@"SimDeviceLegacyHIDClient initWithDevice failed: %@",
                                                      err ? [err localizedDescription] : @"unknown error"]);
      }
      if (![hidClient respondsToSelector:@selector(sendWithMessage:freeWhenDone:completionQueue:completion:)]) {
        return failStartup(@"SimDeviceLegacyHIDClient missing sendWithMessage selector");
      }
      gHidClient = hidClient;
    }

    /* Bind framebuffer IO client once (and opportunistically cache its display descriptor). */
    if ([device respondsToSelector:@selector(io)]) {
      id io = ((id (*)(id, SEL))objc_msgSend)(device, @selector(io));
      if (io) {
        gIO = io;
        id desc = gDisplayDesc;
        IOSurfaceRef probeSurf = findActiveSurface(io, &desc);
        gDisplayDesc = desc;
        if (probeSurf) {
          size_t sw = IOSurfaceGetWidth(probeSurf);
          size_t sh = IOSurfaceGetHeight(probeSurf);
          if (sw > 0 && sh > 0) {
            gPixelW = (double)sw;
            gPixelH = (double)sh;
            double s = (gPointScale > 0.5) ? gPointScale : 3.0;
            gLogicalW = gPixelW / s;
            gLogicalH = gPixelH / s;
          }
          CFRelease(probeSurf);
        }
      }
    }

    gAxQueue = dispatch_queue_create("dev.mote.ios-driver.ax", DISPATCH_QUEUE_CONCURRENT);
    gHidQueue = dispatch_queue_create("dev.mote.ios-driver.hid", DISPATCH_QUEUE_SERIAL);
    initReusableParams();

    /* Startup ready line on stdout. */
    writeJsonObject(@{ @"ready": @YES, @"udid": udidString });

    char *line = NULL;
    size_t lineCap = 0;
    ssize_t lineLen = 0;

    while (!atomic_load(&gStop) && (lineLen = getline(&line, &lineCap, stdin)) > 0) {
      @autoreleasepool {
        while (lineLen > 0 && (line[lineLen - 1] == '\n' || line[lineLen - 1] == '\r')) {
          line[--lineLen] = '\0';
        }
        if (lineLen == 0) continue;

        NSData *data = [NSData dataWithBytesNoCopy:line length:(NSUInteger)lineLen freeWhenDone:NO];
        NSError *jsonErr = nil;
        id parsed = [NSJSONSerialization JSONObjectWithData:data options:0 error:&jsonErr];
        if (![parsed isKindOfClass:[NSDictionary class]]) {
          writeJsonObject(@{
            @"id": [NSNull null],
            @"ok": @NO,
            @"error": @"Invalid JSON command",
          });
          continue;
        }

        BOOL shouldQuit = NO;
        @try {
          shouldQuit = handleCommand((NSDictionary *)parsed);
        } @catch (NSException *ex) {
          writeJsonObject(@{
            @"id": normalizedRequestId(((NSDictionary *)parsed)[@"id"]),
            @"ok": @NO,
            @"error": [NSString stringWithFormat:@"Exception: %@",
                                                 ex.reason ?: ex.name ?: @"unknown"],
          });
        }
        if (shouldQuit) {
          if (gHidService) {
            xpc_connection_cancel(gHidService);
            gHidService = NULL;
          }
          free(line);
          return 0;
        }
      }
    }

    if (gHidService) {
      xpc_connection_cancel(gHidService);
      gHidService = NULL;
    }
    free(line);
  }
  return 0;
}
