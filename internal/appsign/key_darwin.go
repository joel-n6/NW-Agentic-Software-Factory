//go:build darwin && cgo

package appsign

/*
#cgo CFLAGS: -Wno-deprecated-declarations
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>
#include <CommonCrypto/CommonDigest.h>
#include <stdlib.h>
#include <string.h>

// Noninteractive lookup of one deliberately enrolled System Keychain item.
// Keychain ACL, role-specific label and the public key pin must all agree.
static int appSign(const char *name, const unsigned char *pin, const unsigned char *data, int length, unsigned char *out) {
 SecKeychainRef kc=NULL;
 CFStringRef label=NULL;
 CFArrayRef stores=NULL, matches=NULL;
 CFDictionaryRef query=NULL;
 SecKeyRef pub=NULL;
 CFDataRef der=NULL, msg=NULL, signature=NULL;
 int n=0;
 if (SecKeychainSetUserInteractionAllowed(false) || SecKeychainOpen("/Library/Keychains/System.keychain",&kc)) goto done;
 label=CFStringCreateWithCString(NULL,name,kCFStringEncodingUTF8);
 stores=CFArrayCreate(NULL,(const void **)&kc,1,&kCFTypeArrayCallBacks);
 if (!label || !stores) goto done;
 const void *keys[]={kSecClass,kSecAttrKeyClass,kSecAttrKeyType,kSecAttrLabel,kSecMatchSearchList,kSecReturnRef,kSecMatchLimit};
 const void *values[]={kSecClassKey,kSecAttrKeyClassPrivate,kSecAttrKeyTypeRSA,label,stores,kCFBooleanTrue,kSecMatchLimitAll};
 query=CFDictionaryCreate(NULL,keys,values,7,&kCFTypeDictionaryKeyCallBacks,&kCFTypeDictionaryValueCallBacks);
 if (!query || SecItemCopyMatching(query,(CFTypeRef*)&matches) || !matches || CFGetTypeID(matches)!=CFArrayGetTypeID() || CFArrayGetCount(matches)!=1) goto done;
 SecKeyRef key=(SecKeyRef)CFArrayGetValueAtIndex(matches,0);
 if (!key || CFGetTypeID(key)!=SecKeyGetTypeID()) goto done;
 pub=SecKeyCopyPublicKey(key);
 if (!pub || !(der=SecKeyCopyExternalRepresentation(pub,NULL))) goto done;
 unsigned char hash[CC_SHA256_DIGEST_LENGTH];
 CC_SHA256(CFDataGetBytePtr(der),(CC_LONG)CFDataGetLength(der),hash);
 if (memcmp(pin,hash,sizeof(hash))) goto done;
 msg=CFDataCreate(NULL,data,length);
 if (!msg) goto done;
 signature=SecKeyCreateSignature(key,kSecKeyAlgorithmRSASignatureMessagePKCS1v15SHA256,msg,NULL);
 if (!signature || CFDataGetLength(signature)>512 || !SecKeyVerifySignature(pub,kSecKeyAlgorithmRSASignatureMessagePKCS1v15SHA256,msg,signature,NULL)) goto done;
 n=(int)CFDataGetLength(signature);
 memcpy(out,CFDataGetBytePtr(signature),n);
done:
 if(signature) CFRelease(signature);
 if(msg) CFRelease(msg);
 if(der) CFRelease(der);
 if(pub) CFRelease(pub);
 if(matches) CFRelease(matches);
 if(query) CFRelease(query);
 if(stores) CFRelease(stores);
 if(label) CFRelease(label);
 if(kc) CFRelease(kc);
 return n;
}
*/
import "C"

import (
	"encoding/hex"
	"fmt"
	"unsafe"
)

func sign(p Pin, data []byte) ([]byte, error) {
	pin, err := hex.DecodeString(p.PublicSHA256)
	if err != nil || len(pin) != 32 || len(data) == 0 {
		return nil, ErrUnavailable
	}
	label := C.CString(fmt.Sprintf("org.nwagentic.software-factory.github-app.%d", p.AppID))
	defer C.free(unsafe.Pointer(label))
	buf := make([]byte, 512)
	n := C.appSign(label, (*C.uchar)(&pin[0]), (*C.uchar)(&data[0]), C.int(len(data)), (*C.uchar)(&buf[0]))
	if n <= 0 {
		return nil, ErrUnavailable
	}
	return buf[:n], nil
}
