package actions

// ReadOnly says whether an action only reads what the app already holds (lists, status, history, settings): nothing
// that runs on a server, probes the network, writes, or changes a setting. The window's view mode lets only these
// through. A new action is not read-only until it is listed here, so the safe default holds for what comes later.
func ReadOnly(name string) bool { return readOnlyActions[name] }

var readOnlyActions = map[string]bool{
	"server.list": true, "server.get": true, "server.credential_status": true,
	"group.list": true, "attention.list": true,
	"agent.status": true, "agent.events": true, "agent.history_charts": true,
	"billing.get": true, "billing.report": true, "billing.config_get": true, "billing.rates": true,
	"traffic.status": true, "traffic.tiers_get": true,
	"ops.status": true, "ops.job_history": true, "ops.job_detail": true, "ops.test_history": true,
	"assistant.history": true, "assistant.history_get": true,
	"settings.list": true, "settings.get": true,
	"template.list": true, "template.get": true, "template.schema": true, "template.validate": true,
	"model.list": true, "proxy.list": true, "proxy.get": true,
	"plugin.list": true, "plugin.describe": true, "plugin.schema": true, "plugin.validate": true,
	"data.inspect": true, "nettest.reputation_sources": true, "terminal.list": true,
}
