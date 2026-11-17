# ServerMaster

桌面 VPS 监控与维护软件（2026-11-14 起由 VPSMaster 改名为 ServerMaster；仓库目录名仍是 `vpsmaster/`，Go 模块路径仍是 `github.com/vpsmaster/...`，主机端已装的监控服务仍用 `vpsmaster-agent*` / `/usr/local/lib/vpsmaster` 等旧名，不改）。**只维护 `app-mygo/`**（Go + mygo GUI）；`app-nsh/` 已停止同步，不要改。`shared/` 是规则、测试数据、设计令牌、内置命令模板，可直接为 mygo 修改。

## 构建与测试

```bash
export PATH=$HOME/.local/go/bin:$PATH
cd app-mygo
go vet ./... && go test ./...          # nettest 的 TestFleetRouteAndBench 在高负载下偶发失败，单独重跑即可
go tool mygo build                      # 产物在 build/linux-amd64/servermaster
```

- 界面中文写在源码里，用 `tr("…")`（gui）/ `i18n.Tr("…")`（其他包）包起来；英文放 `internal/i18n/lang/en*.json`（同一语言码的多个文件会合并）。`go test ./internal/i18n` 会检查每个字面量都有英文。
- 截图只写文件（`VPSM_SHOTS` 目录），不要内联。密钥只放系统钥匙串。不要按名字批量 kill 进程（用户可能开着自己的 vpsmaster）。

## 新功能必须是「动作」（AI 助手 / MCP / CLI 全覆盖规则）

应用里能做的每件事都要登记为 `internal/actions` 里的动作；助手工具、MCP、CLI、助手系统提示里的能力清单全部由注册表生成，所以**没有动作就等于功能没做完**。设计见 `spec/design/actions.md`。

新增一个功能时：

1. 在 `internal/actions/<领域>.go` 里 `register(...)` 一个或几个 `Action`：英文 `Summary`、类型化 `Params`（密码/密钥用 `Secret`）、`Risk`（只读 `Low` / 新增修改 `Medium` / 删除覆盖改凭据 `High`）、中文 `Describe`（用户审批时看到的一句话）、`Covers`（它暴露的 `core.Core` 方法名）、`Run`。
2. 如果新增了 `core.Core` 的导出方法：要么出现在某个动作的 `Covers`，要么加进 `internal/actions/exempt.go` 的 `Exempt` 并写明理由。`TestCoreMethodsCovered` 会在漏掉时失败。
3. 如果新增了用户设置：用 `actions.RegisterSetting` 登记（类型/范围/默认值；影响安全的设置 `AIWritable:false`），或 `actions.RegisterNotOpen` 写明为什么不开放。
4. 界面上的按钮尽量也走同一个动作（`registry.Call`），而不是另写一份逻辑。
5. 给动作配一条助手场景测试（`shared/testdata/assistant`）。

安全底线：AI 不能修改审批策略、访问令牌、MCP 开关；`Secret` 参数在审计和审批文本里是 `***`，结果里绝不返回；应用内助手只见占位符（`ask_secret` 在聊天里弹输入框），外部调用默认由应用里的弹窗收集密码。

## 自定义命令（模板）

写法见 `app-mygo/docs/commands-spec.md`（命令规范 v2：参数、条件显示、结果协议 `__VPSM_RESULT__`、lint/test）。新的内置命令放 `shared/templates/builtin.yaml`，需要 root 的写 `root: true`。
