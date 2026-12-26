/*
 * Zero-runner macOS CoreSimulator + AccessibilityPlatformTranslation iOS
 * Accessibility Tree dumper.
 *
 * Queries the live iOS simulator's accessibility hierarchy directly from the
 * host Mac via CoreSimulator.framework
 * (`SimDevice.sendAccessibilityRequestAsync:completionQueue:completionHandler:`)
 * and AccessibilityPlatformTranslation.framework (`AXPTranslatorRequest`,
 * `AXPTranslatorResponse`, `AXPTranslationObject`) — with zero
 * XCUITest installation or runner process.
 *
 * Usage:
 *   ios-ax-tree <simulator-udid>           # one-shot JSON dump to stdout
 *   ios-ax-tree <simulator-udid> --daemon  # persistent NDJSON mode (stdin -> stdout)
 *
 * Compile:
 *   clang -O3 -fobjc-arc -framework Foundation -framework CoreGraphics \
 *     -o /tmp/ios-ax-tree apps/cli/internal/daemon/native/ios-ax-tree.m
 */

#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>
#import <objc/runtime.h>
#import <objc/message.h>
#import <os/lock.h>
#import <dlfcn.h>
#import <libproc.h>
#import <mach/mach_time.h>
#import <math.h>
#import <signal.h>
#import <stdatomic.h>
#import <stdio.h>
#import <stdlib.h>
#import <string.h>
#import <unistd.h>

/* AXPTranslatorRequest.requestType values verified against AccessibilityPlatformTranslation */
enum {
  kAXPRequestApplicationObject = 1,
  kAXPRequestAttribute = 2,
  kAXPRequestFrontMostApp = 4,
  kAXPRequestMultipleAttributes = 5,
  kAXPRequestHitTest = 6,
};

/* AXPAttributeType values verified against AXPMacPlatformElement._macAttributeTypeForAXPAttribute: */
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

/* SimDevice.state == 3 is Booted */
enum {
  kSimDeviceStateBooted = 3,
};

static const int kMaxDepth = 64;
static const int kMaxNodes = 2500;
static const int kMaxConcurrentRPCs = 32;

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

/* Official AXRole mapping extracted from AXPMacPlatformElement (macOS AccessibilityPlatformTranslation) */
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

/* Official AXSubrole mapping extracted from AXPMacPlatformElement */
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

static BOOL isSpringBoardPid(int pid) {
  if (pid <= 0) return NO;
  char pathBuf[PROC_PIDPATHINFO_MAXSIZE];
  pathBuf[0] = '\0';
  int len = proc_pidpath(pid, pathBuf, sizeof(pathBuf));
  if (len <= 0) return NO;
  return strstr(pathBuf, "/SpringBoard.app/SpringBoard") != NULL;
}

static void writeJsonObject(NSDictionary *payload) {
  NSError *err = nil;
  NSData *json = [NSJSONSerialization dataWithJSONObject:payload options:0 error:&err];
  if (json) {
    fwrite(json.bytes, 1, json.length, stdout);
    fputc('\n', stdout);
  } else {
    fputs("{\"ok\":false,\"elapsedMs\":0,\"error\":\"JSON serialization failed\"}\n", stdout);
  }
  fflush(stdout);
}

static void writeErrorJson(double startMs, NSString *message) {
  writeJsonObject(@{
    @"ok": @NO,
    @"elapsedMs": @(round2(nowMs() - startMs)),
    @"error": message ?: @"Unknown error",
  });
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
    /* Fast check: if first char is non-whitespace, string cannot be all-whitespace */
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
  /* Both CGRect and NSRect have identical layout on 64-bit macOS */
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

/*
 * Decides whether a non-root node could have child accessibility elements.
 *
 * Profiling shows `kAXPAttrChildren` is ~50x slower than leaf attributes on
 * iOS (~1-11ms vs ~0.18ms per RPC). Under UIAccessibility, atomic elements
 * (`isAccessibilityElement == YES`, kAXPAttrIsElement == 1) with non-container
 * roles never expose child accessibility elements. Containers always recurse
 * (even labeled Tab Bar/Toolbar groups and zero-size wrappers) so React Native
 * tab descendants and AXWebArea content are not pruned.
 */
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

  /* Atomic UIAccessibility leaf elements (AXButton, AXStaticText, AXTextField, etc.) */
  id isElObj = attrs[@(kAXPAttrIsElement)];
  if ([isElObj isKindOfClass:[NSNumber class]] && [(NSNumber *)isElObj boolValue]) {
    return NO;
  }

  /* Non-atomic element (e.g. generic container): traverse only if it has non-zero bounds */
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

typedef struct {
  NSDictionary *rootAttrParams;
  NSDictionary *leafAttrParams;
  NSDictionary *childrenOnlyParams;
  NSDictionary *display0Params;
} AXReusableParams;

static AXReusableParams makeReusableParams(void) {
  AXReusableParams p;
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
  p.rootAttrParams = @{ @"attributes": rootAttrs };
  p.leafAttrParams = @{ @"attributes": leafAttrs };
  p.childrenOnlyParams = @{
    @"attributes": @[ @(kAXPAttrChildren), @(kAXPAttrChildrenInNavigationOrder) ]
  };
  p.display0Params = @{ @"displayId": @0 };
  return p;
}

static id fetchRootTranslationObject(id device,
                                     dispatch_queue_t queue,
                                     Class reqCls,
                                     Class objCls,
                                     NSDictionary *display0Params,
                                     NSString **outError) {
  BOOL timedOut = NO;

  /*
   * Try FrontMostApp (no params first — works for both foreground apps and
   * SpringBoard; then explicit displayId=0). Retry once after a brief backoff
   * in case iOS accessibilityd is still waking up on a fresh XPC connection.
   */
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

  /* Final fallback: System/Application object */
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

/*
 * Pipelined concurrent tree walker: fetches lightweight leaf attributes first
 * (skipping expensive `kAXPAttrChildren` on atomic leaves & zero-size
 * containers), and immediately dispatches child subtrees as soon as a
 * container responds without level-by-level barrier stalls.
 */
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
    if (_inFlight < kMaxConcurrentRPCs) {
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
  if (nextDepth >= kMaxDepth) return;

  os_unfair_lock_lock(&_lock);
  for (id childObj in childObjs) {
    if (_totalNodes >= kMaxNodes) break;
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
      BOOL needsKids = (node.depth + 1 < kMaxDepth) && (isRemote || shouldFetchChildrenForNode(attrs));
      os_unfair_lock_lock(&self->_lock);
      self->_inFlight--;
      if (needsKids && self->_totalNodes < kMaxNodes) {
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

static NSDictionary *captureAXTree(id device,
                                   dispatch_queue_t queue,
                                   Class reqCls,
                                   Class objCls,
                                   const AXReusableParams *params,
                                   double startMs) {
  NSString *rootErr = nil;
  id rootObj = fetchRootTranslationObject(device, queue, reqCls, objCls, params->display0Params, &rootErr);
  if (!rootObj) {
    return @{
      @"ok": @NO,
      @"elapsedMs": @(round2(nowMs() - startMs)),
      @"error": rootErr ?: @"No accessibility root",
    };
  }

  AXTreeNode *rootNode = [[AXTreeNode alloc] initWithTranslationObject:rootObj depth:0];
  NSDictionary *rootAttrs = fetchNodeAttributesSync(device, queue, reqCls, rootObj, params->rootAttrParams, 5.0);

  /*
   * First contact with a freshly launched iOS app wakes up UIKit's AX server
   * asynchronously and can briefly return empty children. Re-query root +
   * attributes once after a brief backoff if empty.
   */
  NSArray *rootKids = [rootAttrs[@(kAXPAttrChildren)] isKindOfClass:[NSArray class]]
    ? rootAttrs[@(kAXPAttrChildren)] : nil;
  if (rootKids.count == 0 && [rootAttrs[@(kAXPAttrChildrenInNavigationOrder)] isKindOfClass:[NSArray class]]) {
    rootKids = rootAttrs[@(kAXPAttrChildrenInNavigationOrder)];
  }
  if (!rootAttrs || rootKids.count == 0) {
    usleep(200000);
    id retryRoot = fetchRootTranslationObject(device, queue, reqCls, objCls, params->display0Params, NULL);
    if (retryRoot) {
      rootObj = retryRoot;
      rootNode.translationObject = retryRoot;
    }
    NSDictionary *retryAttrs = fetchNodeAttributesSync(device, queue, reqCls, rootObj, params->rootAttrParams, 4.0);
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

  AXTreeWalker *walker = [[AXTreeWalker alloc] initWithDevice:device
                                                        queue:queue
                                                       reqCls:reqCls
                                               leafAttrParams:params->leafAttrParams
                                           childrenOnlyParams:params->childrenOnlyParams];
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
    @"elapsedMs": @(round2(nowMs() - startMs)),
    @"elements": elements,
  };
}

int main(int argc, char **argv) {
  @autoreleasepool {
    double procStartMs = nowMs();

    if (argc < 2) {
      fprintf(stderr, "Usage: ios-ax-tree <simulator-udid> [--daemon]\n");
      return 2;
    }

    NSString *udidString = [NSString stringWithUTF8String:argv[1]];
    BOOL daemonMode = (argc >= 3 && strcmp(argv[2], "--daemon") == 0);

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
      writeErrorJson(procStartMs, @"Failed to load CoreSimulator.framework");
      return 1;
    }

    void *axpHandle = dlopen(
      "/System/Library/PrivateFrameworks/AccessibilityPlatformTranslation.framework/AccessibilityPlatformTranslation",
      RTLD_NOW
    );
    if (!axpHandle) {
      writeErrorJson(procStartMs, @"Failed to load AccessibilityPlatformTranslation.framework");
      return 1;
    }

    Class ctxCls = objc_getClass("SimServiceContext");
    Class reqCls = objc_getClass("AXPTranslatorRequest");
    Class objCls = objc_getClass("AXPTranslationObject");
    if (!ctxCls || !reqCls || !objCls) {
      writeErrorJson(procStartMs, @"Required CoreSimulator or AXP classes unavailable");
      return 1;
    }

    NSError *err = nil;
    id ctx = ((id (*)(id, SEL, id, NSError **))objc_msgSend)(
      ctxCls, @selector(sharedServiceContextForDeveloperDir:error:), devDir, &err
    );
    if (!ctx) {
      writeErrorJson(procStartMs, err ? [err localizedDescription] : @"SimServiceContext init failed");
      return 1;
    }

    id deviceSet = ((id (*)(id, SEL, NSError **))objc_msgSend)(ctx, @selector(defaultDeviceSetWithError:), &err);
    if (!deviceSet) {
      writeErrorJson(procStartMs, err ? [err localizedDescription] : @"defaultDeviceSetWithError failed");
      return 1;
    }

    NSDictionary *devicesByUDID = ((id (*)(id, SEL))objc_msgSend)(deviceSet, @selector(devicesByUDID));
    NSUUID *uuid = [[NSUUID alloc] initWithUUIDString:udidString];
    id device = uuid ? devicesByUDID[uuid] : nil;
    if (!device) {
      writeErrorJson(procStartMs, [NSString stringWithFormat:@"Simulator %@ not found", udidString]);
      return 1;
    }

    if ([device respondsToSelector:@selector(state)]) {
      NSUInteger state = ((NSUInteger (*)(id, SEL))objc_msgSend)(device, @selector(state));
      if (state != kSimDeviceStateBooted) {
        writeErrorJson(procStartMs, [NSString stringWithFormat:@"Simulator %@ is not booted (state=%lu)",
                                     udidString, (unsigned long)state]);
        return 1;
      }
    }

    if (![device respondsToSelector:@selector(sendAccessibilityRequestAsync:completionQueue:completionHandler:)]) {
      writeErrorJson(procStartMs, @"SimDevice missing sendAccessibilityRequestAsync selector");
      return 1;
    }

    dispatch_queue_t axQueue = dispatch_queue_create("dev.mote.ios-ax-tree", DISPATCH_QUEUE_CONCURRENT);
    AXReusableParams reusableParams = makeReusableParams();

    if (!daemonMode) {
      NSDictionary *result = captureAXTree(device, axQueue, reqCls, objCls, &reusableParams, procStartMs);
      writeJsonObject(result);
      return [result[@"ok"] boolValue] ? 0 : 1;
    }

    /* Persistent NDJSON daemon mode: read one line per query, emit one JSON line per response */
    fprintf(stderr, "ready\n");
    fflush(stderr);

    char lineBuf[1024];
    while (!atomic_load(&gStop) && fgets(lineBuf, sizeof(lineBuf), stdin) != NULL) {
      @autoreleasepool {
        double reqStartMs = nowMs();
        NSDictionary *result = captureAXTree(device, axQueue, reqCls, objCls, &reusableParams, reqStartMs);
        writeJsonObject(result);
      }
    }
    return 0;
  }
}
