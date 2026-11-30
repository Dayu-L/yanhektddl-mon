//go:build !windows

package main

// 非 Windows 平台的占位实现:自动登录依赖 Windows DPAPI 保存凭据,
// 其它平台一律不支持(而不是退化成明文存储)。

import "errors"

var errSecretUnsupported = errors.New("自动登录仅支持 Windows(凭据用 DPAPI 加密保存)")

func protectSecret(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	return "", errSecretUnsupported
}

func unprotectSecret(enc string) (string, error) {
	if enc == "" {
		return "", nil
	}
	return "", errSecretUnsupported
}
