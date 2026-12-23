/*
 * ios-ocr: macOS Vision text recognition for a PNG/JPEG screenshot.
 * Usage: ios-ocr <image-path>
 * Prints a JSON array of {"text","x","y","w","h","confidence"} where the box is
 * normalized to the image with a top-left origin. Used as a fallback to read
 * system alerts (SpringBoard notification prompts) that are invisible to the
 * frontmost-app accessibility tree.
 */
#import <Foundation/Foundation.h>
#import <Vision/Vision.h>
#import <ImageIO/ImageIO.h>

int main(int argc, const char *argv[]) {
  @autoreleasepool {
    if (argc < 2) {
      fprintf(stderr, "usage: ios-ocr <image>\n");
      return 2;
    }
    NSURL *url = [NSURL fileURLWithPath:[NSString stringWithUTF8String:argv[1]]];
    VNImageRequestHandler *handler = [[VNImageRequestHandler alloc] initWithURL:url options:@{}];
    VNRecognizeTextRequest *req = [[VNRecognizeTextRequest alloc] init];
    req.recognitionLevel = VNRequestTextRecognitionLevelAccurate;
    req.usesLanguageCorrection = NO;
    NSError *err = nil;
    if (![handler performRequests:@[req] error:&err]) {
      fprintf(stderr, "ocr failed: %s\n", err.localizedDescription.UTF8String);
      return 1;
    }
    NSMutableArray *out = [NSMutableArray array];
    for (VNRecognizedTextObservation *obs in req.results) {
      VNRecognizedText *top = [[obs topCandidates:1] firstObject];
      if (!top || top.string.length == 0) continue;
      CGRect b = obs.boundingBox; /* bottom-left origin, normalized */
      [out addObject:@{
        @"text": top.string,
        @"x": @(b.origin.x),
        @"y": @(1.0 - b.origin.y - b.size.height),
        @"w": @(b.size.width),
        @"h": @(b.size.height),
        @"confidence": @(top.confidence),
      }];
    }
    NSData *json = [NSJSONSerialization dataWithJSONObject:out options:0 error:nil];
    fwrite(json.bytes, 1, json.length, stdout);
    fputc('\n', stdout);
  }
  return 0;
}
