package privacy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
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

func TestGuard_LiveLocalPasteGuardIfRunning(t *testing.T) {
	g := NewGuard(Config{Enabled: true, Endpoint: "http://127.0.0.1:20205"})
	status := g.Status(context.Background())
	if ok, _ := status["healthy"].(bool); !ok {
		t.Skip("local PasteGuard not running at 127.0.0.1:20205")
	}
	ctx := context.Background()
	raw := "你好，我叫张伟，联系人是李明华，推荐人高明华教授。手机号 13812345678，邮箱 zhangwei@example.com，身份证 11010519491231002X，住址：北京市海淀区中关村大街1号，密钥 sk-proj-AbCdEfGhIjKlMnOpQrStUvWxYz123456"
	masked, count, err := g.MaskPrompt(ctx, 99, "th-live", raw)
	require.NoError(t, err)
	require.GreaterOrEqual(t, count, 8)
	for _, secret := range []string{"张伟", "李明华", "高明华", "13812345678", "zhangwei@example.com", "11010519491231002X", "北京市海淀区中关村大街1号", "sk-proj-AbCdEfGhIjKlMnOpQrStUvWxYz123456"} {
		require.NotContains(t, masked, secret, "secret leaked into masked prompt: %s", secret)
	}
	// English NER via PasteGuard GLiNER
	enRaw := "My name is John Smith and I live in Berlin."
	enMasked, enCount, err := g.MaskPrompt(ctx, 99, "th-live", enRaw)
	require.NoError(t, err)
	require.GreaterOrEqual(t, enCount, 2)
	require.NotContains(t, enMasked, "John Smith")
	require.NotContains(t, enMasked, "Berlin")
	require.Equal(t, enRaw, g.UnmaskText(99, "th-live", enMasked))

	// Multi-turn coherence: standalone mention of "张伟" in turn 2 must still be masked with same placeholder.
	masked2, _, err := g.MaskPrompt(ctx, 99, "th-live", "把刚才那份报告发给张伟")
	require.NoError(t, err)
	require.NotContains(t, masked2, "张伟")
	// Round-trip unmask restores original text identically.
	require.Equal(t, raw, g.UnmaskText(99, "th-live", masked))
	require.Equal(t, "把刚才那份报告发给张伟", g.UnmaskText(99, "th-live", masked2))
}

func TestGuard_MockPasteGuardMultiTurnAndStreamUnmask(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/api/mask":
			var req pasteGuardMaskReq
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			masked := req.Text
			ctxMap := map[string]string{}
			var ents []pasteGuardMaskEntity
			if strings.Contains(masked, "张三") {
				masked = strings.ReplaceAll(masked, "张三", "[[PERSON_1]]")
				ctxMap["[[PERSON_1]]"] = "张三"
				ents = append(ents, pasteGuardMaskEntity{Type: "PERSON", Placeholder: "[[PERSON_1]]"})
			}
			if strings.Contains(masked, "李四") {
				masked = strings.ReplaceAll(masked, "李四", "[[PERSON_2]]")
				ctxMap["[[PERSON_2]]"] = "李四"
				ents = append(ents, pasteGuardMaskEntity{Type: "PERSON", Placeholder: "[[PERSON_2]]"})
			}
			_ = json.NewEncoder(w).Encode(pasteGuardMaskResp{
				Masked:   masked,
				Context:  ctxMap,
				Entities: ents,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	g := NewGuard(Config{Enabled: true, Endpoint: srv.URL})
	ctx := context.Background()

	// Turn 1: Static system prompt stays untouched; user section is masked by PasteGuard + deterministic rules.
	prompt1 := "[System Instructions]\nKeep answers concise.\n\n[User]\n我是张三，手机号 13900139000，邮箱 zhangsan@corp.cn"
	masked1, count1, err := g.MaskPrompt(ctx, 1, "th-1", prompt1)
	require.NoError(t, err)
	require.GreaterOrEqual(t, count1, 3)
	require.True(t, strings.HasPrefix(masked1, "[System Instructions]\nKeep answers concise.\n\n[User]\n"))
	require.NotContains(t, masked1, "张三")
	require.NotContains(t, masked1, "13900139000")
	require.NotContains(t, masked1, "zhangsan@corp.cn")
	require.Contains(t, masked1, "[[PERSON_1]]")
	require.Contains(t, masked1, "[[PHONE_1]]")
	require.Contains(t, masked1, "[[EMAIL_1]]")

	// Turn 2: Same name "张三" keeps [[PERSON_1]], new name "李四" becomes [[PERSON_2]] without collision.
	masked2, _, err := g.MaskPrompt(ctx, 1, "th-1", "请发给李四并抄送张三")
	require.NoError(t, err)
	require.Contains(t, masked2, "[[PERSON_1]]")
	require.Contains(t, masked2, "[[PERSON_2]]")
	require.NotContains(t, masked2, "张三")
	require.NotContains(t, masked2, "李四")

	// Streaming unmask across split placeholder chunks.
	unmasker := g.NewStreamUnmasker(1, "th-1")
	chunks := []string{
		"你好，[",
		"[PER",
		"SON_1]]！已通知 [[PERSON_",
		"2]",
		"]，并发送至 [[EM",
		"AIL_1]]（手机 [[PHONE_1]]）。",
	}
	var assembled strings.Builder
	for _, ch := range chunks {
		assembled.WriteString(unmasker.Write(ch))
	}
	assembled.WriteString(unmasker.Flush())
	require.Equal(t, "你好，张三！已通知 李四，并发送至 zhangsan@corp.cn（手机 13900139000）。", assembled.String())

	// ResetThread clears vault.
	g.ResetThread(1, "th-1")
	require.Equal(t, "[[PERSON_1]]", g.UnmaskText(1, "th-1", "[[PERSON_1]]"))
}

func TestGuard_FallbackWhenPasteGuardDown(t *testing.T) {
	// Point to closed port -> deterministic rules still protect ID/phone/email/keys when failClosed=false.
	g := NewGuard(Config{Enabled: true, Endpoint: "http://127.0.0.1:1", FailClosed: false})
	masked, count, err := g.MaskPrompt(context.Background(), 1, "th-fb", "身份证 11010519491231002X 手机 13800138000")
	require.NoError(t, err)
	require.Equal(t, 2, count)
	require.NotContains(t, masked, "11010519491231002X")
	require.NotContains(t, masked, "13800138000")
	require.Equal(t, "身份证 11010519491231002X 手机 13800138000", g.UnmaskText(1, "th-fb", masked))

	// With failClosed=true, error is returned.
	gStrict := NewGuard(Config{Enabled: true, Endpoint: "http://127.0.0.1:1", FailClosed: true})
	_, _, err = gStrict.MaskPrompt(context.Background(), 1, "th-fc", "hello")
	require.Error(t, err)
}

func TestGuard_PersistenceAndEscapedPlaceholders(t *testing.T) {
	vaultDir := t.TempDir()
	g1 := NewGuard(Config{Enabled: true, Endpoint: "http://127.0.0.1:1", VaultDir: vaultDir})
	masked, count, err := g1.MaskPrompt(context.Background(), 7, "th-persist", "我叫张伟，手机 13812345678")
	require.NoError(t, err)
	require.Equal(t, 2, count)
	require.Contains(t, masked, "[[PERSON_1]]")
	require.Contains(t, masked, "[[PHONE_1]]")
	g1.Close() // Simulate server restart (clears memory only)

	// New Guard instance pointing at same VaultDir must restore mappings transparently.
	g2 := NewGuard(Config{Enabled: true, Endpoint: "http://127.0.0.1:1", VaultDir: vaultDir})
	require.Equal(t, "你好张伟，电话 13812345678", g2.UnmaskText(7, "th-persist", `你好\[\[PERSON_1\]\]，电话 [[PHONE_1]]`))

	// Streaming byte-by-byte unmask with Markdown-escaped placeholders.
	su := g2.NewStreamUnmasker(7, "th-persist")
	streamed := `已通知 \[\[PERSON_1\]\] 和 [[PHONE_1]]，普通括号 [ok] 与反斜杠 \n 保持原样。`
	var out strings.Builder
	for i := 0; i < len(streamed); i++ {
		out.WriteString(su.Write(streamed[i : i+1]))
	}
	out.WriteString(su.Flush())
	require.Equal(t, `已通知 张伟 和 13812345678，普通括号 [ok] 与反斜杠 \n 保持原样。`, out.String())

	// Adding a second person after restart must allocate [[PERSON_2]], not collide with [[PERSON_1]].
	masked2, _, err := g2.MaskPrompt(context.Background(), 7, "th-persist", "联系人是李明华，抄送张伟")
	require.NoError(t, err)
	require.Contains(t, masked2, "[[PERSON_2]]")
	require.Contains(t, masked2, "[[PERSON_1]]")

	// ResetThread removes persisted vault file.
	g2.ResetThread(7, "th-persist")
	g3 := NewGuard(Config{Enabled: true, Endpoint: "http://127.0.0.1:1", VaultDir: vaultDir})
	require.Equal(t, "[[PERSON_1]]", g3.UnmaskText(7, "th-persist", "[[PERSON_1]]"))
}

func TestGuard_CircuitBreakerAndMaskTextFast(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("overloaded"))
	}))
	defer srv.Close()

	g := NewGuard(Config{Enabled: true, Endpoint: srv.URL, FailClosed: false})
	ctx := context.Background()

	// 1. First MaskPrompt hits PasteGuard, gets 503, opens circuit breaker, and falls back to local rules.
	masked1, count1, err := g.MaskPrompt(ctx, 3, "th-cb", "手机 13812345678")
	require.NoError(t, err)
	require.Equal(t, 1, count1)
	require.Contains(t, masked1, "[[PHONE_1]]")
	require.Equal(t, 1, hits)
	require.True(t, g.isCircuitOpen())

	// 2. Subsequent MaskPrompt while circuit is open must NOT make any HTTP call.
	masked2, count2, err := g.MaskPrompt(ctx, 3, "th-cb", "邮箱 alice@example.com 和 13812345678")
	require.NoError(t, err)
	require.Equal(t, 2, count2)
	require.Contains(t, masked2, "[[EMAIL_1]]")
	require.Contains(t, masked2, "[[PHONE_1]]")
	require.Equal(t, 1, hits, "open circuit breaker must short-circuit PasteGuard HTTP calls")

	// 3. MaskTextFast must NEVER hit PasteGuard even on a fresh guard with healthy endpoint.
	var fastHits int
	healthySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fastHits++
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"masked":"","context":{},"entities":[]}`))
	}))
	defer healthySrv.Close()

	gFast := NewGuard(Config{Enabled: true, Endpoint: healthySrv.URL})
	v := gFast.getOrCreateVault(4, "th-fast")
	v.Register("PERSON", "John Smith")

	out, n, err := gFast.MaskTextFast(ctx, 4, "th-fast", "Owner: John Smith, phone 13900139000")
	require.NoError(t, err)
	require.Equal(t, 2, n)
	require.NotContains(t, out, "John Smith")
	require.NotContains(t, out, "13900139000")
	require.Equal(t, 0, fastHits, "MaskTextFast must stay strictly local with zero PasteGuard HTTP calls")
}

func TestSplitStaticPromptPrefix_SkipsDedicatedWhiteboardSpecs(t *testing.T) {
	// 1. Wrapped initial dedicated whiteboard prompt under [System Instructions] + [User]
	wrappedInit := "[System Instructions]\nKeep concise.\n\n[User]\n# 白板教学回答格式（严格遵守）\n这里有静态教学规范示例 E=mc^2\n\n【学习者划选并希望用白板讲透的内容】\n联系人张伟，手机 13812345678"
	prefix, body := splitStaticPromptPrefix(wrappedInit)
	require.Contains(t, prefix, "# 白板教学回答格式（严格遵守）")
	require.NotContains(t, body, "# 白板教学回答格式")
	require.Contains(t, body, "联系人张伟，手机 13812345678")

	// 2. Direct compact follow-up dedicated whiteboard prompt
	directFollowUp := "# 白板教学续讲（沿用首轮 NDJSON 白板规范）\n严格只输出 NDJSON 行\n\n【学习者继续追问】\n请解释李明华的病例 13900139000"
	prefix2, body2 := splitStaticPromptPrefix(directFollowUp)
	require.Contains(t, prefix2, "# 白板教学续讲")
	require.NotContains(t, body2, "# 白板教学续讲")
	require.Contains(t, body2, "李明华")

	// 3. Verify MaskPrompt leaves static whiteboard spec untouched while masking dynamic quote PII
	g := NewGuard(Config{Enabled: true, Endpoint: "http://127.0.0.1:1", FailClosed: false})
	masked, count, err := g.MaskPrompt(context.Background(), 7, "th-wb", wrappedInit)
	require.NoError(t, err)
	require.GreaterOrEqual(t, count, 2)
	require.Contains(t, masked, "# 白板教学回答格式（严格遵守）\n这里有静态教学规范示例 E=mc^2")
	require.NotContains(t, masked, "张伟")
	require.NotContains(t, masked, "13812345678")
}

func TestGuard_PerUserToggleAndStatusForUser(t *testing.T) {
	ctx := context.Background()
	g := NewGuard(Config{Enabled: true, Endpoint: "http://127.0.0.1:1"})

	require.True(t, g.Enabled())
	require.True(t, g.EnabledForUser(1))
	require.True(t, g.EnabledForUser(2))

	st1On := g.StatusForUser(ctx, 1)
	require.Equal(t, true, st1On["enabled"])
	require.Equal(t, true, st1On["serverEnabled"])
	require.Equal(t, true, st1On["userEnabled"])

	// Disabling user 1 must not affect user 2.
	g.SetUserEnabled(1, false)
	require.False(t, g.EnabledForUser(1))
	require.True(t, g.EnabledForUser(2))

	st1Off := g.StatusForUser(ctx, 1)
	require.Equal(t, false, st1Off["enabled"])
	require.Equal(t, true, st1Off["serverEnabled"])
	require.Equal(t, false, st1Off["userEnabled"])

	// Re-enabling user 1 restores active status.
	g.SetUserEnabled(1, true)
	require.True(t, g.EnabledForUser(1))
	st1ReOn := g.StatusForUser(ctx, 1)
	require.Equal(t, true, st1ReOn["enabled"])
	require.Equal(t, true, st1ReOn["userEnabled"])

	// Server-disabled guard stays disabled regardless of user toggle.
	gDisabled := NewGuard(Config{Enabled: false})
	gDisabled.SetUserEnabled(1, true)
	require.False(t, gDisabled.EnabledForUser(1))
	stDisabled := gDisabled.StatusForUser(ctx, 1)
	require.Equal(t, false, stDisabled["enabled"])
	require.Equal(t, false, stDisabled["serverEnabled"])
	require.Equal(t, false, stDisabled["userEnabled"])
}

func TestGuard_UnmaskContinuesAfterDisableForExistingVault(t *testing.T) {
	g := NewGuard(Config{Enabled: true, Endpoint: "http://127.0.0.1:1"})
	masked, count, err := g.MaskTextFast(context.Background(), 5, "th-active", "联系人张伟，手机 13812345678")
	require.NoError(t, err)
	require.Equal(t, 2, count)
	require.Contains(t, masked, "[[PERSON_1]]")
	require.Contains(t, masked, "[[PHONE_1]]")

	// Admin disables Privacy Guard globally while active handles/turns are still draining.
	g.SetEnabled(false)
	require.False(t, g.Enabled())
	require.Equal(t, "联系人张伟，手机 13812345678", g.UnmaskText(5, "th-active", masked))

	// StreamUnmasker also restores previously issued placeholders.
	su := g.NewStreamUnmasker(5, "th-active")
	require.Equal(t, "已通知 张伟（13812345678）", su.Write("已通知 [[PERSON_1]]（[[PHONE_1]]）")+su.Flush())

	// A thread with no prior vault remains untouched.
	require.Equal(t, "[[PERSON_1]]", g.UnmaskText(5, "th-never-masked", "[[PERSON_1]]"))
}
