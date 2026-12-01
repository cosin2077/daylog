//go:build darwin && cgo

#import <Foundation/Foundation.h>
#import <AppKit/AppKit.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>
#import <CoreGraphics/CoreGraphics.h>
#import <ImageIO/ImageIO.h>
#import <IOKit/ps/IOPowerSources.h>
#import <IOKit/ps/IOPSKeys.h>
#import <Security/Security.h>
#import <LocalAuthentication/LocalAuthentication.h>
#import <pthread.h>

static void frontmostWindowInfo(NSString **outApp, NSString **outTitle) {
    // NSWorkspace caches the active application in a CLI without an AppKit
    // event loop. Query WindowServer each time instead; no AX permission,
    // event tap, screenshot, or permanent helper process is required.
    NSString *app=@"";
    NSString *title=@"";
    pid_t frontPID=0;
    NSArray *windows=CFBridgingRelease(CGWindowListCopyWindowInfo(kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements,kCGNullWindowID));
    for(NSDictionary *window in windows) {
        if([window[(__bridge NSString *)kCGWindowLayer] intValue]!=0) continue;
        if([window[(__bridge NSString *)kCGWindowAlpha] doubleValue]<=0) continue;
        CGRect bounds=CGRectZero;
        if(!CGRectMakeWithDictionaryRepresentation((__bridge CFDictionaryRef)window[(__bridge NSString *)kCGWindowBounds],&bounds) || bounds.size.width<=1 || bounds.size.height<=1) continue;
        pid_t pid=[window[(__bridge NSString *)kCGWindowOwnerPID] intValue];
        if(frontPID==0) {
            NSString *bundle=[NSRunningApplication runningApplicationWithProcessIdentifier:pid].bundleIdentifier;
            if(!bundle.length) continue;
            frontPID=pid;
            app=bundle;
        }
        if(pid==frontPID) {
            NSString *name=window[(__bridge NSString *)kCGWindowName];
            if([name isKindOfClass:NSString.class] && name.length) {
                title=name;
                break;
            }
        }
    }
    if(outApp) *outApp=app;
    if(outTitle) *outTitle=title;
}

static NSString *frontmost(void) {
    NSString *app=@"";
    frontmostWindowInfo(&app, NULL);
    return app;
}

char *dg_environment(void) {
    @autoreleasepool {
        BOOL battery=NO; int percent=-1;
        CFTypeRef info=IOPSCopyPowerSourcesInfo();
        CFArrayRef sources=info?IOPSCopyPowerSourcesList(info):NULL;
        if(sources) {
            for(CFIndex i=0;i<CFArrayGetCount(sources);i++) {
                NSDictionary *source=(__bridge NSDictionary *)IOPSGetPowerSourceDescription(info,CFArrayGetValueAtIndex(sources,i));
                if(![source[@kIOPSTypeKey] isEqualToString:@kIOPSInternalBatteryType]) continue;
                battery=[source[@kIOPSPowerSourceStateKey] isEqualToString:@kIOPSBatteryPowerValue];
                int max=[source[@kIOPSMaxCapacityKey] intValue];
                if(max>0) percent=100*[source[@kIOPSCurrentCapacityKey] intValue]/max;
            }
            CFRelease(sources);
        }
        if(info) CFRelease(info);
        NSDictionary *session=CFBridgingRelease(CGSessionCopyCurrentDictionary());
        BOOL locked=[session[@"CGSSessionScreenIsLocked"] boolValue] || (session && ![session[(__bridge NSString *)kCGSessionOnConsoleKey] boolValue]);
        NSString *frontApp=@"";
        NSString *frontTitle=@"";
        frontmostWindowInfo(&frontApp, &frontTitle);
        NSDictionary *env=@{
            @"app":frontApp,
            @"window_title":frontTitle,
            @"idle_seconds":@(CGEventSourceSecondsSinceLastEventType(kCGEventSourceStateHIDSystemState,kCGAnyInputEventType)),
            @"screen_off":(CGDisplayIsAsleep(CGMainDisplayID()) || CGMainDisplayID()==0)?@YES:@NO,
            @"locked":locked?@YES:@NO, @"on_battery":battery?@YES:@NO, @"battery_percent":@(percent),
            @"low_power":NSProcessInfo.processInfo.lowPowerModeEnabled?@YES:@NO,
            @"thermal":@(NSProcessInfo.processInfo.thermalState),
            @"screen_permission":CGPreflightScreenCaptureAccess()?@YES:@NO
        };
        NSData *data=[NSJSONSerialization dataWithJSONObject:env options:0 error:nil];
        if(!data)return NULL;
        char *out=malloc(data.length+1);if(!out)return NULL;
        memcpy(out,data.bytes,data.length);out[data.length]=0;return out;
    }
}

static BOOL appBlocked(NSArray *blocked, NSString *app) {
    if(!app.length) return NO;
    for(NSString *candidate in blocked) {
        if([[candidate stringByTrimmingCharactersInSet:NSCharacterSet.whitespaceAndNewlineCharacterSet] caseInsensitiveCompare:app]==NSOrderedSame) return YES;
    }
    return NO;
}

int dg_capture(int height,int quality,unsigned int windowID,const char *blockedJSON,void **bytes,int *length) {
    @autoreleasepool {
        pthread_set_qos_class_self_np(QOS_CLASS_UTILITY,0);
        if(!CGPreflightScreenCaptureAccess())return 1;
        NSData *raw=[NSData dataWithBytes:blockedJSON length:strlen(blockedJSON)];
        NSArray *blocked=[NSJSONSerialization JSONObjectWithData:raw options:0 error:nil];
        if(![blocked isKindOfClass:NSArray.class])blocked=@[];
        NSString *app=frontmost();
        if(blocked.count && (app.length==0 || appBlocked(blocked,app)))return 4;
        dispatch_semaphore_t done=dispatch_semaphore_create(0);
        __block int result=3; __block NSData *jpeg=nil;
        [SCShareableContent getShareableContentExcludingDesktopWindows:NO onScreenWindowsOnly:YES completionHandler:^(SCShareableContent *content,NSError *error) {
            if(error || !content){dispatch_semaphore_signal(done);return;}
            NSString *current=frontmost();
            if(blocked.count && (current.length==0 || appBlocked(blocked,current))){result=4;dispatch_semaphore_signal(done);return;}
            SCDisplay *primary=nil;
            for(SCDisplay *display in content.displays){if(display.displayID==CGMainDisplayID()){primary=display;break;}}
            if(!primary || primary.width<=0 || primary.height<=0){result=5;dispatch_semaphore_signal(done);return;}
            NSMutableArray *excluded=[NSMutableArray array];
            for(SCRunningApplication *running in content.applications) {
                if(appBlocked(blocked,running.bundleIdentifier) || [running.bundleIdentifier isEqualToString:@"io.daylog.agent"]) [excluded addObject:running];
            }
            SCContentFilter *filter=nil;
            double width=primary.width,sourceHeight=primary.height;
            if(windowID) {
                SCWindow *target=nil;
                for(SCWindow *window in content.windows){if(window.windowID==windowID){target=window;break;}}
                if(!target){result=5;dispatch_semaphore_signal(done);return;}
                if((blocked.count && (!target.owningApplication.bundleIdentifier.length || appBlocked(blocked,target.owningApplication.bundleIdentifier)))){result=4;dispatch_semaphore_signal(done);return;}
                filter=[[SCContentFilter alloc] initWithDesktopIndependentWindow:target];
                width=target.frame.size.width;sourceHeight=target.frame.size.height;
            } else {
                filter=[[SCContentFilter alloc] initWithDisplay:primary excludingApplications:excluded exceptingWindows:@[]];
            }
            if(width<=0 || sourceHeight<=0){result=5;dispatch_semaphore_signal(done);return;}
            double scale=MIN((double)height/sourceHeight,1920.0/width);
            SCStreamConfiguration *configuration=[SCStreamConfiguration new];
            configuration.width=MAX(2,((int)(width*scale)/2)*2);
            configuration.height=MAX(2,((int)(sourceHeight*scale)/2)*2);
            configuration.showsCursor=NO;configuration.scalesToFit=YES;
            [SCScreenshotManager captureImageWithFilter:filter configuration:configuration completionHandler:^(CGImageRef image,NSError *captureError) {
                NSString *after=frontmost();
                if(blocked.count && (after.length==0 || appBlocked(blocked,after))){result=4;dispatch_semaphore_signal(done);return;}
                if(image && !captureError) {
                    pthread_set_qos_class_self_np(QOS_CLASS_UTILITY,0);
                    NSMutableData *data=[NSMutableData data];
                    CGImageDestinationRef destination=CGImageDestinationCreateWithData((__bridge CFMutableDataRef)data,CFSTR("public.jpeg"),1,NULL);
                    if(destination) {
                        NSDictionary *options=@{(__bridge NSString *)kCGImageDestinationLossyCompressionQuality:@((double)quality/100)};
                        CGImageDestinationAddImage(destination,image,(__bridge CFDictionaryRef)options);
                        if(CGImageDestinationFinalize(destination)){jpeg=data;result=0;}
                        CFRelease(destination);
                    }
                }
                dispatch_semaphore_signal(done);
            }];
        }];
        if(dispatch_semaphore_wait(done,dispatch_time(DISPATCH_TIME_NOW,10*NSEC_PER_SEC))!=0)return 2;
        if(result)return result;
        if(jpeg.length==0 || jpeg.length>2*1024*1024)return 3;
        *bytes=malloc(jpeg.length);if(!*bytes)return 3;
        memcpy(*bytes,jpeg.bytes,jpeg.length);*length=(int)jpeg.length;return 0;
    }
}

char *dg_windows(void) {
    @autoreleasepool {
        if(!CGPreflightScreenCaptureAccess())return NULL;
        dispatch_semaphore_t done=dispatch_semaphore_create(0);
        __block NSData *data=nil;
        [SCShareableContent getShareableContentExcludingDesktopWindows:NO onScreenWindowsOnly:YES completionHandler:^(SCShareableContent *content,NSError *error){
            if(content && !error){NSMutableArray *windows=[NSMutableArray array];for(SCWindow *window in content.windows){if(window.owningApplication && window.frame.size.width>100 && window.frame.size.height>100)[windows addObject:@{@"id":@(window.windowID),@"app":window.owningApplication.bundleIdentifier?:@"",@"title":window.title?:@""}];}data=[NSJSONSerialization dataWithJSONObject:windows options:0 error:nil];}
            dispatch_semaphore_signal(done);
        }];
        if(dispatch_semaphore_wait(done,dispatch_time(DISPATCH_TIME_NOW,10*NSEC_PER_SEC))!=0 || !data)return NULL;
        char *out=malloc(data.length+1);if(!out)return NULL;memcpy(out,data.bytes,data.length);out[data.length]=0;return out;
    }
}

int dg_permission(void){return CGRequestScreenCaptureAccess();}
static NSDictionary *secretQuery(void){return @{(__bridge id)kSecClass:(__bridge id)kSecClassGenericPassword,(__bridge id)kSecAttrService:@"io.daylog.agent.api",(__bridge id)kSecAttrAccount:@"api-key"};}
int dg_secret_set(const char *value) {
    @autoreleasepool {
        NSData *data=[NSData dataWithBytes:value length:strlen(value)];
        NSDictionary *changes=@{(__bridge id)kSecValueData:data};
        OSStatus status=SecItemUpdate((__bridge CFDictionaryRef)secretQuery(),(__bridge CFDictionaryRef)changes);
        if(status==errSecItemNotFound){NSMutableDictionary *item=[secretQuery() mutableCopy];item[(__bridge id)kSecValueData]=data;status=SecItemAdd((__bridge CFDictionaryRef)item,NULL);}
        return status==errSecSuccess?0:1;
    }
}
char *dg_secret_get(void) {
    @autoreleasepool {
        NSMutableDictionary *query=[secretQuery() mutableCopy];query[(__bridge id)kSecReturnData]=@YES;
        LAContext *auth=[LAContext new];auth.interactionNotAllowed=YES;query[(__bridge id)kSecUseAuthenticationContext]=auth;
        CFTypeRef value=NULL;if(SecItemCopyMatching((__bridge CFDictionaryRef)query,&value)!=errSecSuccess)return NULL;
        NSData *data=CFBridgingRelease(value);char *out=malloc(data.length+1);if(!out)return NULL;
        memcpy(out,data.bytes,data.length);out[data.length]=0;return out;
    }
}
int dg_secret_delete(void){@autoreleasepool{OSStatus status=SecItemDelete((__bridge CFDictionaryRef)secretQuery());return status==errSecSuccess||status==errSecItemNotFound?0:1;}}

static NSDictionary *namedSecretQuery(const char *name){return @{(__bridge id)kSecClass:(__bridge id)kSecClassGenericPassword,(__bridge id)kSecAttrService:@"io.daylog.agent.integrations",(__bridge id)kSecAttrAccount:[NSString stringWithUTF8String:name]};}
int dg_named_secret_set(const char *name,const char *value) {
    @autoreleasepool {
        NSData *data=[NSData dataWithBytes:value length:strlen(value)];
        NSDictionary *changes=@{(__bridge id)kSecValueData:data};
        OSStatus status=SecItemUpdate((__bridge CFDictionaryRef)namedSecretQuery(name),(__bridge CFDictionaryRef)changes);
        if(status==errSecItemNotFound){NSMutableDictionary *item=[namedSecretQuery(name) mutableCopy];item[(__bridge id)kSecValueData]=data;status=SecItemAdd((__bridge CFDictionaryRef)item,NULL);}
        return status==errSecSuccess?0:1;
    }
}
char *dg_named_secret_get(const char *name) {
    @autoreleasepool {
        NSMutableDictionary *query=[namedSecretQuery(name) mutableCopy];query[(__bridge id)kSecReturnData]=@YES;LAContext *auth=[LAContext new];auth.interactionNotAllowed=YES;query[(__bridge id)kSecUseAuthenticationContext]=auth;
        CFTypeRef value=NULL;if(SecItemCopyMatching((__bridge CFDictionaryRef)query,&value)!=errSecSuccess)return NULL;
        NSData *data=CFBridgingRelease(value);char *out=malloc(data.length+1);if(!out)return NULL;
        memcpy(out,data.bytes,data.length);out[data.length]=0;return out;
    }
}
int dg_named_secret_delete(const char *name){@autoreleasepool{OSStatus status=SecItemDelete((__bridge CFDictionaryRef)namedSecretQuery(name));return status==errSecSuccess||status==errSecItemNotFound?0:1;}}
