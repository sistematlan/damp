//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include "cocoa_darwin.h"

extern void goDampTrayAction(int action);

static NSWindow *gWindow = nil;
static WKWebView *gWebView = nil;
static NSStatusItem *gStatusItem = nil;
static NSMenuItem *gStatusHeaderItem = nil;
static BOOL gForceQuit = NO;

@interface DampAppDelegate : NSObject <NSApplicationDelegate, NSWindowDelegate, WKNavigationDelegate, WKUIDelegate>
@property (nonatomic, strong) NSString *initialURL;
@end

@implementation DampAppDelegate

- (void)applicationDidFinishLaunching:(NSNotification *)notification {
	[NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];

	NSMenu *menubar = [[NSMenu alloc] init];
	NSMenuItem *appMenuItem = [[NSMenuItem alloc] init];
	[menubar addItem:appMenuItem];

	NSMenu *appMenu = [[NSMenu alloc] initWithTitle:@"DAMP"];
	[appMenu addItemWithTitle:@"Show Control Panel" action:@selector(showMainWindow:) keyEquivalent:@"o"];
	[appMenu addItem:[NSMenuItem separatorItem]];
	[appMenu addItemWithTitle:@"Hide Window" action:@selector(hideWindowAction:) keyEquivalent:@"w"];
	[appMenu addItemWithTitle:@"Reload UI" action:@selector(reloadWebView:) keyEquivalent:@"r"];
	[appMenu addItem:[NSMenuItem separatorItem]];
	[appMenu addItemWithTitle:@"Quit DAMP" action:@selector(forceQuitApp:) keyEquivalent:@"q"];
	[appMenuItem setSubmenu:appMenu];

	NSMenuItem *editMenuItem = [[NSMenuItem alloc] init];
	[menubar addItem:editMenuItem];
	NSMenu *editMenu = [[NSMenu alloc] initWithTitle:@"Edit"];
	[editMenu addItemWithTitle:@"Undo" action:@selector(undo:) keyEquivalent:@"z"];
	[editMenu addItemWithTitle:@"Redo" action:@selector(redo:) keyEquivalent:@"Z"];
	[editMenu addItem:[NSMenuItem separatorItem]];
	[editMenu addItemWithTitle:@"Cut" action:@selector(cut:) keyEquivalent:@"x"];
	[editMenu addItemWithTitle:@"Copy" action:@selector(copy:) keyEquivalent:@"c"];
	[editMenu addItemWithTitle:@"Paste" action:@selector(paste:) keyEquivalent:@"v"];
	[editMenu addItemWithTitle:@"Select All" action:@selector(selectAll:) keyEquivalent:@"a"];
	[editMenuItem setSubmenu:editMenu];

	[NSApp setMainMenu:menubar];

	NSRect frame = NSMakeRect(0, 0, 1180, 760);
	NSUInteger style = NSWindowStyleMaskTitled |
	                   NSWindowStyleMaskClosable |
	                   NSWindowStyleMaskMiniaturizable |
	                   NSWindowStyleMaskResizable;

	gWindow = [[NSWindow alloc] initWithContentRect:frame
	                                      styleMask:style
	                                        backing:NSBackingStoreBuffered
	                                          defer:NO];
	[gWindow setTitle:@"DAMP — Control Panel"];
	[gWindow setMinSize:NSMakeSize(860, 560)];
	[gWindow setAppearance:[NSAppearance appearanceNamed:NSAppearanceNameDarkAqua]];
	[gWindow setBackgroundColor:[NSColor colorWithSRGBRed:0.039 green:0.039 blue:0.059 alpha:1.0]];
	[gWindow setDelegate:self];
	[gWindow center];

	WKWebViewConfiguration *cfg = [[WKWebViewConfiguration alloc] init];
	gWebView = [[WKWebView alloc] initWithFrame:[[gWindow contentView] bounds] configuration:cfg];
	[gWebView setAutoresizingMask:(NSViewWidthSizable | NSViewHeightSizable)];
	[gWebView setNavigationDelegate:self];
	[gWebView setUIDelegate:self];
	[gWebView setValue:@NO forKey:@"drawsBackground"];

	[[gWindow contentView] addSubview:gWebView];

	NSURL *url = [NSURL URLWithString:self.initialURL];
	if (url) {
		NSURLRequest *req = [NSURLRequest requestWithURL:url
		                                     cachePolicy:NSURLRequestReloadIgnoringLocalCacheData
		                                 timeoutInterval:30.0];
		[gWebView loadRequest:req];
	}

	[gWindow makeKeyAndOrderFront:nil];
	[NSApp activateIgnoringOtherApps:YES];
}

- (BOOL)windowShouldClose:(NSWindow *)sender {
	if (gForceQuit) {
		return YES;
	}
	[sender orderOut:nil];
	return NO;
}

- (BOOL)applicationShouldHandleReopen:(NSApplication *)theApplication hasVisibleWindows:(BOOL)flag {
	if (!flag && gWindow != nil) {
		[gWindow makeKeyAndOrderFront:nil];
	}
	[NSApp activateIgnoringOtherApps:YES];
	return YES;
}

- (WKWebView *)webView:(WKWebView *)webView
createWebViewWithConfiguration:(WKWebViewConfiguration *)configuration
   forNavigationAction:(WKNavigationAction *)navigationAction
        windowFeatures:(WKWindowFeatures *)windowFeatures {
	if (navigationAction.targetFrame == nil && navigationAction.request.URL != nil) {
		[[NSWorkspace sharedWorkspace] openURL:navigationAction.request.URL];
	}
	return nil;
}

- (void)webView:(WKWebView *)webView
decidePolicyForNavigationAction:(WKNavigationAction *)navigationAction
decisionHandler:(void (^)(WKNavigationActionPolicy))decisionHandler {
	NSURL *u = navigationAction.request.URL;
	if (u != nil && navigationAction.navigationType == WKNavigationTypeLinkActivated) {
		NSURL *base = [NSURL URLWithString:self.initialURL];
		NSString *uHost = [u.host lowercaseString] ?: @"";
		NSString *bHost = [base.host lowercaseString] ?: @"127.0.0.1";
		NSNumber *uPort = u.port ?: ([u.scheme.lowercaseString isEqualToString:@"https"] ? @443 : @80);
		NSNumber *bPort = base.port ?: @9200;
		BOOL sameOrigin = [uHost isEqualToString:bHost] && [uPort isEqualToNumber:bPort] &&
		                  [[u.scheme lowercaseString] isEqualToString:[base.scheme lowercaseString]];
		if (!sameOrigin) {
			[[NSWorkspace sharedWorkspace] openURL:u];
			decisionHandler(WKNavigationActionPolicyCancel);
			return;
		}
	}
	decisionHandler(WKNavigationActionPolicyAllow);
}

- (void)webView:(WKWebView *)webView
runJavaScriptAlertPanelWithMessage:(NSString *)message
initiatedByFrame:(WKFrameInfo *)frame
completionHandler:(void (^)(void))completionHandler {
	NSAlert *alert = [[NSAlert alloc] init];
	[alert setMessageText:@"DAMP"];
	[alert setInformativeText:(message ?: @"")];
	[alert addButtonWithTitle:@"OK"];
	[alert runModal];
	completionHandler();
}

- (void)webView:(WKWebView *)webView
runJavaScriptConfirmPanelWithMessage:(NSString *)message
initiatedByFrame:(WKFrameInfo *)frame
completionHandler:(void (^)(BOOL))completionHandler {
	NSAlert *alert = [[NSAlert alloc] init];
	[alert setMessageText:@"DAMP"];
	[alert setInformativeText:(message ?: @"")];
	[alert addButtonWithTitle:@"OK"];
	[alert addButtonWithTitle:@"Cancel"];
	NSModalResponse resp = [alert runModal];
	completionHandler(resp == NSAlertFirstButtonReturn);
}

- (void)showMainWindow:(id)sender {
	if (gWindow != nil) {
		[gWindow makeKeyAndOrderFront:nil];
		[NSApp activateIgnoringOtherApps:YES];
	}
}

- (void)hideWindowAction:(id)sender {
	if (gWindow != nil) {
		[gWindow orderOut:nil];
	}
}

- (void)reloadWebView:(id)sender {
	if (gWebView != nil) {
		[gWebView reload];
	}
}

- (void)trayStartServers:(id)sender {
	goDampTrayAction(1);
}

- (void)trayEcoMode:(id)sender {
	goDampTrayAction(2);
}

- (void)trayStopServers:(id)sender {
	goDampTrayAction(3);
}

- (void)forceQuitApp:(id)sender {
	gForceQuit = YES;
	[NSApp terminate:nil];
}

@end

static void setupStatusItem(DampAppDelegate *delegate, const void *pngBytes, int pngLen, const char *initialStatus) {
	gStatusItem = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];
	if (pngBytes != NULL && pngLen > 0) {
		NSData *data = [NSData dataWithBytes:pngBytes length:pngLen];
		NSImage *img = [[NSImage alloc] initWithData:data];
		if (img != nil) {
			[img setSize:NSMakeSize(18, 18)];
			[gStatusItem.button setImage:img];
		}
	} else {
		[gStatusItem.button setTitle:@"DAMP"];
	}
	[gStatusItem.button setToolTip:@"DAMP — Local Web Stack Control Panel"];

	NSMenu *trayMenu = [[NSMenu alloc] initWithTitle:@"DAMP"];
	NSString *hdr = [NSString stringWithUTF8String:(initialStatus ? initialStatus : "DAMP")];
	gStatusHeaderItem = [[NSMenuItem alloc] initWithTitle:hdr action:nil keyEquivalent:@""];
	[gStatusHeaderItem setEnabled:NO];
	[trayMenu addItem:gStatusHeaderItem];
	[trayMenu addItem:[NSMenuItem separatorItem]];

	NSMenuItem *openItem = [[NSMenuItem alloc] initWithTitle:@"Open Control Panel" action:@selector(showMainWindow:) keyEquivalent:@""];
	[openItem setTarget:delegate];
	[trayMenu addItem:openItem];

	NSMenuItem *startItem = [[NSMenuItem alloc] initWithTitle:@"▶ Start Native Servers" action:@selector(trayStartServers:) keyEquivalent:@""];
	[startItem setTarget:delegate];
	[trayMenu addItem:startItem];

	NSMenuItem *ecoItem = [[NSMenuItem alloc] initWithTitle:@"⚡ Eco / Meet Mode (Free RAM)" action:@selector(trayEcoMode:) keyEquivalent:@""];
	[ecoItem setTarget:delegate];
	[trayMenu addItem:ecoItem];

	NSMenuItem *stopItem = [[NSMenuItem alloc] initWithTitle:@"■ Stop All Servers" action:@selector(trayStopServers:) keyEquivalent:@""];
	[stopItem setTarget:delegate];
	[trayMenu addItem:stopItem];

	[trayMenu addItem:[NSMenuItem separatorItem]];

	NSMenuItem *quitItem = [[NSMenuItem alloc] initWithTitle:@"Quit DAMP" action:@selector(forceQuitApp:) keyEquivalent:@"q"];
	[quitItem setTarget:delegate];
	[trayMenu addItem:quitItem];

	[gStatusItem setMenu:trayMenu];
}

void dampRunCocoaDesktop(const char *urlStr, const void *pngBytes, int pngLen, const char *initialStatus) {
	@autoreleasepool {
		[NSApplication sharedApplication];
		DampAppDelegate *delegate = [[DampAppDelegate alloc] init];
		delegate.initialURL = [NSString stringWithUTF8String:urlStr];
		[NSApp setDelegate:delegate];
		setupStatusItem(delegate, pngBytes, pngLen, initialStatus);
		[NSApp run];
	}
}

void dampUpdateCocoaTrayAndRefresh(const char *statusStr, int reloadPage) {
	NSString *st = statusStr ? [NSString stringWithUTF8String:statusStr] : nil;
	dispatch_async(dispatch_get_main_queue(), ^{
		if (gStatusHeaderItem != nil && st != nil) {
			[gStatusHeaderItem setTitle:st];
		}
		if (reloadPage && gWebView != nil) {
			[gWebView evaluateJavaScript:@"if(typeof renderOverview==='function' && currentView==='/'){renderOverview(document.getElementById('view'));}" completionHandler:nil];
		}
	});
}
