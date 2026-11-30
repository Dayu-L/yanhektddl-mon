//go:build windows

package main

// 凭据加密:Windows DPAPI(CryptProtectData / CryptUnprotectData)。
//
// 为什么用 DPAPI 而不是自己造加密:
//   · 密钥由系统按「当前用户」派生并托管,程序里没有可被逆向的固定密钥;
//   · 密文与 user profile 绑定,拷到别人机器上解不开;
//   · 纯 syscall 调用 crypt32,不引入 CGO,符合本项目「零外部依赖」的约束。
//
// 只用于「自动登录」这一个可选功能保存的学号密码;不启用时什么都不存。

import (
	"encoding/base64"
	"errors"
	"fmt"
	"syscall"
	"unsafe"
)

var (
	crypt32       = syscall.NewLazyDLL("crypt32.dll")
	procProtect   = crypt32.NewProc("CryptProtectData")
	procUnprotect = crypt32.NewProc("CryptUnprotectData")
	procLocalFree = kernel32.NewProc("LocalFree")
)

// dataBlob 对应 Win32 的 DATA_BLOB。64 位下 cbData 后有 4 字节填充,
// Go 的 struct 布局(4+8)与之相同,可直接传指针。
type dataBlob struct {
	cbData uint32
	pbData *byte
}

// CRYPTPROTECT_UI_FORBIDDEN:后台巡检在无人值守时解密,任何弹窗都会把进程卡死
const cryptProtectUIForbidden = 0x1

func newBlob(b []byte) dataBlob {
	if len(b) == 0 {
		return dataBlob{}
	}
	return dataBlob{cbData: uint32(len(b)), pbData: &b[0]}
}

func (b dataBlob) bytes() []byte {
	if b.cbData == 0 || b.pbData == nil {
		return nil
	}
	return unsafe.Slice(b.pbData, b.cbData)
}

// protectSecret 加密成 base64 文本(存入 settings.json)。
func protectSecret(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	in := newBlob([]byte(plain))
	var out dataBlob
	r, _, err := procProtect.Call(
		uintptr(unsafe.Pointer(&in)),
		0, 0, 0, 0,
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return "", fmt.Errorf("DPAPI 加密失败(%v)", err)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	return base64.StdEncoding.EncodeToString(out.bytes()), nil
}

// unprotectSecret 解密 protectSecret 的产物。
func unprotectSecret(enc string) (string, error) {
	if enc == "" {
		return "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", errors.New("保存的密码已损坏,请重新填写")
	}
	in := newBlob(raw)
	var out dataBlob
	r, _, callErr := procUnprotect.Call(
		uintptr(unsafe.Pointer(&in)),
		0, 0, 0, 0,
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return "", fmt.Errorf("DPAPI 解密失败(%v)", callErr)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	return string(out.bytes()), nil
}
