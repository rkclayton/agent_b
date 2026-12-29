//go:build darwin && cgo && macdesktop

#import <CoreGraphics/CoreGraphics.h>

int agentb_screen_preflight(void) {
    return CGPreflightScreenCaptureAccess() ? 1 : 0;
}