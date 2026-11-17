package proc

import (
	"context"
	"encoding/json"
	"time"

	"github.com/vpsmaster/app-mygo/internal/plugin"
)

// 编译期检查：Runner 实现根包的 ProcRunner。
var _ plugin.ProcRunner = (*Runner)(nil)

// RunProcess 实现 plugin.ProcRunner。
//
// 运行时错误（超时、被杀、输出过大、协议错误、非零退出）以 *Error 返回，消息已擦除密钥；
// 插件自己返回 {ok:false} 则是 ProcResult{OK:false, Error:...}，error 为 nil。
// Runner.SandboxFor 决定每个插件是否要 strict 隔离；Runner.OnResult 让管理器拿到
// 隔离状态与 stderr 日志（已擦除、有上限）。
func (r *Runner) RunProcess(ctx context.Context, req plugin.ProcRequest) (plugin.ProcResult, error) {
	allowed := make([]string, 0, len(req.Secrets))
	for k := range req.Secrets {
		allowed = append(allowed, k)
	}
	spec := Spec{
		PluginID:       req.PluginID,
		Dir:            req.Dir,
		Command:        req.Command,
		Timeout:        time.Duration(req.TimeoutS) * time.Second,
		AllowedSecrets: allowed,
	}
	if r.SandboxFor != nil {
		spec.Sandbox, spec.RequireIsolation = r.SandboxFor(req.PluginID)
	}
	res, err := r.Run(ctx, spec, Request{
		Action: req.Action, Profile: req.Profile,
		Params: req.Params, Settings: req.Settings, Secrets: req.Secrets,
	})
	if r.OnResult != nil && res != nil {
		r.OnResult(req.PluginID, res, err)
	}
	if err != nil {
		return plugin.ProcResult{}, err
	}
	out := plugin.ProcResult{OK: res.OK, Error: res.Error}
	if len(res.Result) > 0 {
		var data any
		if json.Unmarshal(res.Result, &data) == nil {
			out.Data = data
			if m, ok := data.(map[string]any); ok {
				if s, ok := m["summary"].(string); ok {
					out.Summary = s
				}
			}
		}
	}
	return out, nil
}
