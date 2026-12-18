//go:build e2e

package main

// 打上 -tags e2e 才链接 mygo-automation 自动化插件(真窗口 e2e 用):
//
//	go build -tags e2e -o build/yanhektddl-e2e.exe .
//	MYGO_AUTOMATION=%TEMP%\ddl.sock ./build/yanhektddl-e2e.exe
//	build/spike-native/mygo-automation.exe open --socket %TEMP%\ddl.sock
//	build/spike-native/mygo-automation.exe snapshot -i
//
// 正式构建(--tags 为空)不包含它。
import _ "github.com/egoist/mygo/plugins/automation"
