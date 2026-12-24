//go:build darwin && cgo && macdesktop

#import <ServiceManagement/ServiceManagement.h>

static BOOL login_app_unregistered(SMAppServiceStatus state) {
    if (state == SMAppServiceStatusNotRegistered) return YES;
    // A fresh app launched by its executable can reach Settings before Launch Services knows it.
    return state == SMAppServiceStatusNotFound &&
           [NSBundle.mainBundle.bundleURL.pathExtension isEqualToString:@"app"];
}

int agentb_signin_state(void) {
    @autoreleasepool {
        SMAppServiceStatus state = SMAppService.mainAppService.status;
        if (login_app_unregistered(state)) return 0;
        switch (state) {
            case SMAppServiceStatusEnabled: return 1;
            case SMAppServiceStatusRequiresApproval: return 2;
            default: return -1;
        }
    }
}

int agentb_signin_set(int enabled) {
    @autoreleasepool {
        SMAppService *service = SMAppService.mainAppService;
        SMAppServiceStatus state = service.status;
        if (enabled && state == SMAppServiceStatusRequiresApproval) return 2;
        if ((enabled && state == SMAppServiceStatusEnabled) ||
            (!enabled && login_app_unregistered(state))) return 0;

        BOOL changed = enabled ? [service registerAndReturnError:NULL] : [service unregisterAndReturnError:NULL];
        if (enabled && service.status == SMAppServiceStatusRequiresApproval) return 2;
        return changed ? 0 : -1;
    }
}
