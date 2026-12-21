#import <CommonCrypto/CommonDigest.h>
#import <CommonCrypto/CommonHMAC.h>
#import <CoreGraphics/CoreGraphics.h>
#import <Foundation/Foundation.h>
#import <Security/Security.h>
#import <dlfcn.h>
#import <errno.h>
#import <fcntl.h>
#import <mach-o/dyld.h>
#import <mach-o/loader.h>
#import <pthread.h>
#import <stdio.h>
#import <stdlib.h>
#import <string.h>
#import <sys/resource.h>
#import <sys/stat.h>
#import <sys/sysctl.h>
#import <sys/xattr.h>
#import <unistd.h>

typedef int (*KongMainFn)(int argc, char *argv[]);

static NSString *const kHostKeyService = @"com.kong.creation.hostkey";
static NSString *const kTestKeyHexEnv = @"KONG_CREATION_TEST_HOST_KEY_HEX";

static void raiseOpenFileLimit(void) {
    struct rlimit lim;
    if (getrlimit(RLIMIT_NOFILE, &lim) != 0) {
        return;
    }
    uint32_t maxPerProc = 0;
    size_t len = sizeof(maxPerProc);
    rlim_t target = 65536;
    if (sysctlbyname("kern.maxfilesperproc", &maxPerProc, &len, NULL, 0) == 0 && maxPerProc > 0) {
        target = (rlim_t)maxPerProc;
    }
    if (lim.rlim_max != RLIM_INFINITY && target > lim.rlim_max) {
        target = lim.rlim_max;
    }
    if (lim.rlim_cur < target) {
        lim.rlim_cur = target;
        (void)setrlimit(RLIMIT_NOFILE, &lim);
    }
}

static NSString *resolveContentsDir(void) {
    uint32_t size = 0;
    _NSGetExecutablePath(NULL, &size);
    NSMutableData *buf = [NSMutableData dataWithLength:size + 1];
    if (_NSGetExecutablePath((char *)buf.mutableBytes, &size) == 0) {
        char realBuf[PATH_MAX];
        if (realpath((const char *)buf.bytes, realBuf) != NULL) {
            NSString *exePath = [NSString stringWithUTF8String:realBuf];
            return [[exePath stringByDeletingLastPathComponent] stringByDeletingLastPathComponent];
        }
    }
    return [[[NSBundle mainBundle] bundlePath] stringByAppendingPathComponent:@"Contents"];
}

static NSString *resolveStateDir(void) {
    const char *envDir = getenv("KONG_STATE_DIR");
    if (envDir != NULL && envDir[0] != '\0') {
        NSString *raw = [NSString stringWithUTF8String:envDir];
        return [raw stringByStandardizingPath];
    }
    NSArray<NSString *> *paths = NSSearchPathForDirectoriesInDomains(NSApplicationSupportDirectory, NSUserDomainMask, YES);
    NSString *base = paths.firstObject ?: [NSHomeDirectory() stringByAppendingPathComponent:@"Library/Application Support"];
    return [base stringByAppendingPathComponent:@"Kong"];
}

static NSString *readOwnTeamID(void) {
    SecCodeRef selfCode = NULL;
    if (SecCodeCopySelf(kSecCSDefaultFlags, &selfCode) != errSecSuccess || selfCode == NULL) {
        return @"";
    }
    CFDictionaryRef info = NULL;
    OSStatus st = SecCodeCopySigningInformation(selfCode, kSecCSSigningInformation, &info);
    CFRelease(selfCode);
    if (st != errSecSuccess || info == NULL) {
        return @"";
    }
    NSDictionary *dict = CFBridgingRelease(info);
    NSString *team = dict[(__bridge NSString *)kSecCodeInfoTeamIdentifier];
    return [team isKindOfClass:[NSString class]] ? team : @"";
}

static BOOL isOwnedPrivateDir(NSString *path) {
    struct stat st;
    if (lstat(path.fileSystemRepresentation, &st) != 0) {
        return NO;
    }
    if (!S_ISDIR(st.st_mode) || S_ISLNK(st.st_mode)) {
        return NO;
    }
    if (st.st_uid != getuid()) {
        return NO;
    }
    if ((st.st_mode & (S_IRWXG | S_IRWXO)) != 0) {
        return NO;
    }
    return YES;
}

static NSData *readRegularNoFollowData(NSString *path, size_t maxBytes) {
    int fd = open(path.fileSystemRepresentation, O_RDONLY | O_NOFOLLOW | O_CLOEXEC);
    if (fd < 0) {
        return nil;
    }
    struct stat fst;
    if (fstat(fd, &fst) != 0 || !S_ISREG(fst.st_mode) || fst.st_uid != getuid() || (size_t)fst.st_size > maxBytes) {
        close(fd);
        return nil;
    }
    NSMutableData *out = [NSMutableData dataWithLength:(NSUInteger)fst.st_size];
    size_t total = 0;
    while (total < (size_t)fst.st_size) {
        ssize_t n = read(fd, (uint8_t *)out.mutableBytes + total, (size_t)fst.st_size - total);
        if (n <= 0) {
            if (n < 0 && errno == EINTR) {
                continue;
            }
            close(fd);
            return nil;
        }
        total += (size_t)n;
    }
    close(fd);
    return out;
}

static NSDictionary *readJSONDictNoFollow(NSString *path, size_t maxBytes) {
    NSData *data = readRegularNoFollowData(path, maxBytes);
    if (data == nil) {
        return nil;
    }
    id obj = [NSJSONSerialization JSONObjectWithData:data options:0 error:nil];
    return [obj isKindOfClass:[NSDictionary class]] ? (NSDictionary *)obj : nil;
}

static NSString *resolvePreferencesPath(void) {
    const char *override = getenv("KONG_PREFERENCES_PATH");
    if (override != NULL && override[0] != '\0') {
        NSString *dir = [[NSString stringWithUTF8String:override] stringByDeletingLastPathComponent];
        return [dir stringByAppendingPathComponent:@"client-preferences.json"];
    }
    NSArray<NSString *> *paths = NSSearchPathForDirectoriesInDomains(NSApplicationSupportDirectory, NSUserDomainMask, YES);
    NSString *base = paths.firstObject ?: [NSHomeDirectory() stringByAppendingPathComponent:@"Library/Application Support"];
    return [[base stringByAppendingPathComponent:@"Kong"] stringByAppendingPathComponent:@"client-preferences.json"];
}

static BOOL metalHUDEnabledInPreferences(void) {
    NSDictionary *preferences = readJSONDictNoFollow(resolvePreferencesPath(), 4 * 1024 * 1024);
    NSDictionary *developer = preferences[@"developer"];
    if (![developer isKindOfClass:[NSDictionary class]]) {
        return NO;
    }
    NSNumber *enabled = developer[@"metalHUD"];
    return [enabled isKindOfClass:[NSNumber class]] && enabled.boolValue;
}

// libMTLHud is not reliable on Apple's paravirtual GPU. Its encoder counter
// sampling path crashes the process while Metal initializes. The VM still
// reports the Metal performance HUD classes, so the hardware model is the
// distinction available before Kong and Metal are loaded.
static BOOL metalHUDGPUIsSupported(void) {
    char model[128] = {0};
    size_t size = sizeof(model) - 1;
    if (sysctlbyname("hw.model", model, &size, NULL, 0) != 0) {
        return YES;
    }
    model[sizeof(model) - 1] = '\0';
    return strncmp(model, "VirtualMac", strlen("VirtualMac")) != 0;
}

// libMTLHud is loaded when Metal initializes, so decide before dlopen loads
// Kong. Keeping the default launch free of MTL_HUD_ENABLED avoids the system
// library's Apple Paravirt GPU deadlock; enabling the Labs setting opts into
// it on the next client launch.
static void applyMetalHUDLaunchEnvironment(BOOL enabled) {
    if (!enabled) {
        unsetenv("MTL_HUD_ENABLED");
        unsetenv("MTL_HUD_DISABLE_MENU_BAR");
        return;
    }
    setenv("MTL_HUD_ENABLED", "1", 1);
    setenv("MTL_HUD_DISABLE_MENU_BAR", "1", 1);
}

static BOOL writeJSONAtomic(NSString *path, NSDictionary *dict) {
    NSData *data = [NSJSONSerialization dataWithJSONObject:dict options:NSJSONWritingPrettyPrinted error:nil];
    if (data == nil) {
        return NO;
    }
    NSString *dir = [path stringByDeletingLastPathComponent];
    NSString *tmp = [dir stringByAppendingPathComponent:[NSString stringWithFormat:@".tmp-%d-%u", getpid(), arc4random()]];
    int fd = open(tmp.fileSystemRepresentation, O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW | O_CLOEXEC, 0600);
    if (fd < 0) {
        return NO;
    }
    const uint8_t *bytes = (const uint8_t *)data.bytes;
    size_t remaining = data.length;
    BOOL ok = YES;
    while (remaining > 0) {
        ssize_t n = write(fd, bytes + (data.length - remaining), remaining);
        if (n <= 0) {
            if (n < 0 && errno == EINTR) {
                continue;
            }
            ok = NO;
            break;
        }
        remaining -= (size_t)n;
    }
    if (ok) {
        (void)write(fd, "\n", 1);
    }
    close(fd);
    if (!ok || rename(tmp.fileSystemRepresentation, path.fileSystemRepresentation) != 0) {
        unlink(tmp.fileSystemRepresentation);
        return NO;
    }
    return YES;
}

static BOOL hexToBytes(NSString *hex, uint8_t *out, size_t expectedLen) {
    if (![hex isKindOfClass:[NSString class]] || hex.length != expectedLen * 2) {
        return NO;
    }
    const char *s = hex.UTF8String;
    for (size_t i = 0; i < expectedLen; i++) {
        unsigned int byteVal = 0;
        if (sscanf(s + i * 2, "%02x", &byteVal) != 1) {
            return NO;
        }
        out[i] = (uint8_t)byteVal;
    }
    return YES;
}

static NSString *bytesToHex(const uint8_t *bytes, size_t len) {
    NSMutableString *s = [NSMutableString stringWithCapacity:len * 2];
    for (size_t i = 0; i < len; i++) {
        [s appendFormat:@"%02x", bytes[i]];
    }
    return s;
}

static NSData *loadHostHMACKey(NSString *bundleID) {
#ifdef KONG_HOST_TEST_KEY_ENV
    const char *hexEnv = getenv(kTestKeyHexEnv.UTF8String);
    if (hexEnv != NULL && hexEnv[0] != '\0') {
        uint8_t keyBuf[32];
        if (hexToBytes([NSString stringWithUTF8String:hexEnv], keyBuf, sizeof(keyBuf))) {
            return [NSData dataWithBytes:keyBuf length:sizeof(keyBuf)];
        }
        return nil;
    }
#endif
    // Match mygo.Secrets: check the file-based Login Keychain first, then fall back to Data Protection Keychain.
    // Disable legacy keychain interaction prompts on cold launch (kSecUseAuthenticationUISkip only affects Data Protection items).
    NSDictionary *loginQuery = @{
        (__bridge id)kSecClass: (__bridge id)kSecClassGenericPassword,
        (__bridge id)kSecAttrService: kHostKeyService,
        (__bridge id)kSecAttrAccount: bundleID,
        (__bridge id)kSecReturnData: @YES,
        (__bridge id)kSecMatchLimit: (__bridge id)kSecMatchLimitOne,
        (__bridge id)kSecUseAuthenticationUI: (__bridge id)kSecUseAuthenticationUISkip,
    };
    CFTypeRef result = NULL;
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
    Boolean prevInteraction = TRUE;
    (void)SecKeychainGetUserInteractionAllowed(&prevInteraction);
    (void)SecKeychainSetUserInteractionAllowed(FALSE);
    OSStatus st = SecItemCopyMatching((__bridge CFDictionaryRef)loginQuery, &result);
    (void)SecKeychainSetUserInteractionAllowed(prevInteraction);
#pragma clang diagnostic pop
    if (st != errSecSuccess || result == NULL) {
        if (result != NULL) {
            CFRelease(result);
            result = NULL;
        }
        NSDictionary *dpQuery = @{
            (__bridge id)kSecClass: (__bridge id)kSecClassGenericPassword,
            (__bridge id)kSecAttrService: kHostKeyService,
            (__bridge id)kSecAttrAccount: bundleID,
            (__bridge id)kSecReturnData: @YES,
            (__bridge id)kSecMatchLimit: (__bridge id)kSecMatchLimitOne,
            (__bridge id)kSecUseDataProtectionKeychain: @YES,
            (__bridge id)kSecUseAuthenticationUI: (__bridge id)kSecUseAuthenticationUISkip,
        };
        st = SecItemCopyMatching((__bridge CFDictionaryRef)dpQuery, &result);
    }
    if (st != errSecSuccess || result == NULL) {
        if (result != NULL) {
            CFRelease(result);
        }
        return nil;
    }
    NSData *key = CFBridgingRelease(result);
    if (![key isKindOfClass:[NSData class]] || key.length != 32) {
        return nil;
    }
    return key;
}

static BOOL verifyFileAndDigest(NSString *path, NSString *expectedSHA256, BOOL requireMachODylib, NSString *expectedCDHash) {
    struct stat lst;
    if (lstat(path.fileSystemRepresentation, &lst) != 0) {
        return NO;
    }
    if (!S_ISREG(lst.st_mode) || S_ISLNK(lst.st_mode) || lst.st_uid != getuid()) {
        return NO;
    }
    int fd = open(path.fileSystemRepresentation, O_RDONLY | O_NOFOLLOW | O_CLOEXEC);
    if (fd < 0) {
        return NO;
    }
    struct stat fst;
    if (fstat(fd, &fst) != 0 || fst.st_dev != lst.st_dev || fst.st_ino != lst.st_ino || fst.st_size != lst.st_size) {
        close(fd);
        return NO;
    }
    // Reject any downloaded quarantine attribute.
    if (fgetxattr(fd, "com.apple.quarantine", NULL, 0, 0, 0) >= 0 || errno != ENOATTR) {
        if (fgetxattr(fd, "com.apple.quarantine", NULL, 0, 0, 0) >= 0) {
            close(fd);
            return NO;
        }
    }

    CC_SHA256_CTX ctx;
    CC_SHA256_Init(&ctx);
    uint8_t buf[65536];
    ssize_t n = 0;
    while ((n = read(fd, buf, sizeof(buf))) > 0) {
        CC_SHA256_Update(&ctx, buf, (CC_LONG)n);
    }
    if (n < 0) {
        close(fd);
        return NO;
    }
    uint8_t digest[CC_SHA256_DIGEST_LENGTH];
    CC_SHA256_Final(digest, &ctx);
    NSString *actualSHA = bytesToHex(digest, sizeof(digest));
    if (![expectedSHA256 isKindOfClass:[NSString class]] || ![actualSHA isEqualToString:expectedSHA256.lowercaseString]) {
        close(fd);
        return NO;
    }

    if (requireMachODylib) {
        if (lseek(fd, 0, SEEK_SET) != 0) {
            close(fd);
            return NO;
        }
        struct mach_header_64 hdr;
        if (read(fd, &hdr, sizeof(hdr)) != sizeof(hdr) || hdr.magic != MH_MAGIC_64 || hdr.filetype != MH_DYLIB) {
            close(fd);
            return NO;
        }
        if (hdr.sizeofcmds == 0 || hdr.sizeofcmds > 16 * 1024 * 1024) {
            close(fd);
            return NO;
        }
        NSMutableData *cmdsData = [NSMutableData dataWithLength:hdr.sizeofcmds];
        if (read(fd, cmdsData.mutableBytes, hdr.sizeofcmds) != (ssize_t)hdr.sizeofcmds) {
            close(fd);
            return NO;
        }
        const uint8_t *cursor = (const uint8_t *)cmdsData.bytes;
        const uint8_t *end = cursor + cmdsData.length;
        BOOL hasCodeSig = NO;
        for (uint32_t i = 0; i < hdr.ncmds; i++) {
            if (cursor + sizeof(struct load_command) > end) {
                close(fd);
                return NO;
            }
            const struct load_command *lc = (const struct load_command *)cursor;
            if (lc->cmdsize < sizeof(struct load_command) || cursor + lc->cmdsize > end) {
                close(fd);
                return NO;
            }
            if (lc->cmd == LC_CODE_SIGNATURE) {
                hasCodeSig = YES;
            } else if (lc->cmd == LC_LOAD_DYLIB || lc->cmd == LC_LOAD_WEAK_DYLIB || lc->cmd == LC_REEXPORT_DYLIB) {
                if (lc->cmdsize < sizeof(struct dylib_command)) {
                    close(fd);
                    return NO;
                }
                const struct dylib_command *dc = (const struct dylib_command *)lc;
                uint32_t nameOff = dc->dylib.name.offset;
                if (nameOff >= lc->cmdsize) {
                    close(fd);
                    return NO;
                }
                size_t maxLen = lc->cmdsize - nameOff;
                const char *namePtr = (const char *)(cursor + nameOff);
                size_t actualLen = strnlen(namePtr, maxLen);
                if (actualLen == 0 || actualLen >= maxLen) {
                    close(fd);
                    return NO;
                }
                NSString *dep = [NSString stringWithUTF8String:namePtr];
                if (![dep hasPrefix:@"/usr/lib/"] && ![dep hasPrefix:@"/System/Library/"] && ![dep hasPrefix:@"@rpath/"]) {
                    close(fd);
                    return NO;
                }
            }
            cursor += lc->cmdsize;
        }
        if (!hasCodeSig) {
            close(fd);
            return NO;
        }
    }
    close(fd);

    if (requireMachODylib && [expectedCDHash isKindOfClass:[NSString class]] && expectedCDHash.length > 0) {
        SecStaticCodeRef staticCode = NULL;
        NSURL *fileURL = [NSURL fileURLWithPath:path];
        if (SecStaticCodeCreateWithPath((__bridge CFURLRef)fileURL, kSecCSDefaultFlags, &staticCode) != errSecSuccess || staticCode == NULL) {
            return NO;
        }
        CFDictionaryRef signInfo = NULL;
        OSStatus cst = SecCodeCopySigningInformation(staticCode, kSecCSSigningInformation, &signInfo);
        CFRelease(staticCode);
        if (cst != errSecSuccess || signInfo == NULL) {
            return NO;
        }
        NSDictionary *dict = CFBridgingRelease(signInfo);
        NSData *cdhash = dict[(__bridge NSString *)kSecCodeInfoUnique];
        if (![cdhash isKindOfClass:[NSData class]]) {
            return NO;
        }
        NSString *actualCD = bytesToHex((const uint8_t *)cdhash.bytes, cdhash.length);
        if (![actualCD isEqualToString:expectedCDHash.lowercaseString]) {
            return NO;
        }
    }
    return YES;
}

static BOOL verifyManifestHMAC(NSDictionary *manifest, NSData *key) {
    NSString *hmacHex = manifest[@"hmac_sha256"];
    uint8_t expected[CC_SHA256_DIGEST_LENGTH];
    if (!hexToBytes(hmacHex, expected, sizeof(expected))) {
        return NO;
    }
    NSNumber *ver = manifest[@"v"];
    NSString *slot = manifest[@"slot"] ?: @"";
    NSString *buildID = manifest[@"build_id"] ?: @"";
    NSString *baseVer = manifest[@"base_version"] ?: @"";
    NSString *srcSHA = manifest[@"src_sha256"] ?: @"";
    NSString *dylibSHA = manifest[@"dylib_sha256"] ?: @"";
    NSString *dylibCD = manifest[@"dylib_cdhash"] ?: @"";
    NSString *serverSHA = manifest[@"server_sha256"] ?: @"";
    NSString *bundleID = manifest[@"bundle_id"] ?: @"";
    NSString *teamID = manifest[@"team_id"] ?: @"";
    NSString *canonical = [NSString stringWithFormat:@"%d\n%@\n%@\n%@\n%@\n%@\n%@\n%@\n%@\n%@",
                           ver.intValue, slot, buildID, baseVer, srcSHA, dylibSHA, dylibCD, serverSHA, bundleID, teamID];
    NSData *msgData = [canonical dataUsingEncoding:NSUTF8StringEncoding];
    uint8_t actual[CC_SHA256_DIGEST_LENGTH];
    CCHmac(kCCHmacAlgSHA256, key.bytes, key.length, msgData.bytes, msgData.length, actual);
    return timingsafe_bcmp(actual, expected, sizeof(actual)) == 0;
}

static BOOL isAllowedSlotName(NSString *slot) {
    return [slot isEqualToString:@"factory"] ||
           [slot isEqualToString:@"slot-a"] ||
           [slot isEqualToString:@"slot-b"] ||
           [slot isEqualToString:@"pending"];
}

int main(int argc, char *argv[]) {
    raiseOpenFileLimit();
    @autoreleasepool {
        NSString *contentsDir = resolveContentsDir();
        NSString *stateDir = resolveStateDir();
        NSString *creationDir = [stateDir stringByAppendingPathComponent:@"creation"];
        NSString *activePath = [creationDir stringByAppendingPathComponent:@"active.json"];
        NSString *sentinelPath = [creationDir stringByAppendingPathComponent:@"boot_sentinel.json"];

        NSString *infoPlistPath = [contentsDir stringByAppendingPathComponent:@"Info.plist"];
        NSDictionary *infoPlist = [NSDictionary dictionaryWithContentsOfFile:infoPlistPath] ?: [[NSBundle mainBundle] infoDictionary];
        NSString *bundleID = infoPlist[@"CFBundleIdentifier"] ?: @"app.kong";
        NSString *bundleVersion = infoPlist[@"CFBundleShortVersionString"] ?: @"0.1.0";
        NSString *bundleSrcSHA = infoPlist[@"KongSourceSHA256"] ?: @"";
        NSString *ownTeamID = readOwnTeamID();

        BOOL isCLI = (argc >= 2 && (strcmp(argv[1], "server") == 0 || strcmp(argv[1], "api") == 0 || strcmp(argv[1], "plugin") == 0 || strcmp(argv[1], "creation") == 0 || strcmp(argv[1], "inspect") == 0));
        BOOL isCanary = NO;
        BOOL isScreenApp = NO;
        // The server's preview_ui tool starts the app headless to draw one
        // block; like a screen app, that is no launch of the app itself.
        BOOL isPreview = (argc >= 2 && strcmp(argv[1], "__preview-ui") == 0);
        NSString *cliSlot = nil;
        for (int i = 1; i < argc; i++) {
            NSString *arg = [NSString stringWithUTF8String:argv[i]];
            if ([arg isEqualToString:@"--canary"] || [arg isEqualToString:@"--canary=1"] || [arg isEqualToString:@"--canary=true"]) {
                isCanary = YES;
            } else if ([arg isEqualToString:@"--screen-app"]) {
                isScreenApp = YES;
            } else if ([arg hasPrefix:@"--slot="]) {
                cliSlot = [arg substringFromIndex:7];
            } else if ([arg isEqualToString:@"--slot"] && i + 1 < argc) {
                cliSlot = [NSString stringWithUTF8String:argv[++i]];
            }
        }
        // Only a launch of the app itself counts toward crash-loop recovery: the
        // CLI, a canary, a remote computer's screen app (which the running app
        // starts on its own slot) and a block preview leave that state alone.
        BOOL tracksBoot = !isCLI && !isCanary && !isScreenApp && !isPreview;
        // Kong draws its own Metal performance overlay from in-process metrics,
        // so never load Apple's libMTLHud (which deadlocks on Paravirt GPUs).
        applyMetalHUDLaunchEnvironment(NO);

        NSString *targetSlot = cliSlot;
        if (targetSlot == nil || targetSlot.length == 0) {
            NSDictionary *activeDict = readJSONDictNoFollow(activePath, 64 * 1024);
            NSString *activeVal = activeDict[@"active_slot"];
            targetSlot = [activeVal isKindOfClass:[NSString class]] && activeVal.length > 0 ? activeVal : @"factory";
        }

        NSString *fallbackReason = @"";
        NSString *upgradedFromSlot = @"";
        NSString *resolvedSlot = @"factory";
        NSString *factoryDylib = [contentsDir stringByAppendingPathComponent:@"Frameworks/libKongCore.dylib"];
        NSString *factoryServer = [contentsDir stringByAppendingPathComponent:@"Helpers/kong"];
        NSString *resolvedDylib = factoryDylib;
        NSString *resolvedServer = factoryServer;

        if (!isAllowedSlotName(targetSlot)) {
            fallbackReason = @"invalid_slot";
            targetSlot = @"factory";
        } else if ([targetSlot isEqualToString:@"pending"] && !isCanary) {
            fallbackReason = @"pending_requires_canary";
            targetSlot = @"factory";
        }

        if (![targetSlot isEqualToString:@"factory"] && tracksBoot) {
            const char *safeEnv = getenv("KONG_SAFE_MODE");
            BOOL optionHeld = (CGEventSourceFlagsState(kCGEventSourceStateHIDSystemState) & kCGEventFlagMaskAlternate) != 0;
            if ((safeEnv != NULL && strcmp(safeEnv, "1") == 0) || optionHeld) {
                fallbackReason = @"safe_mode";
                targetSlot = @"factory";
            }
        }

        NSDictionary *sentinelDict = nil;
        NSInteger sentinelAttempts = 0;
        if (![targetSlot isEqualToString:@"factory"] && tracksBoot) {
            sentinelDict = readJSONDictNoFollow(sentinelPath, 32 * 1024);
            if (sentinelDict != nil && [sentinelDict[@"slot"] isEqualToString:targetSlot]) {
                sentinelAttempts = [sentinelDict[@"attempts"] integerValue];
                if (sentinelAttempts >= 2) {
                    fallbackReason = @"boot_crash_loop";
                    targetSlot = @"factory";
                    if (isOwnedPrivateDir(creationDir)) {
                        writeJSONAtomic(activePath, @{@"active_slot": @"factory", @"reason": @"boot_crash_loop"});
                    }
                }
            }
        }

        if (![targetSlot isEqualToString:@"factory"]) {
            NSString *buildsDir = [creationDir stringByAppendingPathComponent:@"builds"];
            NSString *slotDir = [buildsDir stringByAppendingPathComponent:targetSlot];
            NSString *manifestPath = [slotDir stringByAppendingPathComponent:@"manifest.json"];
            NSDictionary *manifest = nil;
            BOOL dirsOK = isOwnedPrivateDir(creationDir) && isOwnedPrivateDir(buildsDir) && isOwnedPrivateDir(slotDir);
            if (!dirsOK) {
                fallbackReason = @"verify_failed_dir_perms";
            } else if ((manifest = readJSONDictNoFollow(manifestPath, 256 * 1024)) == nil) {
                fallbackReason = @"verify_failed_manifest_missing";
            } else {
                NSString *mBaseVer = [manifest[@"base_version"] isKindOfClass:[NSString class]] ? manifest[@"base_version"] : @"";
                NSString *mSrcSHA = [manifest[@"src_sha256"] isKindOfClass:[NSString class]] ? manifest[@"src_sha256"] : @"";
                if (![mBaseVer isEqualToString:bundleVersion] ||
                    (bundleSrcSHA.length > 0 && ![mSrcSHA isEqualToString:bundleSrcSHA])) {
                    fallbackReason = [NSString stringWithFormat:@"official_upgrade:%@->%@", mBaseVer, bundleVersion];
                    upgradedFromSlot = targetSlot;
                    if (tracksBoot) {
                        writeJSONAtomic(activePath, @{@"active_slot": @"factory", @"upgraded_from_slot": targetSlot});
                    }
                } else {
                    NSData *hostKey = loadHostHMACKey(bundleID);
                    NSString *mSlot = manifest[@"slot"];
                    NSNumber *mVer = manifest[@"v"];
                    NSString *mBundleID = manifest[@"bundle_id"];
                    NSString *mTeamID = manifest[@"team_id"];
                    NSString *slotDylib = [slotDir stringByAppendingPathComponent:@"libKongCore.dylib"];
                    NSString *slotServer = [slotDir stringByAppendingPathComponent:@"kong"];
                    NSString *serverSHA = [manifest[@"server_sha256"] isKindOfClass:[NSString class]] ? manifest[@"server_sha256"] : @"";

                    BOOL claimsOK = [mVer isKindOfClass:[NSNumber class]] && mVer.intValue == 1 &&
                                  [mSlot isEqualToString:targetSlot] &&
                                  [mBundleID isEqualToString:bundleID] &&
                                  (ownTeamID.length == 0 || [mTeamID isEqualToString:ownTeamID]);

                    if (hostKey == nil) {
                        fallbackReason = @"verify_failed_host_key";
                    } else if (!claimsOK || !verifyManifestHMAC(manifest, hostKey)) {
                        fallbackReason = @"verify_failed_hmac";
                    } else if (!verifyFileAndDigest(slotDylib, manifest[@"dylib_sha256"], YES, manifest[@"dylib_cdhash"])) {
                        fallbackReason = @"verify_failed_dylib";
                    } else if (serverSHA.length > 0 && !verifyFileAndDigest(slotServer, serverSHA, NO, nil)) {
                        fallbackReason = @"verify_failed_server";
                    } else {
                        resolvedSlot = targetSlot;
                        resolvedDylib = slotDylib;
                        if (serverSHA.length > 0) {
                            resolvedServer = slotServer;
                        }
                    }
                }
            }
        }

        setenv("KONG_ACTIVE_SLOT", resolvedSlot.UTF8String, 1);
        setenv("KONG_SERVER_BIN", resolvedServer.UTF8String, 1);
        if (fallbackReason.length > 0) {
            setenv("KONG_BOOT_FALLBACK_REASON", fallbackReason.UTF8String, 1);
        } else {
            unsetenv("KONG_BOOT_FALLBACK_REASON");
        }
        if (upgradedFromSlot.length > 0) {
            setenv("KONG_UPGRADED_FROM_SLOT", upgradedFromSlot.UTF8String, 1);
        } else {
            unsetenv("KONG_UPGRADED_FROM_SLOT");
        }

        if (isCLI) {
            execv(resolvedServer.fileSystemRepresentation, argv);
            perror("kong-host execv kong failed");
            return 127;
        }

        if (![resolvedSlot isEqualToString:@"factory"] && tracksBoot) {
            writeJSONAtomic(sentinelPath, @{@"slot": resolvedSlot, @"attempts": @(sentinelAttempts + 1)});
        }

        void *handle = dlopen(resolvedDylib.fileSystemRepresentation, RTLD_NOW | RTLD_LOCAL);
        KongMainFn entry = handle ? (KongMainFn)dlsym(handle, "KongMain") : NULL;
        if ((handle == NULL || entry == NULL) && ![resolvedSlot isEqualToString:@"factory"]) {
            if (handle != NULL) {
                dlclose(handle);
            }
            unlink(sentinelPath.fileSystemRepresentation);
            resolvedSlot = @"factory";
            resolvedDylib = factoryDylib;
            resolvedServer = factoryServer;
            setenv("KONG_ACTIVE_SLOT", "factory", 1);
            setenv("KONG_SERVER_BIN", resolvedServer.UTF8String, 1);
            setenv("KONG_BOOT_FALLBACK_REASON", "dlopen_failed", 1);
            handle = dlopen(resolvedDylib.fileSystemRepresentation, RTLD_NOW | RTLD_LOCAL);
            entry = handle ? (KongMainFn)dlsym(handle, "KongMain") : NULL;
        }
        if (handle == NULL || entry == NULL) {
            fprintf(stderr, "kong-host fatal: cannot load %s: %s\n", resolvedDylib.UTF8String, dlerror() ?: "missing KongMain");
            return 1;
        }
        return entry(argc, argv);
    }
}
