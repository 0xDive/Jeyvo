//go:build windows

package privatefile

import (
	"bytes"
	"errors"
	"syscall"
	"unsafe"
)

type blob struct {
	Size uint32
	Data *byte
}

var crypt32 = syscall.NewLazyDLL("crypt32.dll")
var kernel32 = syscall.NewLazyDLL("kernel32.dll")
var encryptData = crypt32.NewProc("CryptProtectData")
var decryptData = crypt32.NewProc("CryptUnprotectData")
var localFree = kernel32.NewProc("LocalFree")

const protectWithoutUI = 1

func wrapDPAPI(payload []byte, decrypt bool) ([]byte, error) {
	var input, output blob
	input.Size = uint32(len(payload))
	if len(payload) > 0 {
		input.Data = &payload[0]
	}
	function := encryptData
	if decrypt {
		function = decryptData
	}
	result, _, callErr := function.Call(uintptr(unsafe.Pointer(&input)), 0, 0, 0, 0, protectWithoutUI, uintptr(unsafe.Pointer(&output)))
	if result == 0 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return nil, callErr
		}
		return nil, errors.New("Windows DPAPI operation failed")
	}
	defer localFree.Call(uintptr(unsafe.Pointer(output.Data)))
	if output.Size > 1<<20 {
		return nil, errors.New("DPAPI payload exceeds limit")
	}
	if output.Size == 0 {
		return []byte{}, nil
	}
	copied := append([]byte(nil), unsafe.Slice(output.Data, int(output.Size))...)
	return copied, nil
}
func protect(plain []byte) ([]byte, error) {
	// Empty plaintext is still sealed: a zero-token setting is distinguishable
	// from a missing credential file.
	result, err := wrapDPAPI(plain, false)
	if err != nil {
		return nil, err
	}
	return append(append([]byte(nil), header...), result...), nil
}
func unprotect(raw []byte) ([]byte, error) {
	if !bytes.HasPrefix(raw, header) {
		return nil, errors.New("not a Jeyvo DPAPI credential")
	}
	return wrapDPAPI(raw[len(header):], true)
}

func needsLegacyMigration() bool { return true }
