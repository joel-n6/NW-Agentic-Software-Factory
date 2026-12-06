"""Keep the reviewed OpenAI gateway key in the operator's default macOS Keychain."""
import ctypes as C
from contextlib import contextmanager
import getpass
import hashlib
import hmac
import re
import sys
import warnings

SERVICE = b"org.nwagentic.software-factory.provider"
ACCOUNT = b"openai-api-key"
DUPLICATE_ITEM = -25299


def validate_key(value):
    if not re.fullmatch(rb"sk-[A-Za-z0-9_-]{13,497}", value):
        raise ValueError("Unsupported provider key format")
    return value


class Keychain:
    def __init__(self):
        if sys.platform != "darwin":
            raise ValueError("The reviewed provider gateway requires macOS Keychain")
        self.security = C.CDLL("/System/Library/Frameworks/Security.framework/Security")
        core = C.CDLL("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")
        ptr, length = C.c_void_p, C.c_uint32
        self.release = core.CFRelease
        self.release.argtypes = [ptr]
        self.release.restype = None
        self.security.SecKeychainCopyDefault.argtypes = [C.POINTER(ptr)]
        self.security.SecKeychainGetUserInteractionAllowed.argtypes = [C.POINTER(C.c_ubyte)]
        self.security.SecKeychainSetUserInteractionAllowed.argtypes = [C.c_ubyte]
        identity = [ptr, length, C.c_char_p, length, C.c_char_p]
        self.security.SecKeychainAddGenericPassword.argtypes = [*identity, length, ptr, C.POINTER(ptr)]
        self.security.SecKeychainFindGenericPassword.argtypes = [
            *identity, C.POINTER(length), C.POINTER(ptr), C.POINTER(ptr)]
        self.security.SecKeychainItemFreeContent.argtypes = [ptr, ptr]

    @contextmanager
    def unattended(self):
        previous = C.c_ubyte()
        if (self.security.SecKeychainGetUserInteractionAllowed(C.byref(previous))
                or self.security.SecKeychainSetUserInteractionAllowed(False)):
            raise ValueError("Could not disable Keychain prompts during gateway activation")
        try:
            yield
        finally:
            if self.security.SecKeychainSetUserInteractionAllowed(previous):
                raise ValueError("Could not restore the Keychain interaction setting")

    @contextmanager
    def default(self):
        keychain = C.c_void_p()
        if self.security.SecKeychainCopyDefault(C.byref(keychain)) or not keychain:
            raise ValueError("The default macOS Keychain is unavailable")
        try:
            yield keychain
        finally:
            self.release(keychain)

    def read(self, keychain):
        size, data = C.c_uint32(), C.c_void_p()
        status = self.security.SecKeychainFindGenericPassword(
            keychain, len(SERVICE), SERVICE, len(ACCOUNT), ACCOUNT,
            C.byref(size), C.byref(data), None)
        if status:
            raise ValueError("The provider key is missing, locked or inaccessible in macOS Keychain")
        try:
            if not data or not 16 <= size.value <= 500:
                raise ValueError("Unsupported provider key format")
            return validate_key(C.string_at(data, size.value))
        finally:
            if data:
                self.security.SecKeychainItemFreeContent(None, data)

    def enroll(self, keychain, value):
        validate_key(value)
        status = self.security.SecKeychainAddGenericPassword(
            keychain, len(SERVICE), SERVICE, len(ACCOUNT), ACCOUNT, len(value), value, None)
        if status not in (0, DUPLICATE_ITEM):
            raise ValueError("Could not store the provider key in macOS Keychain")
        stored = self.read(keychain)
        if not hmac.compare_digest(stored, value):
            raise ValueError("The existing Keychain item contains a different key")
        # The release uses this checksum to verify the issued API key across the host and guest.
        return hashlib.sha256(stored).hexdigest()


def disable_core_dumps():
    if sys.platform != "darwin":
        raise ValueError("The reviewed provider gateway requires macOS Keychain")
    import resource
    resource.setrlimit(resource.RLIMIT_CORE, (0, 0))


def read_openai_key():
    store = Keychain()
    with store.unattended(), store.default() as keychain:
        return store.read(keychain)


def main(args):
    if args != ["enroll"]:
        raise ValueError("Usage: python3 -I scripts/provider_keychain.py enroll")
    disable_core_dumps()
    store = Keychain()
    with store.default() as keychain, warnings.catch_warnings():
        # getpass would otherwise fall back to echoed stdin on some terminals.
        warnings.simplefilter("error", getpass.GetPassWarning)
        value = getpass.getpass("OpenAI gateway key (hidden): ")
        try:
            raw = value.encode("ascii")
        except UnicodeEncodeError:
            raise ValueError("Unsupported provider key format") from None
        print(store.enroll(keychain, raw))


if __name__ == "__main__":
    try:
        main(sys.argv[1:])
    except (EOFError, KeyboardInterrupt, getpass.GetPassWarning):
        sys.exit("Enrollment needs a terminal with hidden input")
    except OSError:
        sys.exit("macOS Keychain enrollment is unavailable")
    except ValueError as error:
        sys.exit(str(error))
