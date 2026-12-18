package main

import "testing"

// 平台返回的作业要求 HTML -> Markdown:段落/换行/列表/加粗/链接/图片/内嵌。
func TestHTMLToMarkdown(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			"简单段落",
			`<p>请根据你的真实知识背景，回答问卷问题。</p>`,
			"请根据你的真实知识背景，回答问卷问题。",
		},
		{
			"多个段落 + 空段落",
			`<p>第一段</p><p>&nbsp;</p><p>第二段 &amp; 结尾</p>`,
			"第一段\n\n第二段 & 结尾",
		},
		{
			"换行与加粗",
			`<p>要求:<br><strong>务必按时提交</strong>,<b>逾期不候</b></p>`,
			"要求:\n**务必按时提交**,**逾期不候**",
		},
		{
			"无序列表",
			`<ul><li>第一点</li><li>第二点</li></ul>`,
			"- 第一点\n- 第二点",
		},
		{
			"链接",
			`<p>参考 <a href="https://example.com/a?x=1&amp;y=2">这份文档</a> 完成。</p>`,
			"参考 [这份文档](https://example.com/a?x=1&y=2) 完成。",
		},
		{
			"图片转链接(不联网拉图)",
			`<figure><img src="https://cdn.example.com/p1.png" alt="题目截图"></figure>`,
			"[题目截图](https://cdn.example.com/p1.png)",
		},
		{
			"没有 alt 的图片",
			`<img src='https://x/y.jpg'>`,
			"[图片](https://x/y.jpg)",
		},
		{
			"内嵌内容",
			`<p>看视频</p><embed src="https://video.example.com/v/1">`,
			"看视频\n[内嵌内容(在作业页查看)](https://video.example.com/v/1)",
		},
		{
			"span/div/u 只留文字",
			`<div><span style="color:red">注意</span><u>下划线</u></div>`,
			"注意下划线",
		},
		{
			"style/script/注释丢掉",
			`<style>.a{color:red}</style><!-- 注释 --><p>正文</p><script>alert(1)</script>`,
			"正文",
		},
		{
			"空与纯空白",
			`<p>&nbsp;</p>`,
			"",
		},
	}
	for _, c := range cases {
		if got := htmlToMarkdown(c.in); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes("一二三四五", 3); got != "一二三" {
		t.Errorf("truncateRunes = %q", got)
	}
	if got := truncateRunes("abc", 3); got != "abc" {
		t.Errorf("truncateRunes 不该动短串: %q", got)
	}
}
