package main

// htmlToMarkdown 把平台返回的"作业要求原文"(HTML 片段)转成 Markdown,
// 给原生 UI 的 ui/markdown 渲染。网页版是直接 innerHTML,原生这边不渲染 HTML,
// 所以做一层有损转换:
//   - 保留段落/换行/列表/加粗/斜体/链接;
//   - <img> 转成文字链接 [图片](src):markdown 视图默认不联网拉图,给链接不丢信息;
//   - <embed>/<iframe> 转成 [内嵌内容(在作业页查看)](src);
//   - 其余标签(span/div/u 等)只保留其中的文字。
//
// 只求可读,不求等价。实测快照里 83 条有说明的任务用到的标签:
// p 160 / span 123 / strong 37 / br 22 / img 12 / figure 12 / embed 7 / li 7 /
// div 6 / b 4 / ul 3 / u 1 / a 1 —— 覆盖到即可。

import (
	"html"
	"regexp"
	"strings"
)

var (
	htmlMdScriptRe  = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</\s*script\s*>`)
	htmlMdStyleRe   = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</\s*style\s*>`)
	htmlMdCommentRe = regexp.MustCompile(`(?s)<!--.*?-->`)
	htmlMdTagRe     = regexp.MustCompile(`(?s)<\s*(/?)\s*([a-zA-Z][a-zA-Z0-9]*)\b([^>]*)>`)
	htmlMdAttrRe    = regexp.MustCompile(`(?is)\b(href|src|alt)\s*=\s*("([^"]*)"|'([^']*)'|([^\s"'>]+))`)
)

// htmlAttr 从标签属性串里取一个属性值(已反转义)。
func htmlAttr(attrs, name string) string {
	for _, m := range htmlMdAttrRe.FindAllStringSubmatch(attrs, -1) {
		if !strings.EqualFold(m[1], name) {
			continue
		}
		v := m[3]
		if v == "" {
			v = m[4]
		}
		if v == "" {
			v = m[5]
		}
		return strings.TrimSpace(html.UnescapeString(v))
	}
	return ""
}

// htmlToMarkdown 见文件头注释。
func htmlToMarkdown(raw string) string {
	if raw == "" {
		return ""
	}
	s := htmlMdCommentRe.ReplaceAllString(raw, "")
	s = htmlMdScriptRe.ReplaceAllString(s, "")
	s = htmlMdStyleRe.ReplaceAllString(s, "")

	var b strings.Builder
	pos := 0
	href := ""
	inLink := false
	writeText := func(t string) {
		if t != "" {
			b.WriteString(html.UnescapeString(t))
		}
	}
	for _, m := range htmlMdTagRe.FindAllStringSubmatchIndex(s, -1) {
		if m[0] > pos {
			writeText(s[pos:m[0]])
		}
		pos = m[1]
		closing := m[2] >= 0 && s[m[2]:m[3]] == "/"
		name := strings.ToLower(s[m[4]:m[5]])
		attrs := ""
		if m[6] >= 0 {
			attrs = s[m[6]:m[7]]
		}
		if closing {
			switch name {
			case "p", "div", "section", "article", "figure", "li", "tr", "ul", "ol", "blockquote",
				"h1", "h2", "h3", "h4", "h5", "h6":
				b.WriteString("\n")
			case "strong", "b":
				b.WriteString("**")
			case "em", "i":
				b.WriteString("*")
			case "a":
				if inLink {
					b.WriteString("](" + href + ")")
					inLink, href = false, ""
				}
			}
			continue
		}
		switch name {
		case "br":
			b.WriteString("\n")
		case "p", "div", "section", "article", "figure", "tr", "ul", "ol", "blockquote",
			"h1", "h2", "h3", "h4", "h5", "h6":
			b.WriteString("\n")
		case "li":
			b.WriteString("- ")
		case "strong", "b":
			b.WriteString("**")
		case "em", "i":
			b.WriteString("*")
		case "a":
			if u := htmlAttr(attrs, "href"); u != "" {
				href, inLink = u, true
				b.WriteString("[")
			}
		case "img":
			if src := htmlAttr(attrs, "src"); src != "" {
				alt := htmlAttr(attrs, "alt")
				if alt == "" {
					alt = "图片"
				}
				b.WriteString("[" + alt + "](" + src + ")")
			}
		case "embed", "iframe", "video", "audio":
			if src := htmlAttr(attrs, "src"); src != "" {
				b.WriteString("[内嵌内容(在作业页查看)](" + src + ")")
			}
		}
	}
	if pos < len(s) {
		writeText(s[pos:])
	}

	// 规整空白:去行尾空格、连续空行压成一个、去掉首尾空行
	var lines []string
	for _, ln := range strings.Split(b.String(), "\n") {
		ln = strings.TrimRight(ln, " \t\r")
		if strings.TrimSpace(ln) == "" {
			if len(lines) == 0 || lines[len(lines)-1] == "" {
				continue
			}
			lines = append(lines, "")
			continue
		}
		lines = append(lines, ln)
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// truncateRunes 截断到 n 个字符(按 rune,不切坏中文)。
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
