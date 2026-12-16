package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

type studioAgent struct {
	conn    *acp.AgentSideConnection
	persona string
	mu      sync.Mutex
	seq     int
}

func (a *studioAgent) Initialize(_ context.Context, _ acp.InitializeRequest) (acp.InitializeResponse, error) {
	return acp.InitializeResponse{
		ProtocolVersion:   acp.ProtocolVersionNumber,
		AgentCapabilities: acp.AgentCapabilities{LoadSession: true},
	}, nil
}
func (a *studioAgent) Authenticate(_ context.Context, _ acp.AuthenticateRequest) (acp.AuthenticateResponse, error) {
	return acp.AuthenticateResponse{}, nil
}
func (a *studioAgent) NewSession(_ context.Context, _ acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	a.mu.Lock()
	a.seq++
	id := fmt.Sprintf("v3-studio-%d", a.seq)
	a.mu.Unlock()
	return acp.NewSessionResponse{SessionId: acp.SessionId(id)}, nil
}
func (a *studioAgent) LoadSession(_ context.Context, _ acp.LoadSessionRequest) (acp.LoadSessionResponse, error) {
	return acp.LoadSessionResponse{}, nil
}
func (a *studioAgent) CloseSession(_ context.Context, _ acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	return acp.CloseSessionResponse{}, nil
}
func (a *studioAgent) DeleteSession(_ context.Context, _ acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	return acp.DeleteSessionResponse{}, nil
}
func (a *studioAgent) Logout(_ context.Context, _ acp.LogoutRequest) (acp.LogoutResponse, error) {
	return acp.LogoutResponse{}, nil
}
func (a *studioAgent) ListSessions(_ context.Context, _ acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	return acp.ListSessionsResponse{}, nil
}
func (a *studioAgent) ResumeSession(_ context.Context, _ acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	return acp.ResumeSessionResponse{}, nil
}
func (a *studioAgent) Cancel(_ context.Context, _ acp.CancelNotification) error { return nil }
func (a *studioAgent) SetSessionMode(_ context.Context, _ acp.SetSessionModeRequest) (acp.SetSessionModeResponse, error) {
	return acp.SetSessionModeResponse{}, nil
}
func (a *studioAgent) SetSessionConfigOption(_ context.Context, _ acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	return acp.SetSessionConfigOptionResponse{}, nil
}

func (a *studioAgent) stream(ctx context.Context, sid acp.SessionId, text string) {
	for _, chunk := range strings.SplitAfter(text, "\n") {
		if ctx.Err() != nil {
			return
		}
		_ = a.conn.SessionUpdate(ctx, acp.SessionNotification{
			SessionId: sid,
			Update:    acp.UpdateAgentMessageText(chunk),
		})
		time.Sleep(12 * time.Millisecond)
	}
}

func (a *studioAgent) emitUsage(ctx context.Context, sid acp.SessionId, tokens int, cost float64) {
	_ = a.conn.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: sid,
		Update: acp.SessionUpdate{
			UsageUpdate: &acp.SessionUsageUpdate{
				Used: tokens,
				Size: 128000,
				Cost: &acp.Cost{Amount: cost, Currency: "USD"},
			},
		},
	})
}

func (a *studioAgent) Prompt(ctx context.Context, req acp.PromptRequest) (acp.PromptResponse, error) {
	var prompt string
	for _, b := range req.Prompt {
		if b.Text != nil {
			prompt += b.Text.Text
		}
	}

	// Structured ProfileLearn ACP handling (used by Actor Runtime's Learn Lens).
	if strings.HasPrefix(prompt, "[Profile: learn:generate]") {
		respJSON := buildLearnGenerateJSON(prompt)
		a.stream(ctx, req.SessionId, respJSON)
		a.emitUsage(ctx, req.SessionId, 420, 0.0011)
		return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	}
	if strings.HasPrefix(prompt, "[Profile: learn:retell]") {
		respJSON := buildLearnRetellJSON(prompt)
		a.stream(ctx, req.SessionId, respJSON)
		a.emitUsage(ctx, req.SessionId, 240, 0.0006)
		return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	}

	lower := strings.ToLower(prompt)

	_ = a.conn.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: req.SessionId,
		Update:    acp.UpdateAgentThoughtText("核对租户工作区快照基线与能力边界，生成结构化执行计划。"),
	})

	_ = a.conn.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: req.SessionId,
		Update: acp.SessionUpdate{
			Plan: &acp.SessionUpdatePlan{
				Entries: []acp.PlanEntry{
					{Content: "加载事件日志上下文", Priority: acp.PlanEntryPriorityHigh, Status: acp.PlanEntryStatusCompleted},
					{Content: "核查工作区状态", Priority: acp.PlanEntryPriorityMedium, Status: acp.PlanEntryStatusInProgress},
					{Content: "产出结构化结果", Priority: acp.PlanEntryPriorityMedium, Status: acp.PlanEntryStatusPending},
				},
			},
		},
	})

	_ = a.conn.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: req.SessionId,
		Update: acp.SessionUpdate{
			ToolCall: &acp.SessionUpdateToolCall{
				ToolCallId: "tc-kernel",
				Title:      "Inspect Snapshot Workspace",
				Kind:       acp.ToolKindRead,
				Status:     acp.ToolCallStatusCompleted,
				RawInput:   map[string]any{"layer": "workspace", "mode": "snapshot-native"},
				RawOutput:  map[string]any{"status": "verified", "isolation": "tenant-sandbox"},
			},
		},
	})

	if strings.Contains(lower, "/perm") || strings.Contains(lower, "审批") {
		title := "Run workspace verification command"
		permResp, err := a.conn.RequestPermission(ctx, acp.RequestPermissionRequest{
			SessionId: req.SessionId,
			ToolCall:  acp.ToolCallUpdate{ToolCallId: "tc-perm", Title: &title},
			Options: []acp.PermissionOption{
				{OptionId: "allow_once", Name: "允许本次", Kind: acp.PermissionOptionKindAllowOnce},
				{OptionId: "allow_always", Name: "始终放行", Kind: acp.PermissionOptionKindAllowAlways},
				{OptionId: "reject_once", Name: "拒绝", Kind: acp.PermissionOptionKindRejectOnce},
			},
		})
		if err != nil || permResp.Outcome.Selected == nil || strings.HasPrefix(string(permResp.Outcome.Selected.OptionId), "reject") {
			a.stream(ctx, req.SessionId, "已拦截本次命令执行，工作区快照保持不变。")
			a.emitUsage(ctx, req.SessionId, 180, 0.0004)
			return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
		}
		a.stream(ctx, req.SessionId, "PolicyGate 审批通过，已完成工作区核验。")
		a.emitUsage(ctx, req.SessionId, 220, 0.0005)
		return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	}

	if strings.Contains(lower, "/edit") || strings.Contains(lower, "快照") {
		note := fmt.Sprintf("# im 小明 Snapshot Demo\n\nUpdated at %s\n\nPrompt: %s\n", time.Now().Format(time.RFC3339), strings.TrimSpace(prompt))
		_, err := a.conn.WriteTextFile(ctx, acp.WriteTextFileRequest{
			SessionId: req.SessionId,
			Path:      "notes/v3-snapshot-demo.md",
			Content:   note,
		})
		if err == nil {
			_ = a.conn.SessionUpdate(ctx, acp.SessionNotification{
				SessionId: req.SessionId,
				Update: acp.SessionUpdate{
					ToolCall: &acp.SessionUpdateToolCall{
						ToolCallId: "tc-write",
						Title:      "Write notes/v3-snapshot-demo.md",
						Kind:       acp.ToolKindEdit,
						Status:     acp.ToolCallStatusCompleted,
						RawInput:   map[string]any{"path": "notes/v3-snapshot-demo.md"},
						RawOutput:  map[string]any{"written": true},
					},
				},
			})
			_ = a.conn.SessionUpdate(ctx, acp.SessionNotification{
				SessionId: req.SessionId,
				Update: acp.SessionUpdate{
					Plan: &acp.SessionUpdatePlan{
						Entries: []acp.PlanEntry{
							{Content: "加载事件日志上下文", Priority: acp.PlanEntryPriorityHigh, Status: acp.PlanEntryStatusCompleted},
							{Content: "写入并捕获工作区快照", Priority: acp.PlanEntryPriorityMedium, Status: acp.PlanEntryStatusCompleted},
							{Content: "生成 Diff 与回滚锚点", Priority: acp.PlanEntryPriorityMedium, Status: acp.PlanEntryStatusCompleted},
						},
					},
				},
			})
			a.stream(ctx, req.SessionId, "已写入 `notes/v3-snapshot-demo.md`。本回合已自动生成不可变 **StateRef 快照**，点击本条消息下方的快照胶囊即可在右侧 Live Canvas 查看 Diff 或一键时光回滚。\n")
			a.emitUsage(ctx, req.SessionId, 340, 0.0008)
			return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
		}
	}

	if strings.Contains(lower, "/ask") || strings.Contains(lower, "提问卡") {
		reply := "请直接通过下方交互卡确认下一步策略：\n\n" +
			"<im-xiaoming-ask-question>\n" +
			"**画布协作模式**\n" +
			"你希望接下来优先在右侧 Live Canvas 打开哪一个透镜？\n" +
			"- **Snapshot Diff 透镜** — 查看当前回合改动并体验一键时光回滚\n" +
			"- **Review 审阅透镜** — 针对文档锚点批注并导出原生 docx 修订\n" +
			"- **Learn 白板透镜** — 生成可交互步进 SVG 概念图与复述检验\n" +
			"</im-xiaoming-ask-question>\n"
		a.stream(ctx, req.SessionId, reply)
		a.emitUsage(ctx, req.SessionId, 260, 0.0006)
		return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	}

	_ = a.conn.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: req.SessionId,
		Update: acp.SessionUpdate{
			Plan: &acp.SessionUpdatePlan{
				Entries: []acp.PlanEntry{
					{Content: "加载事件日志上下文", Priority: acp.PlanEntryPriorityHigh, Status: acp.PlanEntryStatusCompleted},
					{Content: "核查工作区状态", Priority: acp.PlanEntryPriorityMedium, Status: acp.PlanEntryStatusCompleted},
					{Content: "产出结构化结果", Priority: acp.PlanEntryPriorityMedium, Status: acp.PlanEntryStatusCompleted},
				},
			},
		},
	})

	if a.persona == "critic" {
		reply := fmt.Sprintf("### 架构审阅视角\n\n关于「%s」：\n\n1. **真相唯一性**：所有变更以单调 `seq` 落入租户 Journal，断线重连零漂移。\n2. **安全边界**：路径读写与终端均受 `PolicyGate` 与 OS 沙箱拦截，杜绝越权访问。\n3. **交互建议**：划选任意段落即可拉出同源 Anchor 侧边线程。\n", strings.TrimSpace(prompt))
		a.stream(ctx, req.SessionId, reply)
	} else {
		reply := fmt.Sprintf("### im 小明 已完成响应\n\n你刚刚发送了：%s\n\n当前引擎基于 **Event Journal + Snapshot Workspace + Actor Runtime + Artifact/Lens** 四大原语运行：\n\n- 输入 `/edit` 写入示例文件并触发**自动回合快照、在线 Diff 与一键时光回滚**\n- 输入 `/perm` 触发 **PolicyGate 交互式权限审批卡**\n- 输入 `/ask` 触发**结构化交互提问卡**\n- 在本段文字上**直接鼠标划选任意片段**，原地弹出浮条体验 **QuickAsk、Review 批注与 Learn SVG 白板**\n", strings.TrimSpace(prompt))
		a.stream(ctx, req.SessionId, reply)
	}

	a.emitUsage(ctx, req.SessionId, 380, 0.0009)
	return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}

func buildLearnGenerateJSON(prompt string) string {
	title := extractSection(prompt, "Title:", "Source:")
	source := extractSection(prompt, "Source:", "Return ONLY")
	if title == "" {
		title = "概念白板拆解"
	}
	esc := func(s string, max int) string {
		s = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(strings.TrimSpace(s))
		r := []rune(s)
		if len(r) > max {
			return string(r[:max]) + "…"
		}
		return s
	}
	svg := fmt.Sprintf(`<svg viewBox="0 0 680 260" xmlns="http://www.w3.org/2000/svg" class="wb-svg">
  <defs>
    <marker id="arrow" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
      <path d="M 0 1 L 10 5 L 0 9 z" fill="currentColor" opacity="0.65"/>
    </marker>
  </defs>
  <g data-step="1">
    <rect x="24" y="84" width="170" height="84" rx="12" fill="none" stroke="currentColor" stroke-width="1.6"/>
    <text x="109" y="118" text-anchor="middle" font-size="13" font-weight="600" fill="currentColor">1. 问题与约束</text>
    <text x="109" y="142" text-anchor="middle" font-size="11" fill="currentColor" opacity="0.72">%s</text>
  </g>
  <g data-step="2">
    <line x1="194" y1="126" x2="246" y2="126" stroke="currentColor" stroke-width="1.6" marker-end="url(#arrow)"/>
    <rect x="252" y="68" width="180" height="116" rx="14" fill="currentColor" fill-opacity="0.06" stroke="currentColor" stroke-width="1.8"/>
    <text x="342" y="112" text-anchor="middle" font-size="14" font-weight="600" fill="currentColor">2. %s</text>
    <text x="342" y="140" text-anchor="middle" font-size="11" fill="currentColor" opacity="0.8">确定性机制与核心不变量</text>
  </g>
  <g data-step="3">
    <line x1="432" y1="126" x2="484" y2="126" stroke="currentColor" stroke-width="1.6" marker-end="url(#arrow)"/>
    <rect x="490" y="84" width="166" height="84" rx="12" fill="none" stroke="currentColor" stroke-width="1.6" stroke-dasharray="4 3"/>
    <text x="573" y="118" text-anchor="middle" font-size="13" font-weight="600" fill="currentColor">3. 迁移与反例</text>
    <text x="573" y="142" text-anchor="middle" font-size="11" fill="currentColor" opacity="0.72">边界条件 · 费曼复述</text>
  </g>
</svg>`, esc(source, 18), esc(title, 14))

	doc := map[string]any{
		"whiteboardSvg": svg,
		"steps": []map[string]string{
			{"id": "s1", "title": "问题抓手", "summary": fmt.Sprintf("围绕「%s」提炼最小输入前提与核心张力。", title)},
			{"id": "s2", "title": "核心机制", "summary": fmt.Sprintf("定位「%s」中的关键不变量，区分本质与实现细节。", title)},
			{"id": "s3", "title": "边界检验", "summary": "构造一个破坏前提的反例，并用自己的语言复述完整因果链。"},
		},
		"mentalModels": []map[string]string{
			{"name": "单一真相源", "explanation": "派生视图由不可变事实流确定性生成，消灭双轨漂移。", "example": "Journal -> Projection"},
			{"name": "纵深防御", "explanation": "授权、路径与 OS 隔离层层收口，不依赖单一防线。", "example": "PolicyGate + Sandbox"},
		},
	}
	b, _ := json.Marshal(doc)
	return string(b)
}

func buildLearnRetellJSON(prompt string) string {
	ref := extractSection(prompt, "Reference:", "User Retell:")
	retell := extractSection(prompt, "User Retell:", "Return ONLY")
	overlap := lexicalOverlapRatio(ref, retell)
	runes := len([]rune(strings.TrimSpace(retell)))

	score := 55
	switch {
	case runes < 12:
		score = 45
	case overlap >= 0.25 && runes >= 30:
		score = 92
	case overlap >= 0.15 || runes >= 35:
		score = 84
	default:
		score = 68
	}
	feedback := "复述清晰，抓住了主要机制与因果链。"
	if score < 60 {
		feedback = "复述偏简略，建议补全因果机制和至少一个失效边界条件。"
	} else if score < 88 {
		feedback = "主线正确，可进一步补充原片段中的关键不变量与边界约束。"
	}
	b, _ := json.Marshal(map[string]any{"score": score, "feedback": feedback})
	return string(b)
}

func lexicalOverlapRatio(ref, retell string) float64 {
	refRunes := map[rune]bool{}
	for _, r := range ref {
		if r > ' ' {
			refRunes[r] = true
		}
	}
	if len(refRunes) == 0 {
		return 0.3
	}
	hits := 0
	seen := map[rune]bool{}
	for _, r := range retell {
		if r > ' ' && refRunes[r] && !seen[r] {
			seen[r] = true
			hits++
		}
	}
	return float64(hits) / float64(len(refRunes))
}

func extractSection(text, startMark, endMark string) string {
	i := strings.Index(text, startMark)
	if i < 0 {
		return ""
	}
	s := text[i+len(startMark):]
	if endMark != "" {
		if j := strings.Index(s, endMark); j >= 0 {
			s = s[:j]
		}
	}
	return strings.TrimSpace(s)
}

func main() {
	persona := flag.String("persona", "pilot", "agent persona")
	flag.Parse()
	ag := &studioAgent{persona: *persona}
	conn := acp.NewAgentSideConnection(ag, os.Stdout, os.Stdin)
	ag.conn = conn
	<-conn.Done()
}
