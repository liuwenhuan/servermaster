package pkg

// 清单类型来自根包 internal/plugin（plug-engine）。本文件只做薄封装。

import (
	"regexp"

	"github.com/vpsmaster/app-mygo/internal/plugin"
)

type (
	Manifest   = plugin.Manifest
	ActionSpec = plugin.ActionSpec
)

var idRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)

// ValidID 判断插件 id 是否合法。
func ValidID(id string) bool { return idRe.MatchString(id) }

// parseManifest 严格解析并校验；problems 是 Validate 的 error 级问题（已拼成一行一条）。
func parseManifest(data []byte) (*Manifest, []string, error) {
	m, err := plugin.Parse(data)
	if err != nil {
		return nil, nil, err
	}
	var problems []string
	for _, f := range plugin.Validate(m) {
		if f.Severity == plugin.SevError {
			problems = append(problems, f.String())
		}
	}
	return m, problems, nil
}

// parseManifestLoose 只解析不校验（读已安装的旧版用）。
func parseManifestLoose(data []byte) (*Manifest, error) { return plugin.Parse(data) }

func manifestDanger(m *Manifest) bool { return plugin.IsDangerous(m) || m.Permissions.Process }

func isProcessAction(a ActionSpec) bool { return a.Run == "process" }

// effectiveRisk：声明风险与方法下限取高；进程动作下限为 medium。
func effectiveRisk(a ActionSpec) string { return plugin.EffectiveRisk(&a).String() }
