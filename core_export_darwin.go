//go:build kong_core && darwin && !ios && cgo

package main

/*
#include <crt_externs.h>
#include <stdlib.h>

static char **kongHostEnviron(void) {
	char ***envp = _NSGetEnviron();
	return envp ? *envp : NULL;
}
*/
import "C"
import (
	"os"
	"runtime"
	"strings"
	"unsafe"
)

// syncHostEnviron pulls process environment entries mutated by kong-host (setenv/unsetenv
// before dlopen) into Go's runtime env cache, which c-shared init snapshots from ProgramVars->envp.
func syncHostEnviron() {
	if envp := C.kongHostEnviron(); envp != nil {
		for p := envp; *p != nil; p = (**C.char)(unsafe.Add(unsafe.Pointer(p), unsafe.Sizeof(*p))) {
			entry := C.GoString(*p)
			k, v, ok := strings.Cut(entry, "=")
			if !ok || k == "" {
				continue
			}
			if cur, exists := os.LookupEnv(k); !exists || cur != v {
				_ = os.Setenv(k, v)
			}
		}
	}
	for _, key := range []string{
		"KONG_ACTIVE_SLOT",
		"KONG_SERVER_BIN",
		"KONG_BOOT_FALLBACK_REASON",
		"KONG_UPGRADED_FROM_SLOT",
	} {
		ck := C.CString(key)
		present := C.getenv(ck) != nil
		C.free(unsafe.Pointer(ck))
		if !present {
			_ = os.Unsetenv(key)
		}
	}
}

//export KongMain
func KongMain(argc C.int, argv **C.char) C.int {
	runtime.LockOSThread()
	syncHostEnviron()
	n := int(argc)
	args := make([]string, n)
	if n > 0 && argv != nil {
		ptrs := unsafe.Slice(argv, n)
		for i := 0; i < n; i++ {
			if ptrs[i] != nil {
				args[i] = C.GoString(ptrs[i])
			}
		}
	}
	if len(args) > 0 {
		os.Args = args
	}
	hostSlot := strings.TrimSpace(os.Getenv("KONG_ACTIVE_SLOT"))
	baseOpts := LaunchOptions{
		Slot:               hostSlot,
		BootFallbackReason: strings.TrimSpace(os.Getenv("KONG_BOOT_FALLBACK_REASON")),
		UpgradedFromSlot:   strings.TrimSpace(os.Getenv("KONG_UPGRADED_FROM_SLOT")),
		HostResolvedSlot:   hostSlot != "",
	}
	return C.int(runMain(args, baseOpts))
}
