/*
 * One-shot iOS Simulator device-control client.
 *
 * Simulator.app (Xcode <= 26) and DeviceHub.app (Xcode 27+) drive guest
 * features through CoreDevice daemons that run inside the simulator and
 * publish mach services named com.apple.coredevice.feature.*. The host reaches
 * them with SimDevice -lookup:error: and a plain XPC connection, the same way
 * ios-hid-input.m reaches the keyboard service.
 *
 * Usage:
 *   ios-device-control <udid> rotate <portrait|portraitUpsideDown|landscapeLeft|landscapeRight>
 *   ios-device-control <udid> rotate-direction <left|right>
 *   ios-device-control <udid> get-orientation
 *   ios-device-control <udid> shake
 *   ios-device-control <udid> get-device-settings
 *   ios-device-control <udid> set-appearance <light|dark>
 *   ios-device-control <udid> set-text-size <extraSmall|small|medium|large|extraLarge|extraExtraLarge|extraExtraExtraLarge|accessibilityMedium|accessibilityLarge|accessibilityExtraLarge|accessibilityExtraExtraLarge|accessibilityExtraExtraExtraLarge>
 *   ios-device-control <udid> set-larger-a11y-sizes <on|off>
 *   ios-device-control <udid> set-increase-contrast <on|off>
 *   ios-device-control <udid> set-reduce-motion <on|off>
 *   ios-device-control <udid> set-reduce-transparency <on|off>
 *   ios-device-control <udid> set-show-borders <on|off>
 *   ios-device-control <udid> set-color-filter <off|grayscale|deuteranopia|protanopia|tritanopia>
 *   ios-device-control <udid> set-voiceover <on|off>
 *   ios-device-control <udid> set-liquid-glass <0..1>
 *   ios-device-control <udid> set-hinge <0..180>
 *   ios-device-control <udid> display-info
 *
 * Prints one JSON line on stdout:
 *   {"ok":true,...}
 *   {"ok":false,"error":"..."}
 *
 * Two wire formats are used (verified against iOS 27.2 guest daemons):
 *   1. Legacy payload format (dtmotiond orientation):
 *      { payload: <Swift Codable enum> }
 *   2. CoreDevice action envelope (dtconfigurationd, dtdeviceinfod, shake):
 *      { "CoreDevice.actionIdentifier": ..., "CoreDevice.featureIdentifier": ...,
 *        "CoreDevice.deviceIdentifier": ..., "CoreDevice.invocationIdentifier": ...,
 *        "CoreDevice.coreDeviceVersion": { components: [443u,0u,0u],
 *          originalComponentsCount: 3i, stringValue: "443.0.0" },
 *        "CoreDevice.CoreDeviceDDIProtocolVersion": 1i,
 *        "CoreDevice.input": { ... } }
 */
#import <Foundation/Foundation.h>
#import <IOKit/IOKitLib.h>
#include <mach/mach.h>
#include <mach/message.h>
#import <objc/message.h>
#import <objc/runtime.h>
#include <dlfcn.h>
#include <math.h>
#include <xpc/xpc.h>

typedef xpc_object_t (*EndpointFromPortFn)(mach_port_t port, uint64_t unknown1, uint64_t unknown2);
typedef void (*EnableSimToHostFn)(xpc_connection_t connection);

static const char *kSvcOrientation = "com.apple.coredevice.feature.remote.devicecontrol.orientation";
static const char *kSvcShake = "com.apple.coredevice.feature.remote.devicecontrol.shake";
static const char *kSvcAppearance = "com.apple.coredevice.feature.customizeappearancesettings";
static const char *kSvcUIStyle = "com.apple.coredevice.feature.customizeuistyle";
static const char *kSvcLiquidGlass = "com.apple.coredevice.feature.customizeliquidglass";
static const char *kSvcVoiceOver = "com.apple.coredevice.feature.voiceover";
static const char *kSvcDisplayInfo = "com.apple.coredevice.feature.getdisplayinfo";
static const char *kSvcVendorHID = "com.apple.coredevice.feature.remote.hid.vendordefined";

extern CFDataRef IOCFSerialize(CFTypeRef object, CFOptionFlags options);

static BOOL setHingeAngle(id device, double angle, NSString **error) {
  EndpointFromPortFn endpointFromPort = (EndpointFromPortFn)dlsym(RTLD_DEFAULT, "xpc_endpoint_create_mach_port_4sim");
  EnableSimToHostFn enableSimToHost = (EnableSimToHostFn)dlsym(RTLD_DEFAULT, "xpc_connection_enable_sim2host_4sim");
  if (!endpointFromPort || !enableSimToHost) {
    *error = @"this macOS lacks the XPC simulator SPIs";
    return NO;
  }
  NSError *err = nil;
  mach_port_t port = ((mach_port_t (*)(id, SEL, id, NSError **))objc_msgSend)(
    device, @selector(lookup:error:), [NSString stringWithUTF8String:kSvcVendorHID], &err);
  if (port == MACH_PORT_NULL) {
    *error = [NSString stringWithFormat:@"%s is not available (is the simulator booted?): %@",
              kSvcVendorHID, err.localizedDescription ?: @"lookup failed"];
    return NO;
  }
  xpc_object_t endpoint = endpointFromPort(port, 0, 0);
  if (!endpoint) {
    *error = @"could not create an XPC endpoint";
    return NO;
  }
  xpc_connection_t connection = xpc_connection_create_from_endpoint(endpoint);
  enableSimToHost(connection);
  xpc_connection_set_event_handler(connection, ^(__unused xpc_object_t event) {});
  xpc_connection_activate(connection);

  /* Synchronize with dtuhidd before sending the vendor-defined event. */
  xpc_object_t barrier = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_bool(barrier, "isBarrier", true);
  xpc_dictionary_set_string(barrier, "featureIdentifier", kSvcVendorHID);
  dispatch_semaphore_t done = dispatch_semaphore_create(0);
  __block BOOL barrierFailed = NO;
  xpc_connection_send_message_with_reply(connection, barrier,
    dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^(xpc_object_t reply) {
      barrierFailed = (xpc_get_type(reply) == XPC_TYPE_ERROR);
      dispatch_semaphore_signal(done);
    });
  if (dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, 3 * NSEC_PER_SEC)) != 0 || barrierFailed) {
    xpc_connection_cancel(connection);
    *error = @"vendor HID barrier failed";
    return NO;
  }

  NSDictionary *payloadDict = @{
    @"provider" : @"com.apple.dt.testmanagerd",
    @"source" : @"hinge-slider-control",
    @"type" : @"range",
    @"value" : @(angle),
  };
  CFDataRef serialized = IOCFSerialize((__bridge CFTypeRef)payloadDict, 1);
  if (!serialized) {
    xpc_connection_cancel(connection);
    *error = @"failed to serialize hinge payload";
    return NO;
  }
  NSData *data = (__bridge_transfer NSData *)serialized;
  xpc_object_t payload = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_uint64(payload, "usagePage", 0xff61);
  xpc_dictionary_set_uint64(payload, "usage", 0x5b);
  xpc_dictionary_set_uint64(payload, "version", 0);
  xpc_dictionary_set_data(payload, "data", data.bytes, data.length);

  xpc_object_t msg = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_string(msg, "messageType", "IndigoVendorDefinedEvent");
  xpc_dictionary_set_bool(msg, "isBarrier", false);
  xpc_dictionary_set_string(msg, "featureIdentifier", kSvcVendorHID);
  xpc_dictionary_set_value(msg, "payload", payload);
  xpc_connection_send_message(connection, msg);
  /* Wait for SpringBoard to settle any display transition triggered by the hinge change. */
  usleep(1200000);
  xpc_connection_cancel(connection);
  return YES;
}

static void emit(BOOL ok, NSDictionary *extra) {
  NSMutableDictionary *out = [NSMutableDictionary dictionaryWithDictionary:extra ?: @{}];
  out[@"ok"] = @(ok);
  NSData *data = [NSJSONSerialization dataWithJSONObject:out options:0 error:nil];
  if (!data) {
    const char *fallback = ok ? "{\"ok\":true}\n" : "{\"ok\":false,\"error\":\"json encode failed\"}\n";
    fputs(fallback, stdout);
  } else {
    fwrite(data.bytes, 1, data.length, stdout);
    fputc('\n', stdout);
  }
  fflush(stdout);
}

static int fail(NSString *message) {
  emit(NO, @{ @"error" : message ?: @"device-control failed" });
  return 1;
}

static NSString *resolveDeveloperDir(void) {
  const char *envDir = getenv("DEVELOPER_DIR");
  if (envDir && envDir[0] != '\0' && access(envDir, R_OK | X_OK) == 0) return [NSString stringWithUTF8String:envDir];
  NSTask *task = [[NSTask alloc] init];
  task.executableURL = [NSURL fileURLWithPath:@"/usr/bin/xcode-select"];
  task.arguments = @[ @"-p" ];
  NSPipe *pipe = [NSPipe pipe];
  task.standardOutput = pipe;
  task.standardError = [NSPipe pipe];
  if ([task launchAndReturnError:nil]) {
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

static id findDevice(NSString *udidString, NSString **error) {
  if (!dlopen("/Library/Developer/PrivateFrameworks/CoreSimulator.framework/CoreSimulator", RTLD_NOW)) {
    *error = @"CoreSimulator.framework is unavailable";
    return nil;
  }
  Class ctxCls = objc_getClass("SimServiceContext");
  if (!ctxCls) {
    *error = @"SimServiceContext is unavailable";
    return nil;
  }
  NSError *err = nil;
  id ctx = ((id (*)(id, SEL, id, NSError **))objc_msgSend)(
    ctxCls, @selector(sharedServiceContextForDeveloperDir:error:), resolveDeveloperDir(), &err);
  if (!ctx) {
    *error = [NSString stringWithFormat:@"SimServiceContext failed: %@", err.localizedDescription];
    return nil;
  }
  id deviceSet = ((id (*)(id, SEL, NSError **))objc_msgSend)(ctx, @selector(defaultDeviceSetWithError:), &err);
  if (!deviceSet) {
    *error = [NSString stringWithFormat:@"device set unavailable: %@", err.localizedDescription];
    return nil;
  }
  NSDictionary *byUDID = ((id (*)(id, SEL))objc_msgSend)(deviceSet, @selector(devicesByUDID));
  NSUUID *uuid = [[NSUUID alloc] initWithUUIDString:udidString];
  id device = uuid ? byUDID[uuid] : nil;
  if (!device) *error = [NSString stringWithFormat:@"simulator %@ not found", udidString];
  return device;
}

static id xpcToFoundation(xpc_object_t obj) {
  if (!obj) return [NSNull null];
  xpc_type_t t = xpc_get_type(obj);
  if (t == XPC_TYPE_BOOL) return @(xpc_bool_get_value(obj));
  if (t == XPC_TYPE_INT64) return @(xpc_int64_get_value(obj));
  if (t == XPC_TYPE_UINT64) return @(xpc_uint64_get_value(obj));
  if (t == XPC_TYPE_DOUBLE) {
    double v = xpc_double_get_value(obj);
    return isfinite(v) ? @(v) : @(0);
  }
  if (t == XPC_TYPE_STRING) {
    const char *s = xpc_string_get_string_ptr(obj);
    return s ? [NSString stringWithUTF8String:s] : @"";
  }
  if (t == XPC_TYPE_ARRAY) {
    NSMutableArray *arr = [NSMutableArray array];
    xpc_array_apply(obj, ^bool(__unused size_t idx, xpc_object_t value) {
      [arr addObject:xpcToFoundation(value)];
      return true;
    });
    return arr;
  }
  if (t == XPC_TYPE_DICTIONARY) {
    NSMutableDictionary *dict = [NSMutableDictionary dictionary];
    xpc_dictionary_apply(obj, ^bool(const char *key, xpc_object_t value) {
      if (key) {
        dict[[NSString stringWithUTF8String:key]] = xpcToFoundation(value);
      }
      return true;
    });
    return dict;
  }
  return [NSNull null];
}

static xpc_object_t sendRaw(id device, const char *service, xpc_object_t message, NSString **error) {
  EndpointFromPortFn endpointFromPort = (EndpointFromPortFn)dlsym(RTLD_DEFAULT, "xpc_endpoint_create_mach_port_4sim");
  EnableSimToHostFn enableSimToHost = (EnableSimToHostFn)dlsym(RTLD_DEFAULT, "xpc_connection_enable_sim2host_4sim");
  if (!endpointFromPort || !enableSimToHost) {
    *error = @"this macOS lacks the XPC simulator SPIs";
    return NULL;
  }
  NSError *err = nil;
  mach_port_t port = ((mach_port_t (*)(id, SEL, id, NSError **))objc_msgSend)(
    device, @selector(lookup:error:), [NSString stringWithUTF8String:service], &err);
  if (port == MACH_PORT_NULL) {
    *error = [NSString stringWithFormat:@"%s is not available (is the simulator booted?): %@", service,
              err.localizedDescription ?: @"lookup failed"];
    return NULL;
  }
  xpc_object_t endpoint = endpointFromPort(port, 0, 0);
  if (!endpoint) {
    *error = @"could not create an XPC endpoint";
    return NULL;
  }
  xpc_connection_t connection = xpc_connection_create_from_endpoint(endpoint);
  enableSimToHost(connection);
  xpc_connection_set_event_handler(connection, ^(__unused xpc_object_t event) {});
  xpc_connection_activate(connection);

  dispatch_semaphore_t done = dispatch_semaphore_create(0);
  __block xpc_object_t reply = NULL;
  xpc_connection_send_message_with_reply(connection, message,
    dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^(xpc_object_t r) {
      reply = r;
      dispatch_semaphore_signal(done);
    });
  if (dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, 8 * NSEC_PER_SEC)) != 0) {
    xpc_connection_cancel(connection);
    *error = @"the simulator did not answer within 8s";
    return NULL;
  }
  xpc_connection_cancel(connection);
  if (xpc_get_type(reply) == XPC_TYPE_ERROR) {
    const char *desc = xpc_dictionary_get_string(reply, XPC_ERROR_KEY_DESCRIPTION);
    *error = [NSString stringWithFormat:@"the simulator rejected the request (%s)", desc ?: "XPC error"];
    return NULL;
  }
  return reply;
}

/* Sends {payload: payload} to a guest feature service and waits for the reply. */
static xpc_object_t callFeature(id device, const char *service, xpc_object_t payload, NSString **error) {
  xpc_object_t message = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_value(message, "payload", payload);
  return sendRaw(device, service, message, error);
}

/* Sends a CoreDevice action envelope and returns CoreDevice.output as NSDictionary. */
static NSDictionary *callAction(id device, NSString *udid, const char *service, const char *actionID,
                                xpc_object_t input, NSString **error) {
  xpc_object_t msg = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_string(msg, "CoreDevice.actionIdentifier", actionID);
  xpc_dictionary_set_string(msg, "CoreDevice.featureIdentifier", service);
  xpc_dictionary_set_string(msg, "CoreDevice.deviceIdentifier", udid.UTF8String);
  xpc_dictionary_set_string(msg, "CoreDevice.invocationIdentifier", NSUUID.UUID.UUIDString.UTF8String);
  xpc_object_t ver = xpc_dictionary_create(NULL, NULL, 0);
  xpc_object_t comps = xpc_array_create(NULL, 0);
  xpc_array_append_value(comps, xpc_uint64_create(443));
  xpc_array_append_value(comps, xpc_uint64_create(0));
  xpc_array_append_value(comps, xpc_uint64_create(0));
  xpc_dictionary_set_value(ver, "components", comps);
  xpc_dictionary_set_int64(ver, "originalComponentsCount", 3);
  xpc_dictionary_set_string(ver, "stringValue", "443.0.0");
  xpc_dictionary_set_value(msg, "CoreDevice.coreDeviceVersion", ver);
  xpc_dictionary_set_int64(msg, "CoreDevice.CoreDeviceDDIProtocolVersion", 1);
  xpc_dictionary_set_value(msg, "CoreDevice.input", input ? input : xpc_dictionary_create(NULL, NULL, 0));

  xpc_object_t reply = sendRaw(device, service, msg, error);
  if (!reply) return nil;
  xpc_object_t errObj = xpc_dictionary_get_value(reply, "CoreDevice.error");
  if (errObj) {
    id errDict = xpcToFoundation(errObj);
    NSString *desc = nil;
    if ([errDict isKindOfClass:[NSDictionary class]]) {
      NSDictionary *ui = errDict[@"userInfo"];
      if ([ui isKindOfClass:[NSDictionary class]]) {
        desc = ui[@"NSLocalizedDescription"] ?: ui[@"NSDebugDescription"];
      }
      if (!desc) desc = errDict[@"domain"];
    }
    *error = desc ?: @"CoreDevice action returned an error";
    return nil;
  }
  xpc_object_t outObj = xpc_dictionary_get_value(reply, "CoreDevice.output");
  if (!outObj) return @{};
  id out = xpcToFoundation(outObj);
  return [out isKindOfClass:[NSDictionary class]] ? out : @{};
}

static xpc_object_t enumCase(const char *name, xpc_object_t value) {
  xpc_object_t inner = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_value(inner, "_0", value);
  xpc_object_t outer = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_value(outer, name, inner);
  return outer;
}

static BOOL parseOnOffArg(const char *raw, BOOL *outValue) {
  if (!raw) return NO;
  if (strcasecmp(raw, "on") == 0 || strcasecmp(raw, "true") == 0 || strcmp(raw, "1") == 0 ||
      strcasecmp(raw, "enabled") == 0) {
    *outValue = YES;
    return YES;
  }
  if (strcasecmp(raw, "off") == 0 || strcasecmp(raw, "false") == 0 || strcmp(raw, "0") == 0 ||
      strcasecmp(raw, "disabled") == 0) {
    *outValue = NO;
    return YES;
  }
  return NO;
}

static xpc_object_t wrappedEnabledInput(const char *key, BOOL enabled) {
  xpc_object_t inner = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_bool(inner, "enabled", enabled);
  xpc_object_t outer = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_value(outer, key, inner);
  return outer;
}

static NSString *firstDictKey(id maybeDict) {
  if ([maybeDict isKindOfClass:[NSDictionary class]]) {
    NSArray *keys = [(NSDictionary *)maybeDict allKeys];
    if (keys.count > 0 && [keys[0] isKindOfClass:[NSString class]]) return keys[0];
  }
  return @"";
}

static NSDictionary *readAllSettings(id device, NSString *udid) {
  NSMutableDictionary *out = [NSMutableDictionary dictionary];
  NSString *err = nil;

  NSDictionary *style = callAction(device, udid, kSvcUIStyle, "com.apple.coredevice.action.getuserinterfacestyle", NULL, &err);
  if (style[@"style"]) out[@"appearance"] = style[@"style"];

  err = nil;
  NSDictionary *ts = callAction(device, udid, kSvcAppearance, "com.apple.coredevice.action.getdevicetextsize", NULL, &err);
  if ([ts[@"textSize"] isKindOfClass:[NSDictionary class]]) {
    NSString *sz = firstDictKey(ts[@"textSize"][@"size"]);
    if (sz.length > 0) out[@"textSize"] = sz;
  }

  err = nil;
  NSDictionary *la = callAction(device, udid, kSvcAppearance, "com.apple.coredevice.action.getlargeraccessibilitysizesenabled", NULL, &err);
  if (la[@"enabled"]) out[@"largerA11ySizes"] = la[@"enabled"];

  err = nil;
  NSDictionary *ic = callAction(device, udid, kSvcAppearance, "com.apple.coredevice.action.getdeviceincreasecontrast", NULL, &err);
  if ([ic[@"increaseContrast"] isKindOfClass:[NSDictionary class]] && ic[@"increaseContrast"][@"enabled"]) {
    out[@"increaseContrast"] = ic[@"increaseContrast"][@"enabled"];
  }

  err = nil;
  NSDictionary *rm = callAction(device, udid, kSvcAppearance, "com.apple.coredevice.action.getreducemotion", NULL, &err);
  if ([rm[@"reduceMotion"] isKindOfClass:[NSDictionary class]] && rm[@"reduceMotion"][@"enabled"]) {
    out[@"reduceMotion"] = rm[@"reduceMotion"][@"enabled"];
  }

  err = nil;
  NSDictionary *rt = callAction(device, udid, kSvcAppearance, "com.apple.coredevice.action.getreducetransparency", NULL, &err);
  if ([rt[@"reduceTransparency"] isKindOfClass:[NSDictionary class]] && rt[@"reduceTransparency"][@"enabled"]) {
    out[@"reduceTransparency"] = rt[@"reduceTransparency"][@"enabled"];
  }

  err = nil;
  NSDictionary *sb = callAction(device, udid, kSvcAppearance, "com.apple.coredevice.action.getshowborders", NULL, &err);
  if ([sb[@"showBorders"] isKindOfClass:[NSDictionary class]] && sb[@"showBorders"][@"enabled"]) {
    out[@"showBorders"] = sb[@"showBorders"][@"enabled"];
  }

  err = nil;
  NSDictionary *cf = callAction(device, udid, kSvcAppearance, "com.apple.coredevice.action.getcolorfilter", NULL, &err);
  if ([cf[@"colorFilter"] isKindOfClass:[NSDictionary class]]) {
    NSDictionary *c = cf[@"colorFilter"];
    BOOL on = [c[@"enabled"] boolValue];
    if (!on) {
      out[@"colorFilter"] = @"off";
    } else {
      NSString *name = [c[@"filterType"] isKindOfClass:[NSDictionary class]] ? c[@"filterType"][@"name"] : nil;
      out[@"colorFilter"] = name ? [name lowercaseString] : @"grayscale";
    }
  }

  err = nil;
  NSDictionary *vo = callAction(device, udid, kSvcVoiceOver, "com.apple.coredevice.action.getvoiceover", NULL, &err);
  if ([vo[@"voiceOverConfiguration"] isKindOfClass:[NSDictionary class]] && vo[@"voiceOverConfiguration"][@"enabled"]) {
    out[@"voiceOver"] = vo[@"voiceOverConfiguration"][@"enabled"];
  }

  err = nil;
  NSDictionary *lg = callAction(device, udid, kSvcLiquidGlass, "com.apple.coredevice.action.getliquidglassconfiguration", NULL, &err);
  if ([lg[@"configuration"] isKindOfClass:[NSDictionary class]] && lg[@"configuration"][@"opacity"]) {
    out[@"liquidGlassOpacity"] = lg[@"configuration"][@"opacity"];
  }

  err = nil;
  xpc_object_t orientPayload = xpc_dictionary_create(NULL, NULL, 0);
  xpc_dictionary_set_value(orientPayload, "currentOrientation", xpc_dictionary_create(NULL, NULL, 0));
  xpc_object_t orientReply = callFeature(device, kSvcOrientation, orientPayload, &err);
  if (orientReply) {
    const char *cur = xpc_dictionary_get_string(orientReply, "currentDeviceOrientation");
    if (cur) out[@"orientation"] = [NSString stringWithUTF8String:cur];
    out[@"orientationLocked"] = @(xpc_dictionary_get_bool(orientReply, "currentDeviceOrientationLocked"));
  }
  return out;
}

/* Rotation for runtimes without the CoreDevice orientation service (Xcode 26.x
 * runtimes). Simulator.app rotates the same way: a GSEvent (type 50, device
 * orientation changed) mach message to the guest's PurpleWorkspacePort.
 * Layout recovered from Simulator.app's -[SimDevice(GSEventsPrivate)
 * gsEventsSendOrientation:]: mach header (id 123) + GSEvent record whose info
 * is the UIDeviceOrientation value. */
static BOOL gsRotate(id device, int uiDeviceOrientation, NSString **error) {
  NSError *err = nil;
  mach_port_t port = ((mach_port_t (*)(id, SEL, id, NSError **))objc_msgSend)(
    device, @selector(lookup:error:), @"PurpleWorkspacePort", &err);
  if (port == MACH_PORT_NULL) {
    *error = [NSString stringWithFormat:@"PurpleWorkspacePort is not available (is the simulator booted?): %@",
              err.localizedDescription ?: @"lookup failed"];
    return NO;
  }
  uint8_t buf[0x6c];
  memset(buf, 0, sizeof(buf));
  mach_msg_header_t *hdr = (mach_msg_header_t *)buf;
  hdr->msgh_bits = MACH_MSGH_BITS(MACH_MSG_TYPE_COPY_SEND, 0);
  hdr->msgh_size = sizeof(buf);
  hdr->msgh_remote_port = port;
  hdr->msgh_local_port = MACH_PORT_NULL;
  hdr->msgh_id = 123;
  *(uint32_t *)(buf + 0x18) = 50u | 0x20000u; /* GSEventDeviceOrientationChanged | host flag */
  *(uint32_t *)(buf + 0x48) = 4;              /* info size */
  *(uint32_t *)(buf + 0x4c) = (uint32_t)uiDeviceOrientation;
  kern_return_t kr = mach_msg_send(hdr);
  if (kr != KERN_SUCCESS) {
    *error = [NSString stringWithFormat:@"mach_msg_send failed (%d)", kr];
    return NO;
  }
  return YES;
}

int main(int argc, char **argv) {
  @autoreleasepool {
    if (argc < 3) return fail(@"usage: ios-device-control <udid> <command> [args]");
    NSString *udid = [NSString stringWithUTF8String:argv[1]];
    NSString *command = [NSString stringWithUTF8String:argv[2]];
    NSString *error = nil;
    id device = findDevice(udid, &error);
    if (!device) return fail(error);

    if ([command isEqualToString:@"rotate"] || [command isEqualToString:@"rotate-direction"]) {
      if (argc < 4) return fail(@"missing orientation");
      NSString *value = [NSString stringWithUTF8String:argv[3]];
      BOOL absolute = [command isEqualToString:@"rotate"];
      NSArray *allowed = absolute ? @[ @"portrait", @"portraitUpsideDown", @"landscapeLeft", @"landscapeRight" ]
                                  : @[ @"left", @"right" ];
      if (![allowed containsObject:value]) {
        return fail([NSString stringWithFormat:@"%@ must be one of %@", absolute ? @"orientation" : @"direction",
                     [allowed componentsJoinedByString:@", "]]);
      }
      xpc_object_t payload = enumCase(absolute ? "changeOrientation" : "rotate", xpc_string_create(argv[3]));
      xpc_object_t reply = callFeature(device, kSvcOrientation, payload, &error);
      if (!reply) return fail(error);
      const char *current = xpc_dictionary_get_string(reply, "currentDeviceOrientation");
      emit(YES, @{
        @"orientation" : current ? [NSString stringWithUTF8String:current] : @"",
        @"locked" : @(xpc_dictionary_get_bool(reply, "currentDeviceOrientationLocked")),
      });
      return 0;
    }

    if ([command isEqualToString:@"gs-rotate"]) {
      if (argc < 4) return fail(@"missing orientation");
      NSString *value = [NSString stringWithUTF8String:argv[3]];
      NSDictionary *map = @{ @"portrait" : @1, @"portraitUpsideDown" : @2, @"landscapeLeft" : @3, @"landscapeRight" : @4 };
      NSNumber *ui = map[value];
      if (!ui) return fail(@"orientation must be portrait, portraitUpsideDown, landscapeLeft or landscapeRight");
      if (!gsRotate(device, ui.intValue, &error)) return fail(error);
      emit(YES, @{ @"orientation" : value, @"locked" : @NO, @"method" : @"gsevent" });
      return 0;
    }

    if ([command isEqualToString:@"get-orientation"]) {
      xpc_object_t payload = xpc_dictionary_create(NULL, NULL, 0);
      xpc_dictionary_set_value(payload, "currentOrientation", xpc_dictionary_create(NULL, NULL, 0));
      xpc_object_t reply = callFeature(device, kSvcOrientation, payload, &error);
      if (!reply) return fail(error);
      const char *current = xpc_dictionary_get_string(reply, "currentDeviceOrientation");
      const char *nonFlat = xpc_dictionary_get_string(reply, "currentDeviceNonFlatOrientation");
      emit(YES, @{
        @"orientation" : current ? [NSString stringWithUTF8String:current] : @"",
        @"nonFlatOrientation" : nonFlat ? [NSString stringWithUTF8String:nonFlat] : @"",
        @"locked" : @(xpc_dictionary_get_bool(reply, "currentDeviceOrientationLocked")),
      });
      return 0;
    }

    if ([command isEqualToString:@"shake"]) {
      NSDictionary *out = callAction(device, udid, kSvcShake, "com.apple.coredevice.action.simulateshake", NULL, &error);
      if (!out) return fail(error);
      emit(YES, @{});
      return 0;
    }

    if ([command isEqualToString:@"get-device-settings"]) {
      NSDictionary *settings = readAllSettings(device, udid);
      if (settings.count == 0) return fail(@"CoreDevice settings services are unavailable on this simulator");
      emit(YES, @{ @"settings" : settings });
      return 0;
    }

    if ([command isEqualToString:@"display-info"]) {
      NSDictionary *out = callAction(device, udid, kSvcDisplayInfo, "com.apple.coredevice.action.displayinfo", NULL, &error);
      if (!out) return fail(error);
      emit(YES, @{ @"displayInfo" : out });
      return 0;
    }

    if ([command isEqualToString:@"set-hinge"]) {
      if (argc < 4) return fail(@"missing hinge angle");
      char *endPtr = NULL;
      double angle = strtod(argv[3], &endPtr);
      if (endPtr == argv[3] || *endPtr != '\0' || !isfinite(angle) || angle < 0.0 || angle > 180.0) {
        return fail(@"hinge angle must be a number between 0 and 180");
      }
      if (!setHingeAngle(device, angle, &error)) return fail(error);
      emit(YES, @{ @"hingeAngle" : @(angle) });
      return 0;
    }

    if ([command isEqualToString:@"set-appearance"]) {
      if (argc < 4) return fail(@"missing appearance");
      NSString *style = [[NSString stringWithUTF8String:argv[3]] lowercaseString];
      if (![style isEqualToString:@"light"] && ![style isEqualToString:@"dark"]) {
        return fail(@"appearance must be light or dark");
      }
      xpc_object_t input = xpc_dictionary_create(NULL, NULL, 0);
      xpc_dictionary_set_string(input, "style", style.UTF8String);
      if (!callAction(device, udid, kSvcUIStyle, "com.apple.coredevice.action.setuserinterfacestyle", input, &error)) {
        return fail(error);
      }
      emit(YES, @{ @"appearance" : style });
      return 0;
    }

    if ([command isEqualToString:@"set-text-size"]) {
      if (argc < 4) return fail(@"missing text size");
      NSString *sz = [NSString stringWithUTF8String:argv[3]];
      NSArray *allowed = @[
        @"extraSmall", @"small", @"medium", @"large", @"extraLarge", @"extraExtraLarge", @"extraExtraExtraLarge",
        @"accessibilityMedium", @"accessibilityLarge", @"accessibilityExtraLarge",
        @"accessibilityExtraExtraLarge", @"accessibilityExtraExtraExtraLarge",
      ];
      if (![allowed containsObject:sz]) {
        return fail([NSString stringWithFormat:@"unsupported text size %@", sz]);
      }
      xpc_object_t sizeEnum = xpc_dictionary_create(NULL, NULL, 0);
      xpc_dictionary_set_value(sizeEnum, sz.UTF8String, xpc_dictionary_create(NULL, NULL, 0));
      xpc_object_t ts = xpc_dictionary_create(NULL, NULL, 0);
      xpc_dictionary_set_value(ts, "size", sizeEnum);
      xpc_object_t input = xpc_dictionary_create(NULL, NULL, 0);
      xpc_dictionary_set_value(input, "textSize", ts);
      if (!callAction(device, udid, kSvcAppearance, "com.apple.coredevice.action.setdevicetextsize", input, &error)) {
        return fail(error);
      }
      emit(YES, @{ @"textSize" : sz });
      return 0;
    }

    if ([command isEqualToString:@"set-larger-a11y-sizes"]) {
      BOOL enabled = NO;
      if (argc < 4 || !parseOnOffArg(argv[3], &enabled)) return fail(@"value must be on or off");
      xpc_object_t input = xpc_dictionary_create(NULL, NULL, 0);
      xpc_dictionary_set_bool(input, "enabled", enabled);
      if (!callAction(device, udid, kSvcAppearance, "com.apple.coredevice.action.setlargeraccessibilitysizesenabled", input, &error)) {
        return fail(error);
      }
      emit(YES, @{ @"largerA11ySizes" : @(enabled) });
      return 0;
    }

    if ([command isEqualToString:@"set-increase-contrast"]) {
      BOOL enabled = NO;
      if (argc < 4 || !parseOnOffArg(argv[3], &enabled)) return fail(@"value must be on or off");
      if (!callAction(device, udid, kSvcAppearance, "com.apple.coredevice.action.setdeviceincreasecontrast",
                      wrappedEnabledInput("increaseContrast", enabled), &error)) {
        return fail(error);
      }
      emit(YES, @{ @"increaseContrast" : @(enabled) });
      return 0;
    }

    if ([command isEqualToString:@"set-reduce-motion"]) {
      BOOL enabled = NO;
      if (argc < 4 || !parseOnOffArg(argv[3], &enabled)) return fail(@"value must be on or off");
      if (!callAction(device, udid, kSvcAppearance, "com.apple.coredevice.action.setreducemotion",
                      wrappedEnabledInput("reduceMotion", enabled), &error)) {
        return fail(error);
      }
      emit(YES, @{ @"reduceMotion" : @(enabled) });
      return 0;
    }

    if ([command isEqualToString:@"set-reduce-transparency"]) {
      BOOL enabled = NO;
      if (argc < 4 || !parseOnOffArg(argv[3], &enabled)) return fail(@"value must be on or off");
      if (!callAction(device, udid, kSvcAppearance, "com.apple.coredevice.action.setreducetransparency",
                      wrappedEnabledInput("reduceTransparency", enabled), &error)) {
        return fail(error);
      }
      emit(YES, @{ @"reduceTransparency" : @(enabled) });
      return 0;
    }

    if ([command isEqualToString:@"set-show-borders"]) {
      BOOL enabled = NO;
      if (argc < 4 || !parseOnOffArg(argv[3], &enabled)) return fail(@"value must be on or off");
      if (!callAction(device, udid, kSvcAppearance, "com.apple.coredevice.action.setshowborders",
                      wrappedEnabledInput("showBorders", enabled), &error)) {
        return fail(error);
      }
      emit(YES, @{ @"showBorders" : @(enabled) });
      return 0;
    }

    if ([command isEqualToString:@"set-color-filter"]) {
      if (argc < 4) return fail(@"missing color filter");
      NSString *val = [[NSString stringWithUTF8String:argv[3]] lowercaseString];
      NSDictionary *map = @{
        @"grayscale" : @"Grayscale",
        @"deuteranopia" : @"Deuteranopia",
        @"protanopia" : @"Protanopia",
        @"tritanopia" : @"Tritanopia",
      };
      xpc_object_t cf = xpc_dictionary_create(NULL, NULL, 0);
      if ([val isEqualToString:@"off"] || [val isEqualToString:@"none"] || [val isEqualToString:@"disabled"]) {
        xpc_dictionary_set_bool(cf, "enabled", false);
      } else {
        NSString *name = map[val];
        if (!name) return fail(@"color filter must be off, grayscale, deuteranopia, protanopia, or tritanopia");
        xpc_dictionary_set_bool(cf, "enabled", true);
        xpc_object_t ft = xpc_dictionary_create(NULL, NULL, 0);
        xpc_dictionary_set_string(ft, "name", name.UTF8String);
        xpc_dictionary_set_value(cf, "filterType", ft);
      }
      xpc_object_t input = xpc_dictionary_create(NULL, NULL, 0);
      xpc_dictionary_set_value(input, "colorFilter", cf);
      if (!callAction(device, udid, kSvcAppearance, "com.apple.coredevice.action.setcolorfilter", input, &error)) {
        return fail(error);
      }
      emit(YES, @{ @"colorFilter" : val });
      return 0;
    }

    if ([command isEqualToString:@"set-voiceover"]) {
      BOOL enabled = NO;
      if (argc < 4 || !parseOnOffArg(argv[3], &enabled)) return fail(@"value must be on or off");
      if (!callAction(device, udid, kSvcVoiceOver, "com.apple.coredevice.action.setvoiceover",
                      wrappedEnabledInput("voiceOverConfiguration", enabled), &error)) {
        return fail(error);
      }
      emit(YES, @{ @"voiceOver" : @(enabled) });
      return 0;
    }

    if ([command isEqualToString:@"set-liquid-glass"]) {
      if (argc < 4) return fail(@"missing opacity");
      char *endPtr = NULL;
      double raw = strtod(argv[3], &endPtr);
      if (endPtr == argv[3] || *endPtr != '\0' || !isfinite(raw) || raw < 0.0 || raw > 1.0) {
        return fail(@"liquid glass opacity must be a number between 0 and 1");
      }
      /* Round through IEEE-754 float because Swift decodes Float(exactly: double). */
      double floatExact = (double)(float)raw;
      xpc_object_t cfg = xpc_dictionary_create(NULL, NULL, 0);
      xpc_dictionary_set_double(cfg, "opacity", floatExact);
      xpc_object_t input = xpc_dictionary_create(NULL, NULL, 0);
      xpc_dictionary_set_value(input, "configuration", cfg);
      if (!callAction(device, udid, kSvcLiquidGlass, "com.apple.coredevice.action.setliquidglassconfiguration", input, &error)) {
        return fail(error);
      }
      emit(YES, @{ @"liquidGlassOpacity" : @(floatExact) });
      return 0;
    }

    return fail([NSString stringWithFormat:@"unknown command %@", command]);
  }
}
