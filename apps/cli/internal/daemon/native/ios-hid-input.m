/*
 * Persistent low-latency macOS CoreSimulator + SimulatorKit IndigoHID injector.
 *
 * Usage:
 *   ios-hid-input <simulator-udid>
 *
 * Reads NDJSON commands from stdin and writes NDJSON responses to stdout
 * (omitted when `"noreply":true` for fire-and-forget streaming input):
 *   {"type":"touch","phase":"down"|"move"|"up","x":0.5,"y":0.5,"edge":0..4,"noreply":true}
 *   {"type":"multitouch","phase":"down"|"move"|"up","x1":0.3,"y1":0.5,"x2":0.7,"y2":0.5,"noreply":true}
 *   {"type":"scroll","dx":0.0,"dy":0.08,"x":0.5,"y":0.5,"noreply":true}
 *   {"type":"button","name":"home"|"app_switcher"|"lock"}
 *   {"type":"key","code":40,"phase":"down"|"up"}
 *
 * Emits "ready\n" on stderr once the IndigoHID client is attached to the device.
 */

#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>
#import <objc/runtime.h>
#import <objc/message.h>
#import <dlfcn.h>
#import <mach/mach.h>
#import <math.h>
#import <signal.h>
#import <stdatomic.h>
#import <stdio.h>
#import <stdlib.h>
#import <string.h>
#import <unistd.h>
#import <xpc/xpc.h>

static _Atomic int gStop = 0;

static void handleTermSignal(int sig) {
  (void)sig;
  atomic_store(&gStop, 1);
}

/* NSEventType constants (avoid linking AppKit).
 * Note: IndigoHIDMessageForMouseNSEvent rejects LeftMouseDragged (6) by returning NULL;
 * both touch-down and touch-move MUST pass LeftMouseDown (1). */
enum {
  kNSEventTypeLeftMouseDown = 1,
  kNSEventTypeLeftMouseUp = 2,
};

enum {
  kTouchPhaseDown = 0,
  kTouchPhaseMove = 1,
  kTouchPhaseUp = 2,
};

/* CoreDevice.DigitizerEventType raw values (dtuhidd IndigoDigitizerEvent). */
enum {
  kDigitizerEventStart = 0,
  kDigitizerEventPosition = 1,
  kDigitizerEventEnd = 2,
};

/* CoreDevice.DigitizerTarget raw values. */
enum {
  kDigitizerTargetMainScreen = 0,
};

/* USB HID Consumer Page (0x0C) usage codes for dtuhidd IndigoButtonEvent. */
enum {
  kHidUsagePageConsumer = 0x0C,
  kHidUsageConsumerPower = 0x30,
  kHidUsageConsumerMenu = 0x40,
};

/* IndigoHID constants verified against iOS backboardd known targets */
enum {
  kIndigoHIDTargetTouch = 0x32,    /* 50: iOS primary touchscreen */
  kIndigoHIDTargetHardware = 0x33, /* 51: iOS hardware buttons */
};

enum {
  kIndigoButtonHome = 0,
  kIndigoButtonLock = 1,
};

enum {
  kIndigoButtonOpDown = 1,
  kIndigoButtonOpUp = 2,
};

typedef void *(*IndigoHIDMessageForMouseNSEventFn)(
  CGPoint *point0,
  CGPoint *point1,
  uint32_t target,
  NSUInteger eventType,
  CGSize screenSize,
  uint32_t edge
);

typedef void *(*IndigoHIDMessageForButtonFn)(
  uint32_t buttonKeyCode,
  uint32_t op,
  uint32_t target
);

typedef void *(*IndigoHIDMessageForKeyboardArbitraryFn)(
  uint32_t keyCode,
  uint32_t op
);

typedef xpc_object_t (*EndpointFromPortFn)(mach_port_t port, uint64_t unknown1, uint64_t unknown2);
typedef void (*EnableSimToHostFn)(xpc_connection_t connection);

/*
 * On Xcode 27+ / iOS 27+, CoreSimulator injects dtuhidd into the simulator and
 * backboardd's SimHIDVirtualServiceManager disconnects all legacy SimulatorHID
 * virtual services (touchscreen, buttons, keyboard) as soon as dtuhidd activates.
 * Connecting to com.apple.coredevice.feature.remote.hid.digitizer routes touch,
 * multitouch, hardware buttons, and keyboard through dtuhidd's IndigoHIDServer.
 * On Xcode 26.x / hosts without dtuhidd, lookup fails cleanly and we fall back
 * to SimulatorKit's SimDeviceLegacyHIDClient.
 */
static const char *kHidServiceName = "com.apple.coredevice.feature.remote.hid.digitizer";
static xpc_connection_t gHidService = NULL;
static _Atomic int gHidServiceBroken = 0;
static BOOL gUseDtuhiddInput = NO;
static BOOL gLegacyKeyboardIgnored = NO;
static id gDevice = nil;
static BOOL gHardwareKeyboardEnabled = NO;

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

/* Scroll-drag state (accessed exclusively on gHidQueue). */
static const double kScrollEdgeMargin = 0.08;
static const int64_t kScrollIdleMs = 100;
static BOOL gScrollDragActive = NO;
static double gScrollFingerX = 0.5;
static double gScrollFingerY = 0.5;
static double gScrollAnchorX = 0.5;
static double gScrollAnchorY = 0.5;
static uint64_t gScrollGen = 0;

static void ensureHardwareKeyboardEnabled(void) {
  if (gHardwareKeyboardEnabled || !gDevice) return;
  gHardwareKeyboardEnabled = YES;
  if ([gDevice respondsToSelector:@selector(setHardwareKeyboardEnabled:keyboardType:error:)]) {
    BOOL (*setHardwareKeyboard)(id, SEL, BOOL, unsigned char, NSError **) = (void *)objc_msgSend;
    setHardwareKeyboard(gDevice, @selector(setHardwareKeyboardEnabled:keyboardType:error:), YES, 0, NULL);
  }
}

static xpc_object_t makeBarrierMessage(void) {
  xpc_object_t message = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_bool(message, "isBarrier", true);
  xpc_dictionary_set_string(message, "featureIdentifier", kHidServiceName);
  return message;
}

static xpc_object_t makeKeyboardMessage(uint32_t usage, uint32_t state) {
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

static xpc_object_t makeButtonMessage(uint16_t usagePage, uint16_t usageCode, uint32_t state) {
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

static xpc_object_t makeDigitizerMessage(double x1, double y1,
                                         BOOL hasSecondPoint, double x2, double y2,
                                         uint64_t eventType, uint32_t edge) {
  xpc_object_t pt1 = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_double(pt1, "x", x1);
  xpc_dictionary_set_double(pt1, "y", y1);

  xpc_object_t payload = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_value(payload, "pointOne", pt1);
  if (hasSecondPoint) {
    xpc_object_t pt2 = xpc_dictionary_create(NULL, NULL, 0);
    xpc_dictionary_set_double(pt2, "x", x2);
    xpc_dictionary_set_double(pt2, "y", y2);
    xpc_dictionary_set_value(payload, "pointTwo", pt2);
  }
  xpc_dictionary_set_uint64(payload, "eventType", eventType);
  xpc_dictionary_set_uint64(payload, "edge", edge);
  xpc_dictionary_set_uint64(payload, "target", kDigitizerTargetMainScreen);

  xpc_object_t message = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_string(message, "messageType", "IndigoDigitizerEvent");
  xpc_dictionary_set_bool(message, "isBarrier", false);
  xpc_dictionary_set_string(message, "featureIdentifier", kHidServiceName);
  xpc_dictionary_set_value(message, "payload", payload);
  return message;
}

static BOOL hidServiceBarrier(xpc_connection_t connection, int timeoutMs, NSString **outError) {
  dispatch_semaphore_t replied = dispatch_semaphore_create(0);
  __block BOOL failed = NO;
  xpc_connection_send_message_with_reply(
    connection,
    makeBarrierMessage(),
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
  if (![(id)device respondsToSelector:@selector(lookup:error:)]) return NO;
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
    if (hidServiceBarrier(connection, 3000, NULL)) {
      atomic_store(&gHidServiceBroken, 0);
      gHidService = connection;
      return YES;
    }
    xpc_connection_cancel(connection);
    if (attempt < 3) sleep(1);
  }
  return NO;
}

/* Reconnects dtuhidd if the XPC peer dropped (e.g. dtuhidd pressured exit or backboardd restart). */
static BOOL ensureHidService(void) {
  if (!gHidService) return NO;
  if (!atomic_load(&gHidServiceBroken)) return YES;
  xpc_connection_cancel(gHidService);
  gHidService = NULL;
  atomic_store(&gHidServiceBroken, 0);
  return connectHidService(gDevice);
}

static BOOL sendXpcKey(uint32_t usage, uint32_t state) {
  if (!ensureHidService()) return NO;
  xpc_connection_send_message(gHidService, makeKeyboardMessage(usage, state));
  return YES;
}

static uint64_t digitizerEventTypeForPhase(int phase) {
  switch (phase) {
    case kTouchPhaseDown: return kDigitizerEventStart;
    case kTouchPhaseMove: return kDigitizerEventPosition;
    default:              return kDigitizerEventEnd;
  }
}

static NSUInteger legacyEventTypeForPhase(int phase) {
  return (phase == kTouchPhaseUp) ? kNSEventTypeLeftMouseUp : kNSEventTypeLeftMouseDown;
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

static void writeJsonResponse(BOOL ok, NSString *errorMessage) {
  if (ok) {
    fputs("{\"ok\":true}\n", stdout);
  } else {
    NSDictionary *payload = @{
      @"ok": @NO,
      @"error": errorMessage ?: @"HID error",
    };
    NSData *json = [NSJSONSerialization dataWithJSONObject:payload options:0 error:nil];
    if (json) {
      fwrite(json.bytes, 1, json.length, stdout);
      fputc('\n', stdout);
    } else {
      fputs("{\"ok\":false,\"error\":\"HID error\"}\n", stdout);
    }
  }
  fflush(stdout);
}

/* Fire-and-forget IndigoHID send (zero semaphore round-trip per touch/move). */
static void sendIndigoMessageAsync(id hidClient, dispatch_queue_t completionQueue, void *message) {
  if (!message) return;
  static void (^sharedCompletion)(NSError *) = nil;
  static dispatch_once_t onceToken;
  dispatch_once(&onceToken, ^{
    sharedCompletion = ^(__unused NSError *error) {};
  });
  SEL sendSel = @selector(sendWithMessage:freeWhenDone:completionQueue:completion:);
  void (*msgSend)(id, SEL, void *, BOOL, dispatch_queue_t, void (^)(NSError *)) = (void *)objc_msgSend;
  msgSend(hidClient, sendSel, message, YES, completionQueue, sharedCompletion);
}

static BOOL sendIndigoMessageSync(id hidClient, dispatch_queue_t completionQueue, void *message, NSString **outError) {
  if (!message) return YES;

  dispatch_semaphore_t sem = dispatch_semaphore_create(0);
  __block NSError *sendError = nil;

  void (^completion)(NSError *) = ^(NSError *error) {
    sendError = error;
    dispatch_semaphore_signal(sem);
  };

  SEL sendSel = @selector(sendWithMessage:freeWhenDone:completionQueue:completion:);
  void (*msgSend)(id, SEL, void *, BOOL, dispatch_queue_t, void (^)(NSError *)) = (void *)objc_msgSend;
  msgSend(hidClient, sendSel, message, YES, completionQueue, completion);

  long timedOut = dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(2 * NSEC_PER_SEC)));
  if (timedOut != 0) {
    if (outError) *outError = @"IndigoHID send timed out";
    return NO;
  }
  if (sendError) {
    if (outError) *outError = [sendError localizedDescription] ?: @"IndigoHID send failed";
    return NO;
  }
  return YES;
}

static double clamp01(double v) {
  if (!isfinite(v)) return 0.5;
  if (v < 0.0) return 0.0;
  if (v > 1.0) return 1.0;
  return v;
}

static double clampScrollFinger(double v) {
  if (!isfinite(v)) return 0.5;
  if (v < kScrollEdgeMargin) return kScrollEdgeMargin;
  if (v > 1.0 - kScrollEdgeMargin) return 1.0 - kScrollEdgeMargin;
  return v;
}

static uint32_t resolveTouchTarget(id device) {
  (void)device;
  return kIndigoHIDTargetTouch;
}

static void sendTouchAsync(id hidClient,
                           dispatch_queue_t completionQueue,
                           IndigoHIDMessageForMouseNSEventFn mouseFn,
                           uint32_t touchTarget,
                           double nx,
                           double ny,
                           int phase,
                           uint32_t edge) {
  double cx = clamp01(nx);
  double cy = clamp01(ny);
  if (gUseDtuhiddInput && ensureHidService()) {
    xpc_connection_send_message(
      gHidService,
      makeDigitizerMessage(cx, cy, NO, 0.0, 0.0, digitizerEventTypeForPhase(phase), edge)
    );
    return;
  }
  if (!hidClient || !mouseFn) return;
  CGPoint pt = CGPointMake(cx, cy);
  CGSize unitSize = CGSizeMake(1.0, 1.0);
  void *msg = mouseFn(&pt, NULL, touchTarget, legacyEventTypeForPhase(phase), unitSize, edge);
  if (msg) {
    sendIndigoMessageAsync(hidClient, completionQueue, msg);
  }
}

static void sendMultiTouchAsync(id hidClient,
                                dispatch_queue_t completionQueue,
                                IndigoHIDMessageForMouseNSEventFn mouseFn,
                                uint32_t touchTarget,
                                double x1, double y1,
                                double x2, double y2,
                                int phase) {
  double cx1 = clamp01(x1), cy1 = clamp01(y1);
  double cx2 = clamp01(x2), cy2 = clamp01(y2);
  if (gUseDtuhiddInput && ensureHidService()) {
    xpc_connection_send_message(
      gHidService,
      makeDigitizerMessage(cx1, cy1, YES, cx2, cy2, digitizerEventTypeForPhase(phase), 0)
    );
    return;
  }
  if (!hidClient || !mouseFn) return;
  CGPoint pt1 = CGPointMake(cx1, cy1);
  CGPoint pt2 = CGPointMake(cx2, cy2);
  CGSize unitSize = CGSizeMake(1.0, 1.0);
  void *msg = mouseFn(&pt1, &pt2, touchTarget, legacyEventTypeForPhase(phase), unitSize, 0);
  if (msg) {
    sendIndigoMessageAsync(hidClient, completionQueue, msg);
  }
}

static void endScrollDragIfActive(id hidClient,
                                  dispatch_queue_t completionQueue,
                                  IndigoHIDMessageForMouseNSEventFn mouseFn,
                                  uint32_t touchTarget) {
  if (!gScrollDragActive) return;
  gScrollGen++;
  gScrollDragActive = NO;
  sendTouchAsync(hidClient, completionQueue, mouseFn, touchTarget, gScrollFingerX, gScrollFingerY, kTouchPhaseUp, 0);
}

static void handleScrollOnQueue(id hidClient,
                                dispatch_queue_t hidQueue,
                                dispatch_queue_t completionQueue,
                                IndigoHIDMessageForMouseNSEventFn mouseFn,
                                uint32_t touchTarget,
                                double dx, double dy,
                                double anchorX, double anchorY) {
  if (!isfinite(dx) || !isfinite(dy) || (dx == 0.0 && dy == 0.0)) return;
  /* Finger moves opposite to content: scrolling content down = swipe finger up. */
  double stepX = -dx;
  double stepY = -dy;
  double aX = clampScrollFinger(anchorX);
  double aY = clampScrollFinger(anchorY);

  if (!gScrollDragActive) {
    gScrollAnchorX = aX;
    gScrollAnchorY = aY;
    gScrollFingerX = aX;
    gScrollFingerY = aY;
    sendTouchAsync(hidClient, completionQueue, mouseFn, touchTarget, gScrollFingerX, gScrollFingerY, kTouchPhaseDown, 0);
    usleep(8000);
    gScrollDragActive = YES;
  }

  double nextX = gScrollFingerX + stepX;
  double nextY = gScrollFingerY + stepY;

  /* Near an edge: lift, re-anchor under the cursor, and continue seamlessly. */
  if (nextX <= kScrollEdgeMargin || nextX >= 1.0 - kScrollEdgeMargin ||
      nextY <= kScrollEdgeMargin || nextY >= 1.0 - kScrollEdgeMargin) {
    sendTouchAsync(hidClient, completionQueue, mouseFn, touchTarget, gScrollFingerX, gScrollFingerY, kTouchPhaseUp, 0);
    gScrollFingerX = gScrollAnchorX;
    gScrollFingerY = gScrollAnchorY;
    sendTouchAsync(hidClient, completionQueue, mouseFn, touchTarget, gScrollFingerX, gScrollFingerY, kTouchPhaseDown, 0);
    usleep(8000);
    nextX = gScrollFingerX + stepX;
    nextY = gScrollFingerY + stepY;
  }

  gScrollFingerX = clampScrollFinger(nextX);
  gScrollFingerY = clampScrollFinger(nextY);
  sendTouchAsync(hidClient, completionQueue, mouseFn, touchTarget, gScrollFingerX, gScrollFingerY, kTouchPhaseMove, 0);

  uint64_t gen = ++gScrollGen;
  dispatch_after(dispatch_time(DISPATCH_TIME_NOW, kScrollIdleMs * NSEC_PER_MSEC), hidQueue, ^{
    if (atomic_load(&gStop) || gScrollGen != gen || !gScrollDragActive) return;
    gScrollDragActive = NO;
    sendTouchAsync(hidClient, completionQueue, mouseFn, touchTarget, gScrollFingerX, gScrollFingerY, kTouchPhaseUp, 0);
  });
}

static BOOL sendButtonPress(id hidClient,
                            dispatch_queue_t queue,
                            IndigoHIDMessageForButtonFn buttonFn,
                            uint32_t buttonCode,
                            useconds_t holdUs,
                            NSString **outError) {
  if (gUseDtuhiddInput && ensureHidService()) {
    uint16_t usageCode = (buttonCode == kIndigoButtonLock) ? kHidUsageConsumerPower : kHidUsageConsumerMenu;
    xpc_connection_send_message(gHidService, makeButtonMessage(kHidUsagePageConsumer, usageCode, kIndigoButtonOpDown));
    if (holdUs > 0) usleep(holdUs);
    xpc_connection_send_message(gHidService, makeButtonMessage(kHidUsagePageConsumer, usageCode, kIndigoButtonOpUp));
    return hidServiceBarrier(gHidService, 2000, outError);
  }
  if (!hidClient || !buttonFn) {
    if (outError) *outError = @"Hardware button HID unavailable";
    return NO;
  }
  void *downMsg = buttonFn(buttonCode, kIndigoButtonOpDown, kIndigoHIDTargetHardware);
  if (!sendIndigoMessageSync(hidClient, queue, downMsg, outError)) return NO;
  if (holdUs > 0) usleep(holdUs);
  void *upMsg = buttonFn(buttonCode, kIndigoButtonOpUp, kIndigoHIDTargetHardware);
  return sendIndigoMessageSync(hidClient, queue, upMsg, outError);
}

static BOOL sendAppSwitcher(id hidClient,
                            dispatch_queue_t queue,
                            IndigoHIDMessageForButtonFn buttonFn,
                            NSString **outError) {
  if (!sendButtonPress(hidClient, queue, buttonFn, kIndigoButtonHome, 35000, outError)) return NO;
  usleep(55000);
  return sendButtonPress(hidClient, queue, buttonFn, kIndigoButtonHome, 35000, outError);
}

static int parseTouchPhase(NSString *phase) {
  if ([phase isEqualToString:@"down"]) return kTouchPhaseDown;
  if ([phase isEqualToString:@"move"]) return kTouchPhaseMove;
  if ([phase isEqualToString:@"up"])   return kTouchPhaseUp;
  return -1;
}

int main(int argc, char **argv) {
  @autoreleasepool {
    if (argc < 2) {
      fprintf(stderr, "Usage: ios-hid-input <udid>\n");
      return 2;
    }

    NSString *udidString = [NSString stringWithUTF8String:argv[1]];

    signal(SIGPIPE, SIG_IGN);
    signal(SIGTERM, handleTermSignal);
    signal(SIGINT, handleTermSignal);

    void *csHandle = dlopen("/Library/Developer/PrivateFrameworks/CoreSimulator.framework/CoreSimulator", RTLD_NOW);
    if (!csHandle) {
      fprintf(stderr, "Failed to load CoreSimulator.framework: %s\n", dlerror());
      return 1;
    }

    NSString *devDir = resolveDeveloperDir();

    Class ctxCls = objc_getClass("SimServiceContext");
    if (!ctxCls) {
      fprintf(stderr, "SimServiceContext class unavailable\n");
      return 1;
    }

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
    gDevice = device;

    /* On iOS 27+, backboardd's SimHIDVirtualServiceManager disconnects all legacy
     * SimulatorHID services once dtuhidd activates, so route touch, multitouch,
     * buttons, and keyboard through CoreDevice dtuhidd.
     * On iOS < 27 (e.g. iOS 26.x), keep the exact legacy IndigoHID path untouched
     * for touch/buttons and only use dtuhidd for keyboard when present (c927e1bc). */
    int runtimeMajor = deviceRuntimeMajorVersion(device);
    BOOL hasDtuhidd = connectHidService(device);
    gUseDtuhiddInput = (runtimeMajor >= 27 && hasDtuhidd);

    IndigoHIDMessageForMouseNSEventFn mouseFn = NULL;
    IndigoHIDMessageForButtonFn buttonFn = NULL;
    IndigoHIDMessageForKeyboardArbitraryFn keyFn = NULL;
    id hidClient = nil;

    if (!gUseDtuhiddInput) {
      void *skHandle = loadSimulatorKit(devDir);
      if (!skHandle) {
        fprintf(stderr, "Failed to load SimulatorKit.framework: %s\n", dlerror());
        return 1;
      }

      mouseFn = (IndigoHIDMessageForMouseNSEventFn)dlsym(skHandle, "IndigoHIDMessageForMouseNSEvent");
      buttonFn = (IndigoHIDMessageForButtonFn)dlsym(skHandle, "IndigoHIDMessageForButton");
      keyFn = (IndigoHIDMessageForKeyboardArbitraryFn)dlsym(skHandle, "IndigoHIDMessageForKeyboardArbitrary");

      if (!mouseFn || !buttonFn) {
        fprintf(stderr, "Required IndigoHID symbols unavailable (mouse=%p button=%p)\n", mouseFn, buttonFn);
        return 1;
      }

      Class hidClientCls = objc_getClass("_TtC12SimulatorKit24SimDeviceLegacyHIDClient");
      if (!hidClientCls) hidClientCls = objc_getClass("SimulatorKit.SimDeviceLegacyHIDClient");
      if (!hidClientCls) hidClientCls = objc_getClass("SimDeviceLegacyHIDClient");
      if (!hidClientCls) {
        fprintf(stderr, "SimDeviceLegacyHIDClient class unavailable\n");
        return 1;
      }

      id allocObj = ((id (*)(id, SEL))objc_msgSend)((id)hidClientCls, @selector(alloc));
      id (*initWithDevice)(id, SEL, id, NSError **) = (void *)objc_msgSend;
      hidClient = initWithDevice(allocObj, @selector(initWithDevice:error:), device, &err);
      if (!hidClient) {
        fprintf(stderr, "SimDeviceLegacyHIDClient initWithDevice failed: %s\n",
                err ? [[err localizedDescription] UTF8String] : "unknown error");
        return 1;
      }

      if (![hidClient respondsToSelector:@selector(sendWithMessage:freeWhenDone:completionQueue:completion:)]) {
        fprintf(stderr, "SimDeviceLegacyHIDClient missing sendWithMessage selector\n");
        return 1;
      }

      if (!hasDtuhidd) {
        NSBundle *csBundle = [NSBundle bundleWithPath:@"/Library/Developer/PrivateFrameworks/CoreSimulator.framework"];
        NSString *csVersion = csBundle.infoDictionary[@"CFBundleVersion"] ?: @"0";
        gLegacyKeyboardIgnored = [csVersion compare:@"1155.4" options:NSNumericSearch] != NSOrderedAscending;
      }
    }

    dispatch_queue_attr_t hiAttr = dispatch_queue_attr_make_with_qos_class(DISPATCH_QUEUE_SERIAL, QOS_CLASS_USER_INTERACTIVE, 0);
    dispatch_queue_t hidQueue = dispatch_queue_create("dev.mote.ios-hid-input.exec", hiAttr);
    dispatch_queue_t completionQueue = dispatch_queue_create("dev.mote.ios-hid-input.done", hiAttr);
    uint32_t touchTarget = resolveTouchTarget(device);

    fprintf(stderr, "ready transport=%s runtimeMajor=%d target=0x%x keyboard=%s\n",
            gUseDtuhiddInput ? "dtuhidd" : "legacy",
            runtimeMajor,
            touchTarget,
            hasDtuhidd ? "dtuhidd" : (gLegacyKeyboardIgnored ? "none" : "hid"));
    fflush(stderr);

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
        id obj = [NSJSONSerialization JSONObjectWithData:data options:0 error:&jsonErr];
        if (![obj isKindOfClass:[NSDictionary class]]) {
          writeJsonResponse(NO, @"Invalid JSON command");
          continue;
        }

        NSDictionary *cmd = (NSDictionary *)obj;
        NSString *type = [cmd[@"type"] isKindOfClass:[NSString class]] ? cmd[@"type"] : nil;
        BOOL noReply = [cmd[@"noreply"] isKindOfClass:[NSNumber class]] && [cmd[@"noreply"] boolValue];

        if ([type isEqualToString:@"touch"]) {
          NSString *phaseStr = [cmd[@"phase"] isKindOfClass:[NSString class]] ? cmd[@"phase"] : nil;
          NSNumber *xNum = [cmd[@"x"] isKindOfClass:[NSNumber class]] ? cmd[@"x"] : nil;
          NSNumber *yNum = [cmd[@"y"] isKindOfClass:[NSNumber class]] ? cmd[@"y"] : nil;
          if (!phaseStr || !xNum || !yNum) {
            if (!noReply) writeJsonResponse(NO, @"touch requires phase, x, and y");
            continue;
          }
          int phase = parseTouchPhase(phaseStr);
          if (phase < 0) {
            if (!noReply) writeJsonResponse(NO, @"touch phase must be down, move, or up");
            continue;
          }
          uint32_t edge = 0;
          if ([cmd[@"edge"] isKindOfClass:[NSNumber class]]) {
            int e = [cmd[@"edge"] intValue];
            if (e >= 0 && e <= 4) edge = (uint32_t)e;
          }
          double x = [xNum doubleValue];
          double y = [yNum doubleValue];
          BOOL isDown = (phase == kTouchPhaseDown);
          dispatch_async(hidQueue, ^{
            if (isDown) endScrollDragIfActive(hidClient, completionQueue, mouseFn, touchTarget);
            sendTouchAsync(hidClient, completionQueue, mouseFn, touchTarget, x, y, phase, edge);
          });
          if (!noReply) writeJsonResponse(YES, nil);
        } else if ([type isEqualToString:@"multitouch"]) {
          NSString *phaseStr = [cmd[@"phase"] isKindOfClass:[NSString class]] ? cmd[@"phase"] : nil;
          NSNumber *x1Num = [cmd[@"x1"] isKindOfClass:[NSNumber class]] ? cmd[@"x1"] : nil;
          NSNumber *y1Num = [cmd[@"y1"] isKindOfClass:[NSNumber class]] ? cmd[@"y1"] : nil;
          NSNumber *x2Num = [cmd[@"x2"] isKindOfClass:[NSNumber class]] ? cmd[@"x2"] : nil;
          NSNumber *y2Num = [cmd[@"y2"] isKindOfClass:[NSNumber class]] ? cmd[@"y2"] : nil;
          if (!phaseStr || !x1Num || !y1Num || !x2Num || !y2Num) {
            if (!noReply) writeJsonResponse(NO, @"multitouch requires phase, x1, y1, x2, and y2");
            continue;
          }
          int phase = parseTouchPhase(phaseStr);
          if (phase < 0) {
            if (!noReply) writeJsonResponse(NO, @"multitouch phase must be down, move, or up");
            continue;
          }
          double x1 = [x1Num doubleValue], y1 = [y1Num doubleValue];
          double x2 = [x2Num doubleValue], y2 = [y2Num doubleValue];
          BOOL isDown = (phase == kTouchPhaseDown);
          dispatch_async(hidQueue, ^{
            if (isDown) endScrollDragIfActive(hidClient, completionQueue, mouseFn, touchTarget);
            sendMultiTouchAsync(hidClient, completionQueue, mouseFn, touchTarget, x1, y1, x2, y2, phase);
          });
          if (!noReply) writeJsonResponse(YES, nil);
        } else if ([type isEqualToString:@"scroll"]) {
          NSNumber *dxNum = [cmd[@"dx"] isKindOfClass:[NSNumber class]] ? cmd[@"dx"] : nil;
          NSNumber *dyNum = [cmd[@"dy"] isKindOfClass:[NSNumber class]] ? cmd[@"dy"] : nil;
          if (!dxNum || !dyNum) {
            if (!noReply) writeJsonResponse(NO, @"scroll requires dx and dy");
            continue;
          }
          double dx = [dxNum doubleValue];
          double dy = [dyNum doubleValue];
          double ax = [cmd[@"x"] isKindOfClass:[NSNumber class]] ? [cmd[@"x"] doubleValue] : 0.5;
          double ay = [cmd[@"y"] isKindOfClass:[NSNumber class]] ? [cmd[@"y"] doubleValue] : 0.5;
          dispatch_async(hidQueue, ^{
            handleScrollOnQueue(hidClient, hidQueue, completionQueue, mouseFn, touchTarget, dx, dy, ax, ay);
          });
          if (!noReply) writeJsonResponse(YES, nil);
        } else if ([type isEqualToString:@"button"]) {
          NSString *name = [cmd[@"name"] isKindOfClass:[NSString class]] ? cmd[@"name"] : nil;
          __block BOOL ok = NO;
          __block NSString *hidErr = nil;
          dispatch_sync(hidQueue, ^{
            endScrollDragIfActive(hidClient, completionQueue, mouseFn, touchTarget);
            if ([name isEqualToString:@"home"]) {
              ok = sendButtonPress(hidClient, completionQueue, buttonFn, kIndigoButtonHome, 40000, &hidErr);
            } else if ([name isEqualToString:@"lock"]) {
              ok = sendButtonPress(hidClient, completionQueue, buttonFn, kIndigoButtonLock, 40000, &hidErr);
            } else if ([name isEqualToString:@"app_switcher"]) {
              ok = sendAppSwitcher(hidClient, completionQueue, buttonFn, &hidErr);
            } else {
              hidErr = @"button name must be home, app_switcher, or lock";
            }
          });
          if (!noReply) writeJsonResponse(ok, hidErr);
        } else if ([type isEqualToString:@"key"]) {
          NSNumber *codeNum = [cmd[@"code"] isKindOfClass:[NSNumber class]] ? cmd[@"code"] : nil;
          if (!codeNum) {
            if (!noReply) writeJsonResponse(NO, @"key requires numeric code");
            continue;
          }
          ensureHardwareKeyboardEnabled();
          uint32_t code = [codeNum unsignedIntValue];
          NSString *phase = [cmd[@"phase"] isKindOfClass:[NSString class]] ? cmd[@"phase"] : nil;
          __block BOOL ok = YES;
          __block NSString *hidErr = nil;
          dispatch_sync(hidQueue, ^{
            if (gHidService) {
              if ([phase isEqualToString:@"down"]) {
                ok = sendXpcKey(code, kIndigoButtonOpDown);
              } else if ([phase isEqualToString:@"up"]) {
                ok = sendXpcKey(code, kIndigoButtonOpUp);
              } else {
                ok = sendXpcKey(code, kIndigoButtonOpDown) && sendXpcKey(code, kIndigoButtonOpUp);
              }
              if (ok && ![phase isEqualToString:@"down"]) {
                ok = hidServiceBarrier(gHidService, 2000, &hidErr);
              }
            } else if (gLegacyKeyboardIgnored) {
              ok = NO;
              hidErr = @"Keyboard HID unavailable: simulator requires dtuhidd keyboard service";
            } else if (!keyFn) {
              ok = NO;
              hidErr = @"Keyboard HID unavailable";
            } else {
              if ([phase isEqualToString:@"down"]) {
                void *msg = keyFn(code, kIndigoButtonOpDown);
                ok = sendIndigoMessageSync(hidClient, completionQueue, msg, &hidErr);
              } else if ([phase isEqualToString:@"up"]) {
                void *msg = keyFn(code, kIndigoButtonOpUp);
                ok = sendIndigoMessageSync(hidClient, completionQueue, msg, &hidErr);
              } else {
                void *downMsg = keyFn(code, kIndigoButtonOpDown);
                ok = sendIndigoMessageSync(hidClient, completionQueue, downMsg, &hidErr);
                if (ok) {
                  usleep(15000);
                  void *upMsg = keyFn(code, kIndigoButtonOpUp);
                  ok = sendIndigoMessageSync(hidClient, completionQueue, upMsg, &hidErr);
                }
              }
            }
          });
          if (!noReply) writeJsonResponse(ok, hidErr);
        } else {
          if (!noReply) writeJsonResponse(NO, @"Unsupported command type");
        }
      }
    }

    dispatch_sync(hidQueue, ^{
      endScrollDragIfActive(hidClient, completionQueue, mouseFn, touchTarget);
    });
    if (gHidService) {
      xpc_connection_cancel(gHidService);
      gHidService = NULL;
    }
    free(line);
  }
  return 0;
}
