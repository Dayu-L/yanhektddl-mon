package main

// 与网页版一一对应的内联 SVG 图标(取自 web/dashboard.html 的 ICON_PATHS 与
// 标题栏 mark、web/login.html 的「设置」齿轮)。
//
// 24×24 描边 1.8、stroke=currentColor:颜色随所在文字/按钮,由 ui.Icon 渲染;
// 标题栏时钟标自带配色,用 ui.Image 原色显示。
// 解析放在包初始化(ui.MustParseSVG 只该在视图之外调一次)。

import "github.com/egoist/mygo/ui"

const (
	nativeIconOpen  = `<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">`
	nativeIconClose = `</svg>`
)

func nativeIcon(inner string) *ui.SVG {
	return ui.MustParseSVG([]byte(nativeIconOpen + inner + nativeIconClose))
}

var (
	// iconMark 标题栏的时钟标(26×26,自带白底/蓝针配色)
	iconMark = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="26" height="26" viewBox="0 0 26 26"><rect x="1.5" y="1.5" width="23" height="23" rx="6" fill="#ffffff" stroke="#e6e6e6"/><circle cx="13" cy="13" r="8" fill="none" stroke="#1d5fbf" stroke-width="1.8"/><path d="M13 8.2 V13 L16.4 15.2" fill="none" stroke="#1d5fbf" stroke-width="1.8" stroke-linecap="round"/></svg>`))

	iconGear = nativeIcon(`<path d="M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2z"/><circle cx="12" cy="12" r="3"/>`)

	iconRefresh = nativeIcon(`<path d="M21 12a9 9 0 1 1-9-9c2.52 0 4.93 1 6.74 2.74L21 8"/><path d="M21 3v5h-5"/>`)

	iconArrow = nativeIcon(`<path d="M5 12h14"/><path d="m12 5 7 7-7 7"/>`)

	iconExt = nativeIcon(`<path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>`)

	iconChevD = nativeIcon(`<path d="m6 9 6 6 6-6"/>`)

	iconChevU = nativeIcon(`<path d="m18 15-6-6-6 6"/>`)

	iconChevrons = nativeIcon(`<path d="m7 6 5 5 5-5"/><path d="m7 13 5 5 5-5"/>`)

	iconEyeOff = nativeIcon(`<path d="M9.88 9.88a3 3 0 1 0 4.24 4.24"/><path d="M10.73 5.08A10.43 10.43 0 0 1 12 5c7 0 10 7 10 7a13.16 13.16 0 0 1-1.67 2.68"/><path d="M6.61 6.61A13.526 13.526 0 0 0 2 12s3 7 10 7a9.74 9.74 0 0 0 5.39-1.61"/><line x1="2" x2="22" y1="2" y2="22"/>`)

	iconUndo = nativeIcon(`<path d="M3 12a9 9 0 1 0 9-9c-2.52 0-4.93 1-6.74 2.74L3 8"/><path d="M3 3v5h5"/>`)

	iconPlus = nativeIcon(`<path d="M12 5v14"/><path d="M5 12h14"/>`)

	iconEdit = nativeIcon(`<path d="M12 20h9"/><path d="M16.5 3.5a2.12 2.12 0 0 1 3 3L7 19l-4 1 1-4Z"/>`)

	iconCheck = nativeIcon(`<path d="M20 6 9 17l-5-5"/>`)
)
