#import <AppKit/AppKit.h>
#include <errno.h>
#include <poll.h>
#include <string.h>
#include <sys/resource.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <unistd.h>

static const size_t keyLimit = 500;
static NSString *const brokerPath =
    @"/Library/Application Support/NW Agentic Software Factory/Broker/factory-credential-broker";

@interface PasteAction : NSObject
@property(nonatomic, strong) NSSecureTextField *field;
- (void)pasteKey:(id)sender;
@end

@implementation PasteAction
- (void)pasteKey:(id)sender {
    (void)sender;
    NSString *value = [[NSPasteboard generalPasteboard] stringForType:NSPasteboardTypeString];
    if (value && [value lengthOfBytesUsingEncoding:NSUTF8StringEncoding] <= keyLimit) {
        self.field.stringValue = value;
    } else {
        NSBeep();
    }
}
@end

static bool validKey(const char *key, size_t length) {
    if (length < 16 || length > keyLimit || memcmp(key, "sk-", 3)) return false;
    for (size_t i = 3; i < length; i++) {
        char ch = key[i];
        if (!((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') ||
              (ch >= '0' && ch <= '9') || ch == '-' || ch == '_')) return false;
    }
    return true;
}

static bool writeFrame(int client, const char *key, size_t length) {
    int one = 1;
    struct timeval timeout = { .tv_sec = 2 };
    if (setsockopt(client, SOL_SOCKET, SO_NOSIGPIPE, &one, sizeof(one)) ||
        setsockopt(client, SOL_SOCKET, SO_SNDTIMEO, &timeout, sizeof(timeout))) return false;
    unsigned char frame[502] = { (unsigned char)(length >> 8), (unsigned char)length };
    memcpy(frame + 2, key, length);
    size_t offset = 0;
    while (offset < length + 2) {
        ssize_t count = write(client, frame + offset, length + 2 - offset);
        if (count < 0 && errno == EINTR) continue;
        if (count <= 0) break;
        offset += (size_t)count;
    }
    memset_s(frame, sizeof(frame), 0, sizeof(frame));
    return offset == length + 2 && shutdown(client, SHUT_WR) == 0;
}

typedef enum { HandoffNotSent, HandoffUnconfirmed, HandoffConfirmed, HandoffConflict, HandoffPolicy } HandoffResult;

static HandoffResult handoff(const char *key, size_t length) {
    char directory[] = "/private/tmp/nwfactory-connect-XXXXXXXXXXXX";
    if (!mkdtemp(directory)) return HandoffNotSent;
    struct sockaddr_un address = { .sun_family = AF_UNIX };
    snprintf(address.sun_path, sizeof(address.sun_path), "%s/credential.sock", directory);
    address.sun_len = (unsigned char)SUN_LEN(&address);
    int listener = socket(AF_UNIX, SOCK_STREAM, 0);
    bool passed = false;
    bool handedOff = false;
    bool conflict = false;
    bool policy = false;
    if (listener >= 0 && bind(listener, (struct sockaddr *)&address, address.sun_len) == 0 &&
        chmod(address.sun_path, 0600) == 0 && listen(listener, 2) == 0) {
        NSTask *authorization = [[NSTask alloc] init];
        authorization.executableURL = [NSURL fileURLWithPath:@"/usr/bin/osascript"];
        NSString *command = @"on run argv\n"
                            "do shell script ((quoted form of item 1 of argv) & \" provision-system \" "
                            "& (quoted form of item 2 of argv)) with administrator privileges\nend run";
        authorization.arguments = @[
            @"-e", command, @"--", brokerPath, @(address.sun_path),
        ];
        authorization.standardInput = [NSFileHandle fileHandleWithNullDevice];
        authorization.standardOutput = [NSFileHandle fileHandleWithNullDevice];
        authorization.standardError = [NSFileHandle fileHandleWithNullDevice];
        if ([authorization launchAndReturnError:nil]) {
            NSTimeInterval deadline = NSProcessInfo.processInfo.systemUptime + 120;
            bool sent = false;
            while (authorization.isRunning && NSProcessInfo.processInfo.systemUptime < deadline) {
                if (sent) {
                    [NSThread sleepForTimeInterval:0.05];
                    continue;
                }
                struct pollfd event = { .fd = listener, .events = POLLIN };
                if (poll(&event, 1, 100) <= 0 || !(event.revents & POLLIN)) continue;
                int client = accept(listener, NULL, NULL);
                if (client < 0) continue;
                uid_t uid;
                gid_t gid;
                if (getpeereid(client, &uid, &gid) == 0 && uid == 0) {
                    handedOff = true;
                    sent = writeFrame(client, key, length);
                    if (sent) {
                        struct pollfd reply = { .fd = client, .events = POLLIN };
                        if (poll(&reply, 1, 10000) > 0 && (reply.revents & POLLIN)) {
                            unsigned char code = 1;
                            if (read(client, &code, 1) == 1) {
                                if (code == 2) conflict = true;
                                else if (code == 3) policy = true;
                                else if (code == 0) passed = true;
                            }
                        }
                    }
                }
                close(client);
            }
            if (authorization.isRunning) {
                [authorization terminate];
                passed = false;
            }
            else passed = sent && passed && authorization.terminationStatus == 0;
        }
    }
    if (listener >= 0) close(listener);
    unlink(address.sun_path);
    rmdir(directory);
    if (passed) return HandoffConfirmed;
    if (conflict) return HandoffConflict;
    if (policy) return HandoffPolicy;
    return handedOff ? HandoffUnconfirmed : HandoffNotSent;
}

static void showMessage(NSString *message) {
    NSAlert *notice = [[NSAlert alloc] init];
    notice.messageText = message;
    [notice addButtonWithTitle:@"OK"];
    [notice runModal];
}

int main(int argc, const char *argv[]) {
    (void)argv;
    if (argc != 1 || getuid() == 0 || geteuid() != getuid()) return 1;
    const struct rlimit limit = {0, 0};
    if (setrlimit(RLIMIT_CORE, &limit) != 0) return 1;
    umask(0077);

    @autoreleasepool {
        NSApplication *app = [NSApplication sharedApplication];
        [app setActivationPolicy:NSApplicationActivationPolicyAccessory];
        [app activateIgnoringOtherApps:YES];
        NSAlert *prompt = [[NSAlert alloc] init];
        prompt.messageText = @"Connect OpenAI";
        [prompt addButtonWithTitle:@"Save in Keychain"];
        [prompt addButtonWithTitle:@"Cancel"];

        NSView *accessory = [[NSView alloc] initWithFrame:NSMakeRect(0, 0, 288, 65)];
        NSSecureTextField *field = [[NSSecureTextField alloc] initWithFrame:NSMakeRect(0, 35, 288, 23)];
        field.placeholderString = @"OpenAI API key";
        [field setAccessibilityLabel:@"OpenAI API key"];
        PasteAction *paste = [[PasteAction alloc] init];
        paste.field = field;
        NSButton *pasteButton = [NSButton buttonWithTitle:@"Paste API key" target:paste action:@selector(pasteKey:)];
        pasteButton.frame = NSMakeRect(0, 0, 120, 27);
        [accessory addSubview:field];
        [accessory addSubview:pasteButton];
        prompt.accessoryView = accessory;
        [prompt.window setInitialFirstResponder:field];

        char key[501] = {0};
        for (;;) {
            if ([prompt runModal] != NSAlertFirstButtonReturn) {
                field.stringValue = @"";
                return 2;
            }
            NSString *value = field.stringValue;
            size_t length = [value lengthOfBytesUsingEncoding:NSUTF8StringEncoding];
            bool converted = length <= keyLimit && [value getCString:key maxLength:sizeof(key)
                                                             encoding:NSUTF8StringEncoding];
            field.stringValue = @"";
            if (converted && validKey(key, length)) {
                HandoffResult saved = handoff(key, length);
                memset_s(key, sizeof(key), 0, sizeof(key));
                if (saved == HandoffUnconfirmed) showMessage(@"Save unconfirmed. Retry the same key to verify it.");
                else if (saved == HandoffConflict) showMessage(@"A different OpenAI key is already saved. Rotate it before retrying.");
                else if (saved == HandoffPolicy) showMessage(@"The saved key has an incompatible Keychain access policy. Follow the broker rotation procedure before reconnecting.");
                else if (saved == HandoffNotSent) showMessage(@"OpenAI key was not sent");
                return saved == HandoffConfirmed ? 0 : 1;
            }
            memset_s(key, sizeof(key), 0, sizeof(key));
            showMessage(@"Paste a valid OpenAI API key");
        }
    }
}
