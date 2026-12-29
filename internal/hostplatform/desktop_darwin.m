//go:build darwin && cgo && macdesktop

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <UserNotifications/UserNotifications.h>
#include "desktop_unix.h"

extern void agentbWindowCloseRequested(void);
extern void agentbWindowShown(void);
extern void agentbWindowPageLoaded(void);
static NSWindow *window;
static WKWebView *view;
static dispatch_semaphore_t closed;
static NSSize lastSize;

@interface AgentBWindowDelegate : NSObject <NSWindowDelegate, WKNavigationDelegate>
@property(nonatomic, strong) NSURL *origin;
@end
static AgentBWindowDelegate *delegate;
@interface AgentBApplicationDelegate : NSObject <NSApplicationDelegate>
@end
@implementation AgentBApplicationDelegate
- (NSApplicationTerminateReply)applicationShouldTerminate:(NSApplication *)sender {
    if (!window) return NSTerminateNow;
    agentbWindowCloseRequested();
    return NSTerminateCancel;
}
@end
static AgentBApplicationDelegate *applicationDelegate;

@implementation AgentBWindowDelegate
- (BOOL)windowShouldClose:(NSWindow *)sender {
    agentbWindowCloseRequested();
    return NO;
}
- (void)windowWillClose:(NSNotification *)notification {
    lastSize = window.contentView.bounds.size;
    window = nil;
    view = nil;
    delegate = nil;
    dispatch_semaphore_signal(closed);
}
- (void)webView:(WKWebView *)webView didFinishNavigation:(WKNavigation *)navigation {
    [webView callAsyncJavaScript:@"return await new Promise(resolve => { const ready = () => Boolean(document.querySelector('#app-shell button') && !document.querySelector('#chat-composer')?.hidden); if (ready()) { resolve(true); return; } const observer = new MutationObserver(() => { if (ready()) { observer.disconnect(); resolve(true); } }); observer.observe(document.body, {subtree:true, childList:true, attributes:true}); })" arguments:@{} inFrame:nil inContentWorld:WKContentWorld.pageWorld completionHandler:^(id result, NSError *error) {
        if (!error && [result respondsToSelector:@selector(boolValue)] && [result boolValue]) agentbWindowPageLoaded();
    }];
}
- (void)webView:(WKWebView *)webView decidePolicyForNavigationAction:(WKNavigationAction *)action decisionHandler:(void (^)(WKNavigationActionPolicy))decision {
    NSURL *url = action.request.URL;
    BOOL local = [url.scheme isEqual:self.origin.scheme] && [url.host isEqual:self.origin.host] && [url.port isEqual:self.origin.port];
    BOOL releaseHistory = local && [url.path isEqual:@"/api/release-history"];
    if (local && !releaseHistory && action.targetFrame) { decision(WKNavigationActionPolicyAllow); return; }
    decision(WKNavigationActionPolicyCancel);
    if (local && !releaseHistory) {
        [webView loadRequest:action.request];
    } else if (([url.scheme isEqual:@"http"] || [url.scheme isEqual:@"https"]) && url.host.length && !url.user &&
               (releaseHistory || !action.targetFrame || action.navigationType == WKNavigationTypeLinkActivated)) {
        [[NSWorkspace sharedWorkspace] openURL:url configuration:[NSWorkspaceOpenConfiguration configuration] completionHandler:^(NSRunningApplication *app, NSError *error) {
            if (!error) return;
            dispatch_async(dispatch_get_main_queue(), ^{
                if (view != webView) return;
                [webView callAsyncJavaScript:@"dispatchEvent(new CustomEvent('desktop-browser-failed', {detail: address}));"
                    arguments:@{@"address": url.absoluteString} inFrame:nil inContentWorld:WKContentWorld.pageWorld completionHandler:nil];
            });
        }];
    }
}
@end

void agentb_desktop_main(void) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
        applicationDelegate = [AgentBApplicationDelegate new];
        NSApp.delegate = applicationDelegate;
        NSMenu *menu = [NSMenu new];
        NSMenuItem *appItem = [NSMenuItem new];
        [menu addItem:appItem];
        NSMenu *appMenu = [NSMenu new];
        [appMenu addItemWithTitle:@"Quit agent_b" action:@selector(terminate:) keyEquivalent:@"q" ];
        appItem.submenu = appMenu;
        NSMenuItem *editItem = [menu addItemWithTitle:@"Edit" action:nil keyEquivalent:@"" ];
        NSMenu *edit = [[NSMenu alloc] initWithTitle:@"Edit" ];
        [edit addItemWithTitle:@"Cut" action:@selector(cut:) keyEquivalent:@"x" ];
        [edit addItemWithTitle:@"Copy" action:@selector(copy:) keyEquivalent:@"c" ];
        [edit addItemWithTitle:@"Paste" action:@selector(paste:) keyEquivalent:@"v" ];
        [edit addItemWithTitle:@"Select All" action:@selector(selectAll:) keyEquivalent:@"a" ];
        editItem.submenu = edit;
        NSApp.mainMenu = menu;
        [NSApp run];
    }
}

int agentb_webkit_available(unsigned *major, unsigned *minor, unsigned *micro) {
    NSOperatingSystemVersion version = NSProcessInfo.processInfo.operatingSystemVersion;
    *major = (unsigned)version.majorVersion; *minor = (unsigned)version.minorVersion; *micro = (unsigned)version.patchVersion;
    return NSClassFromString(@"WKWebView") != nil;
}

int agentb_webkit_run(const char *url, const char *data, const char *title, int *width, int *height) {
    (void)data;
    __block int result = 0;
    dispatch_semaphore_t finished = dispatch_semaphore_create(0);
    dispatch_async(dispatch_get_main_queue(), ^{
        @autoreleasepool {
            if (window) { result = 3; dispatch_semaphore_signal(finished); return; }
            NSURL *address = [NSURL URLWithString:[NSString stringWithUTF8String:url]];
            if (!address.host || !address.port) { result = 3; dispatch_semaphore_signal(finished); return; }
            closed = finished;
            delegate = [AgentBWindowDelegate new]; delegate.origin = address;
            NSUInteger style = NSWindowStyleMaskTitled | NSWindowStyleMaskClosable | NSWindowStyleMaskResizable | NSWindowStyleMaskMiniaturizable;
            window = [[NSWindow alloc] initWithContentRect:NSMakeRect(0, 0, *width, *height) styleMask:style backing:NSBackingStoreBuffered defer:NO];
            window.releasedWhenClosed = NO;
            window.contentMinSize = NSMakeSize(304, 254);
            window.title = [NSString stringWithUTF8String:title];
            window.delegate = delegate;
            WKWebViewConfiguration *configuration = [WKWebViewConfiguration new];
            configuration.websiteDataStore = [WKWebsiteDataStore nonPersistentDataStore];
            view = [[WKWebView alloc] initWithFrame:window.contentView.bounds configuration:configuration];
            view.navigationDelegate = delegate;
            window.contentView = view;
            [NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
            [window center];
            [view loadRequest:[NSURLRequest requestWithURL:address]];
            [window makeKeyAndOrderFront:nil];
            if (window.isVisible) agentbWindowShown();
        }
    });
    dispatch_semaphore_wait(finished, DISPATCH_TIME_FOREVER);
    if (!result && lastSize.width > 0 && lastSize.height > 0) { *width = (int)lastSize.width; *height = (int)lastSize.height; }
    return result;
}

int agentb_webkit_action(int action, const char *title) {
    __block int result = 0;
    dispatch_sync(dispatch_get_main_queue(), ^{
        if (!window) return;
        result = 1;
        switch (action) {
            case 1: [window miniaturize:nil]; break;
            case 2: [window zoom:nil]; break;
            case 3: agentbWindowCloseRequested(); break;
            case 4: [window close]; break;
            case 5: window.title = [NSString stringWithUTF8String:title]; break;
            case 6: [window makeKeyAndOrderFront:nil]; break;
            default: result = 0;
        }
    });
    return result;
}
int agentb_webkit_visible(void) {
    __block int visible;
    dispatch_sync(dispatch_get_main_queue(), ^{ visible = window != nil; });
    return visible;
}
int agentb_webkit_active(void) {
    __block int active;
    dispatch_sync(dispatch_get_main_queue(), ^{ active = window.isKeyWindow && NSApp.isActive; });
    return active;
}



int agentb_macos_notify(const char *title, const char *body) {
    @autoreleasepool {
        UNUserNotificationCenter *center = [UNUserNotificationCenter currentNotificationCenter];
        UNMutableNotificationContent *content = [UNMutableNotificationContent new];
        content.title = [NSString stringWithUTF8String:title];
        content.body = [NSString stringWithUTF8String:body];
        dispatch_semaphore_t done = dispatch_semaphore_create(0);
        __block int success = 0;
        [center requestAuthorizationWithOptions:UNAuthorizationOptionAlert completionHandler:^(BOOL granted, NSError *error) {
            if (!granted || error) { dispatch_semaphore_signal(done); return; }
            UNNotificationRequest *request = [UNNotificationRequest requestWithIdentifier:NSUUID.UUID.UUIDString content:content trigger:nil];
            [center addNotificationRequest:request withCompletionHandler:^(NSError *failure) { success = failure == nil; dispatch_semaphore_signal(done); }];
        }];
        dispatch_semaphore_wait(done, DISPATCH_TIME_FOREVER);
        return success;
    }
}
