//go:build darwin

package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestAllEmbeddedNativeHelpersCompile(t *testing.T) {
	tmpDir := t.TempDir()
	for _, spec := range allHelperSpecs() {
		spec := spec
		t.Run(spec.sourceName, func(t *testing.T) {
			source, err := nativeSources.ReadFile(spec.sourceName)
			if err != nil {
				t.Fatalf("read embedded source %s: %v", spec.sourceName, err)
			}
			ext := filepath.Ext(spec.sourceName)
			if ext == "" {
				ext = ".m"
			}
			srcPath := filepath.Join(tmpDir, spec.prefix+ext)
			if err := os.WriteFile(srcPath, source, 0o600); err != nil {
				t.Fatalf("write temp source: %v", err)
			}
			binPath := filepath.Join(tmpDir, spec.prefix)
			compiler := spec.compiler
			if compiler == "" {
				compiler = "clang"
			}
			args := append(append([]string{}, spec.flags...), srcPath, "-o", binPath)
			cmd := exec.Command(compiler, args...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("compile %s (%s) failed: %v\n%s", spec.sourceName, compiler, err, string(out))
			}
			if !isExecutableFile(binPath) {
				t.Fatalf("compiled helper %s is not executable", binPath)
			}
		})
	}
}

func TestIosAxShouldFetchChildrenForSliderAndBottomSheet(t *testing.T) {
	specs := []*helperSpec{iosAxHelperSpec, iosDriverHelperSpec}
	for _, spec := range specs {
		spec := spec
		t.Run(spec.sourceName, func(t *testing.T) {
			tmpDir := t.TempDir()
			source, err := nativeSources.ReadFile(spec.sourceName)
			if err != nil {
				t.Fatalf("read %s: %v", spec.sourceName, err)
			}
			srcPath := filepath.Join(tmpDir, "helper_under_test.m")
			if err := os.WriteFile(srcPath, source, 0o600); err != nil {
				t.Fatalf("write temp source: %v", err)
			}

			harness := fmt.Sprintf(`
#define main mote_helper_main
#include %q
#undef main

static int checkCase(const char *name, NSDictionary *attrs, BOOL expected) {
  BOOL got = shouldFetchChildrenForNode(attrs);
  if (got != expected) {
    fprintf(stderr, "FAIL %%s: got %%d, want %%d\n", name, (int)got, (int)expected);
    return 1;
  }
  return 0;
}

int main(void) {
  @autoreleasepool {
    CGRect nonZero = CGRectMake(0, 400, 393, 452);
    CGRect zeroRect = CGRectZero;
    NSValue *frameVal = [NSValue valueWithBytes:&nonZero objCType:@encode(CGRect)];
    NSValue *zeroVal = [NSValue valueWithBytes:&zeroRect objCType:@encode(CGRect)];

    int failures = 0;
    failures += checkCase("AXSlider Bottom Sheet (isElement=YES)", @{
      @(kAXPAttrRole): @(13),
      @(kAXPAttrDescription): @"Bottom Sheet",
      @(kAXPAttrIsElement): @YES,
      @(kAXPAttrFrame): frameVal,
    }, YES);
    failures += checkCase("AXSlider Bottom sheet handle (isElement=YES)", @{
      @(kAXPAttrRole): @(13),
      @(kAXPAttrDescription): @"Bottom sheet handle",
      @(kAXPAttrIsElement): @YES,
      @(kAXPAttrFrame): frameVal,
    }, YES);
    failures += checkCase("AXSlider generic (isElement=YES, zero frame)", @{
      @(kAXPAttrRole): @(13),
      @(kAXPAttrIsElement): @YES,
      @(kAXPAttrFrame): zeroVal,
    }, YES);
    failures += checkCase("AXSheet (isElement=YES)", @{
      @(kAXPAttrRole): @(20),
      @(kAXPAttrIsElement): @YES,
      @(kAXPAttrFrame): frameVal,
    }, YES);
    failures += checkCase("AXButton labeled Bottom Sheet (isElement=YES)", @{
      @(kAXPAttrRole): @(2),
      @(kAXPAttrDescription): @"Bottom Sheet",
      @(kAXPAttrIsElement): @YES,
      @(kAXPAttrFrame): frameVal,
    }, YES);
    failures += checkCase("AXButton labeled Bottom sheet handle (isElement=YES)", @{
      @(kAXPAttrRole): @(2),
      @(kAXPAttrDescription): @"Bottom sheet handle",
      @(kAXPAttrIsElement): @YES,
      @(kAXPAttrFrame): frameVal,
    }, YES);
    failures += checkCase("AXButton atomic leaf (Add flight)", @{
      @(kAXPAttrRole): @(2),
      @(kAXPAttrDescription): @"Add flight",
      @(kAXPAttrIsElement): @YES,
      @(kAXPAttrFrame): frameVal,
    }, NO);
    failures += checkCase("AXStaticText atomic leaf (EK123)", @{
      @(kAXPAttrRole): @(14),
      @(kAXPAttrDescription): @"EK123",
      @(kAXPAttrIsElement): @YES,
      @(kAXPAttrFrame): frameVal,
    }, NO);
    failures += checkCase("AXTextField atomic leaf", @{
      @(kAXPAttrRole): @(15),
      @(kAXPAttrDescription): @"Search",
      @(kAXPAttrIsElement): @YES,
      @(kAXPAttrFrame): frameVal,
    }, NO);
    failures += checkCase("AXGroup container (zero frame)", @{
      @(kAXPAttrRole): @(5),
      @(kAXPAttrIsElement): @YES,
      @(kAXPAttrFrame): zeroVal,
    }, YES);
    return failures == 0 ? 0 : 1;
  }
}
`, srcPath)

			harnessPath := filepath.Join(tmpDir, "ax_harness.m")
			if err := os.WriteFile(harnessPath, []byte(harness), 0o600); err != nil {
				t.Fatalf("write harness: %v", err)
			}
			binPath := filepath.Join(tmpDir, "ax_harness")
			args := append(append([]string{}, spec.flags...), harnessPath, "-o", binPath)
			cmd := exec.Command("clang", args...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("compile harness for %s failed: %v\n%s", spec.sourceName, err, string(out))
			}
			runCmd := exec.Command(binPath)
			if out, err := runCmd.CombinedOutput(); err != nil {
				t.Fatalf("harness for %s failed: %v\n%s", spec.sourceName, err, string(out))
			}
		})
	}
}
