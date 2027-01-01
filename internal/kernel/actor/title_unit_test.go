package actor

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestQuickFallbackTitle(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "upload_prefix_zh_with_user_prompt",
			raw:  "[已上传文件]\n- `uploads/8-16专业简介(1).docx`\n- `uploads/image.png`\n\n以下生成的所有图片都参考第二份文件",
			want: "以下生成的所有图片都参考第二份文件",
		},
		{
			name: "upload_only_zh_uses_filename",
			raw:  "请查看我刚上传的文件：\n- `uploads/20分钟.docx`",
			want: "20分钟.docx",
		},
		{
			name: "upload_prefix_en_with_user_prompt",
			raw:  "[Uploaded files]\n- `uploads/spec.pdf`\n\nSummarize the key architecture decisions",
			want: "Summarize the key ar…",
		},
		{
			name: "upload_only_en_uses_filename",
			raw:  "Please review the files I just uploaded:\n- `uploads/report-2026.pdf`",
			want: "report-2026.pdf",
		},
		{
			name: "upload_only_prefers_named_file_over_random_image",
			raw:  "请查看我刚上传的文件：\n- `uploads/img-a7f3c92e.png`\n- `uploads/需求说明.docx`",
			want: "需求说明.docx",
		},
		{
			name: "upload_only_random_image_falls_back_to_image_name",
			raw:  "请查看我刚上传的文件：\n- `uploads/img-a7f3c92e.png`",
			want: "img-a7f3c92e.png",
		},
		{
			name: "slash_command_with_multiline_body",
			raw:  "/swarm \n一张表复制提取数据\n一张表负责提供模板",
			want: "一张表复制提取数据",
		},
		{
			name: "slash_command_inline_body",
			raw:  "/swarm 像素级别复刻这个软件",
			want: "像素级别复刻这个软件",
		},
		{
			name: "bare_slash_command_returns_empty",
			raw:  "/status",
			want: "",
		},
		{
			name: "leading_mentions_with_newline",
			raw:  "@antigravity @codex-aihub \n排查工作区找不到的问题",
			want: "排查工作区找不到的问题",
		},
		{
			name: "fullwidth_mention",
			raw:  "＠codex 修复登录超时问题",
			want: "修复登录超时问题",
		},
		{
			name: "url_only_returns_empty",
			raw:  "https://example.com/some/path",
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, quickFallbackTitle(tc.raw))
		})
	}
}

func TestSanitizeGeneratedTitle(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "nested_quotes_and_markdown",
			raw:  "**「修复登录超时问题。」**\n额外说明",
			want: "修复登录超时问题",
		},
		{
			name: "preamble_line_skipped",
			raw:  "好的，会话标题如下：\n数据库慢查询索引优化",
			want: "数据库慢查询索引优化",
		},
		{
			name: "unclosed_think_stripped",
			raw:  "<think>thinking about the title without closing",
			want: "",
		},
		{
			name: "closed_think_then_title",
			raw:  "<think>internal</think>\n标题：优化移动端模型切换",
			want: "优化移动端模型切换",
		},
		{
			name: "rejects_warning_and_refusal",
			raw:  "⚠ PERMISSION_DENIED (code 403): The caller does not have permission",
			want: "",
		},
		{
			name: "rejects_chinese_refusal",
			raw:  "抱歉，我无法访问本地工作区文件",
			want: "",
		},
		{
			name: "rejects_placeholder_echo",
			raw:  "New conversation",
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, sanitizeGeneratedTitle(tc.raw))
		})
	}
}
