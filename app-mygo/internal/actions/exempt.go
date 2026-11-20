package actions

// Exempt lists the Core methods that are deliberately not actions, each with the reason. Every other exported Core
// method must be named in the Covers of some action (TestCoreMethodsCovered): that is how a new feature of the Core
// cannot be forgotten by the assistant, MCP and the CLI. Adding to this list needs a reason a reviewer would accept.
var Exempt = map[string]string{
	// plumbing: not features
	"Close":              "lifecycle",
	"Reload":             "internal refresh; the actions call it through Host.Reload",
	"Server":             "lookup used by the other methods",
	"CredentialsChanged": "internal: wakes monitoring after credentials were written by an import; the actions that write credentials call it",
	"Resolve":            "internal: turns a server id into a connection target (holds credentials)",
	"SentExchangeLocal":  "the plain form of SentExchange for the app's own window only; the actions (assistant.history_get) return the masked SentExchange",
	"Family":             "internal lookup",
	"Keychain":           "internal: hands the keychain to the export/import actions",
	"Runner":             "internal: builds the SSH runner",
	"OpenShell":          "interactive terminal; only a human at the terminal window uses it",
	"OpenKeptShell":      "interactive terminal (in a tmux session that survives a dropped connection); only a human at the terminal window uses it",
	"EndKeptShell":       "ends the tmux session of a terminal tab the user closed; part of the terminal window",
	"StartScheduler":     "lifecycle",
	"StartSchedulerWith": "lifecycle",
	"StopScheduler":      "lifecycle",
	"LLMClient":          "internal: builds the model client",
	// read helpers the test/ops actions use through other methods
	"RouteTargets": "read helper of the test actions",
	"SpeedTargets": "read helper of the test actions",
}
