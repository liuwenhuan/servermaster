package agent

// Setting keys (table setting): the global configuration, and "agent.conf.<server id>" for one host's own.
const (
	KeyConfGlobal = "agent.conf.global"
	KeyConfPrefix = "agent.conf."
)

// The built-in command templates that install, configure and remove the service (shared/templates/builtin.yaml), and
// the names of their parameters.
const (
	TemplateInstall   = "agent-install"
	TemplateConfigure = "agent-configure"
	TemplateUninstall = "agent-uninstall"

	ParamConfig     = "配置"     // the text of agent.conf (install, configure)
	ParamDeleteData = "删除历史数据" // also delete the recorded data and the configuration (uninstall)
)
