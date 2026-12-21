package sensitive

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestDeterministicChinesePIIAndSecrets(t *testing.T) {
	// Valid GB 11643-1999 sample ID (synthetic): 11010519491231002X
	input := "你好，我叫张伟，联系人是李明华，推荐人高明华教授。联系邮箱 test.user@example.com，手机 13812345678，身份证 11010519491231002X，护照号 E12345678，学号 2024010088，住址：北京市海淀区中关村大街1号，密钥 sk-proj-AbCdEfGhIjKlMnOpQrStUvWxYz123456"
	spans := DetectDeterministic(input)

	byType := map[string][]string{}
	for _, sp := range spans {
		byType[sp.Type] = append(byType[sp.Type], sp.Text)
	}
	require.Equal(t, []string{"张伟", "李明华", "高明华"}, byType["PERSON"])
	require.Equal(t, []string{"test.user@example.com"}, byType["EMAIL"])
	require.Equal(t, []string{"13812345678"}, byType["PHONE"])
	require.Contains(t, byType["ID_CARD"], "11010519491231002X")
	require.Contains(t, byType["ID_CARD"], "2024010088")
	require.Equal(t, []string{"E12345678"}, byType["PASSPORT"])
	require.Equal(t, []string{"北京市海淀区中关村大街1号"}, byType["ADDRESS"])
	require.Equal(t, []string{"sk-proj-AbCdEfGhIjKlMnOpQrStUvWxYz123456"}, byType["API_KEY"])

	// Must not false-positive on roles, im 小明, unlabeled invalid ID checksum, Unix ms timestamps, or npm packages.
	safe := "我是程序员，正在用 im 小明。时间戳 1733730000123，随机数字 110105194912310021，包 @agentclientprotocol/codex-acp@latest，图片 icon@2x.png"
	require.Empty(t, DetectDeterministic(safe))
}
