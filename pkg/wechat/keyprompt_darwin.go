//go:build darwin

package wechat

/*
#cgo LDFLAGS: -framework Cocoa
#include <stdlib.h>
char *showDarwinKeyPrompt(const char *account);
*/
import "C"

import "unsafe"

func promptDarwinKey(accountName string) string {
	account := C.CString(accountName)
	defer C.free(unsafe.Pointer(account))
	key := C.showDarwinKeyPrompt(account)
	if key == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(key))
	return C.GoString(key)
}
