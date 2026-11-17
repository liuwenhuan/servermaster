package actions

import (
	"context"
	"slices"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// The settings of the approval policy and of the external access. None of them can be changed by the assistant
// (AIWritable false): the approval policy, the access tokens and the switch of the control channel stay in the user's
// hands. The GUI reads and writes them under the same keys.

var approveLevels = []string{"off", "read", "medium", "high"}

// The approval level of one conversation of the in-app assistant (assistant.Approval: ask, read, medium) is chosen by
// the user in the conversation's window. KeyAssistantMax caps it, KeyAssistantDefault is the level a new conversation
// starts with; AssistantLevels are their values, lowest first. High risk is never approved by a conversation level.
const (
	KeyAssistantMax     = "approve.assistant_max"
	KeyAssistantDefault = "approve.assistant_default"
)

// AssistantLevels are the values of KeyAssistantMax and KeyAssistantDefault, lowest first.
var AssistantLevels = []string{"ask", "read", "medium"}

// Open decisions of spec/design/ai-composer.md, set to the recommended answers until the user decides:
//   - DefaultAssistantMax (Q10): the default cap of a conversation's level ("medium" recommended, "read" is stricter);
//   - AssistantGlobalAuto (Q5): whether the old global setting approve.assistant (up to high, with approve.high_ok) still
//     approves calls of the in-app assistant. false: the conversation level replaces it; approve.assistant is migrated
//     once into approve.assistant_default (MigrateAssistantApproval) and approve.high_ok is for external callers only.
const (
	DefaultAssistantMax     = "medium"
	DefaultAssistantDefault = "read"
	AssistantGlobalAuto     = false
)

// KeyAssistantNotice is set by MigrateAssistantApproval to "high_dropped" when the old setting approved high risk
// for the assistant; the interface tells the user once and clears it.
const KeyAssistantNotice = "approve.assistant_notice"

// keyApproveAssistant is the old global level of the in-app assistant.
const keyApproveAssistant = "approve.assistant"

// ClampAssistantLevel returns level, or max when level is above it (unknown values count as "read").
func ClampAssistantLevel(level, max string) string {
	li, mi := slices.Index(AssistantLevels, level), slices.Index(AssistantLevels, max)
	if li < 0 {
		li = 1
	}
	if mi < 0 {
		mi = 1
	}
	return AssistantLevels[min(li, mi)]
}

// MigrateAssistantApproval moves the old setting approve.assistant into approve.assistant_default once (off and read
// become read; medium and high become medium, high with the notice KeyAssistantNotice), clamped to the cap. It does
// nothing when AssistantGlobalAuto is true, when approve.assistant_default is already set or approve.assistant never
// was. It reports whether it changed something.
func MigrateAssistantApproval(ctx context.Context, st *store.Store) bool {
	const unset = "\x00unset"
	if AssistantGlobalAuto || st == nil || st.Setting(ctx, KeyAssistantDefault, unset) != unset {
		return false
	}
	old := st.Setting(ctx, keyApproveAssistant, unset)
	if old == unset {
		return false
	}
	def := DefaultAssistantDefault
	switch old {
	case "medium", "high":
		def = "medium"
	}
	def = ClampAssistantLevel(def, st.Setting(ctx, KeyAssistantMax, DefaultAssistantMax))
	_ = st.SetSetting(ctx, KeyAssistantDefault, def)
	if old == "high" {
		_ = st.SetSetting(ctx, KeyAssistantNotice, "high_dropped")
	}
	return true
}

func init() {
	lv := func(key, label, who string) Setting {
		return Setting{Key: key, Label: label, Type: Enum, Enum: approveLevels, Default: "off",
			Desc: "Up to which risk level " + who + " is approved without asking the user (off, read, medium, high). Not changeable by the assistant."}
	}
	highDesc := "High-risk actions of external callers (MCP, command line) may be auto-approved too, when approve.external says high. Not changeable by the assistant."
	if AssistantGlobalAuto {
		RegisterSetting(Setting{Key: keyApproveAssistant, Label: i18n.Tr("助手自动批准"), Type: Enum, Enum: approveLevels, Default: "off",
			Desc: "Up to which risk level the in-app assistant is approved without asking the user (off, read, medium, high). Not changeable by the assistant."})
		highDesc = "High-risk actions may be auto-approved too, when the level above says high. Not changeable by the assistant."
	} else {
		RegisterNotOpen(keyApproveAssistant, "replaced by approve.assistant_max / approve.assistant_default (migrated once by MigrateAssistantApproval)")
	}
	RegisterNotOpen(KeyAssistantNotice, "a one-time notice of the migration of approve.assistant, shown and cleared by the interface")
	for _, s := range []Setting{
		lv("approve.external", i18n.Tr("外部调用自动批准"), "an external caller (MCP or command line)"),
		{Key: "approve.high_ok", Label: i18n.Tr("允许自动批准高风险"), Type: Bool, Default: "false",
			Desc: highDesc},
		{Key: KeyAssistantMax, Label: i18n.Tr("助手会话最高可选"), Type: Enum, Enum: AssistantLevels, Default: DefaultAssistantMax,
			Desc: "The highest automatic approval a conversation of the in-app assistant may choose: ask (everything asks), read (read-only runs by itself) or medium (medium risk too). High risk always asks. Not changeable by the assistant."},
		{Key: KeyAssistantDefault, Label: i18n.Tr("新对话默认自动执行"), Type: Enum, Enum: AssistantLevels, Default: DefaultAssistantDefault,
			Desc: "The automatic-approval level a new conversation of the in-app assistant starts with; never above approve.assistant_max. Not changeable by the assistant."},
		{Key: "mcp.enabled", Label: i18n.Tr("允许外部程序连接"), Type: Bool, Default: "false",
			Desc: "Whether the local control channel for MCP clients and the command line is open. Not changeable by the assistant."},
		{Key: "mcp.allow_secrets", Label: i18n.Tr("允许外部调用直接传密码"), Type: Bool, Default: "false",
			Desc: "External callers may pass passwords as arguments instead of the user typing them in a dialog. Not changeable by the assistant."},
	} {
		s.AIWritable = false
		RegisterSetting(s)
	}
	RegisterNotOpen("access.tokens", "access tokens (hashes): the assistant must not see or change them")
	RegisterNotOpen("ai.action_log", "the audit trail of the actions")
	RegisterNotOpen("ai.session_approve", "the approval level of one open conversation: chosen by the user in its window only, never stored")
}
