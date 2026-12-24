//go:build darwin && cgo && macdesktop

#import <ServiceManagement/ServiceManagement.h>

int agentb_signin_state(void) {
    @autoreleasepool {
        switch (SMAppService.mainAppService.status) {
            case SMAppServiceStatusNotRegistered: return 0;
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
            (!enabled && state == SMAppServiceStatusNotRegistered)) return 0;

        BOOL changed = enabled ? [service registerAndReturnError:NULL] : [service unregisterAndReturnError:NULL];
        if (enabled && service.status == SMAppServiceStatusRequiresApproval) return 2;
        return changed ? 0 : -1;
    }
}
