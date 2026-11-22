package gui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// modelEdit is the provider form.
type modelEdit struct {
	id      string // "" = new
	name    string
	url     string
	model   string
	key     string // typed key; empty keeps the stored one
	hasKey  bool
	local   bool
	err     string
	probing bool
	probe   *llm.ProbeResult
}

// modelState is the "模型" page.
type modelState struct {
	loaded bool
	list   []core.ProviderInfo
	err    string
	edit   *modelEdit
	del    string
}

func (s *settingsSheet) modelPage() *modelState {
	if s.mdl == nil {
		s.mdl = &modelState{}
	}
	return s.mdl
}

func (ms *modelState) reload(a *App) {
	ms.loaded = true
	list, err := a.Core.Providers(context.Background())
	ms.list, ms.err = list, errText(err)
}

func (e *modelEdit) provider() store.Provider {
	return store.Provider{ID: e.id, Kind: "openai", Name: e.name, BaseURL: e.url, Model: e.model, Trusted: e.local}
}

// pageAI is the AI assistant page: the models the assistant uses, below them how it behaves, and then the access of
// external programs, the automatic approval, the tokens and the log. A model being edited takes the whole page.
func (a *App) pageAI(c *ui.Context, tk *Tokens) {
	ms := a.settings.modelPage()
	if !ms.loaded {
		ms.reload(a)
	}
	if ms.edit != nil {
		a.modelEditor(c, tk, ms)
		return
	}
	pageTitle(c, tk, tr("AI助手"), tr("模型需支持 OpenAI 兼容接口；每个修改动作默认都会弹窗问你。")+aiRedactNote())
	p := a.extPageState()
	a.refreshTokens(c, p)
	a.modelsBody(c, tk, ms)
	a.approvalBlock(c, tk, p)
	a.externalBody(c, tk, p)
}

// aiRedactNote is how the assistant redacts what goes to a model in the cloud (shared/rules/redact.yaml, package
// redact): the second half of the AI assistant page's description.
func aiRedactNote() string {
	return tr("发给云端模型的内容会先在本机自动脱敏：已登记服务器的 IP、主机名、用户名、密码和私钥口令，以及文本里认出的私钥、密钥和令牌、邮箱、域名、公网 IP 等，都换成 ‹IP_1›、‹fra-db-01.ip› 这样的占位符，同一个值在一段对话里始终对应同一个占位符。模型写出的命令经你确认、发往服务器时，才在本机把占位符还原成真实值，真实信息不会发给模型。标为本机的模型不脱敏。")
}

// modelsBody is the models and the assistant's behaviour: the blocks of the page below its title.
func (a *App) modelsBody(c *ui.Context, tk *Tokens, ms *modelState) {
	errorBox(c, tk, ms.err)
	ui.Row(c).Gap(8).Wrap().Children(func() {
		if accentButton(c, tk, tr("添加模型"), iPlus).Clicked() {
			ms.edit = &modelEdit{}
		}
		if smallButton(c, tk, tr("添加本机 Ollama"), iBolt).Clicked() {
			ms.edit = presetEdit(llm.Presets()[0])
		}
	})
	if len(ms.list) == 0 {
		a.block(c, tk, tr("已配置的模型"), nil, func() {
			rowi(c, tk, "none", tr("还没有模型"), "", nil)
		})
	} else {
		a.block(c, tk, fmt.Sprintf(tr("已配置的模型 · %d"), len(ms.list)), nil, func() {
			for _, p := range ms.list {
				p := p
				rowCustom(c, tk, "m-"+p.ID, func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, p.Name).FontSize(13).FontWeight(600).SingleLine()
						if p.Default {
							pill(c, tr("默认"), tk.Accent, tk.AccentWeak)
						}
					})
					sub := firstNonEmpty(p.Model, tr("未指定模型"))
					switch {
					case p.Trusted:
						sub += tr(" · 本机，不脱敏")
					case p.HasKey:
						sub += tr(" · Key 已存入钥匙串")
					default:
						sub += tr(" · 没有 Key")
					}
					ui.Text(c, sub).FontSize(11.5).TextColor(tk.Muted).SingleLine()
				}, func() {
					if !p.Default {
						if smallButton(c, tk, tr("设为默认"), nil).Clicked() {
							ms.err = errText(a.Core.SetDefaultProvider(context.Background(), p.ID))
							ms.reload(a)
						}
					}
					if a.iconButton(c, tk, iEdit, "", tr("编辑"), false, 0).Clicked() {
						ms.edit = &modelEdit{id: p.ID, name: p.Name, url: p.BaseURL, model: p.Model, local: p.Trusted, hasKey: p.HasKey}
					}
					armed := ms.del == p.ID
					lbl := tr("删除")
					if armed {
						lbl = tr("确认删除")
					}
					if dangerButton(c, tk, lbl, armed).Clicked() {
						if armed {
							ms.del = ""
							ms.err = errText(a.Core.DeleteProvider(context.Background(), p.ID))
							ms.reload(a)
						} else {
							ms.del = p.ID
						}
					}
				})
			}
		})
	}
	a.block(c, tk, tr("助手行为"), nil, func() {
		rowi(c, tk, "steps", tr("每条消息最多调用工具的轮数"), fmt.Sprintf(tr("默认 %d；对新开的对话生效"), assistant.DefaultMaxSteps), func() {
			ui.NumberInput(c, &a.settings.aiSteps, 1, maxAISteps, 5).Width(96)
		})
		if n := int(a.settings.aiSteps + 0.5); n >= 1 && n != a.aiSteps() {
			a.saveSetting(keyAISteps, strconv.Itoa(min(n, maxAISteps)))
		}
		a.visionRow(c, tk)
	})
}

func presetEdit(p llm.Preset) *modelEdit {
	return &modelEdit{name: p.Name, url: p.BaseURL, model: p.Model, local: p.Local}
}

func (a *App) modelEditor(c *ui.Context, tk *Tokens, ms *modelState) {
	e := ms.edit
	back, save := false, false
	ui.Row(c).Gap(8).Children(func() {
		back = smallButton(c, tk, tr("返回列表"), iLeft).Clicked()
		ui.Spacer(c)
		save = accentButton(c, tk, tr("保存"), iCheck).Clicked()
	})
	if back {
		ms.edit = nil
		return
	}
	if save {
		a.saveModel(ms)
		return
	}
	title := tr("添加模型")
	if e.id != "" {
		title = tr("编辑模型")
	}
	pageTitle(c, tk, title, "")
	errorBox(c, tk, e.err)
	if e.id == "" {
		ui.Row(c).Gap(6).Wrap().Children(func() {
			for _, p := range llm.Presets() {
				if chip(c, tk, p.Name, p.Name, e.name == p.Name).Clicked() {
					*e = *presetEdit(p)
				}
			}
		})
	}
	fieldRow(c, tk, tr("名称"), "", func() { ui.TextInput(c, &e.name).Placeholder(tr("例如：DeepSeek")) })
	fieldRow(c, tk, tr("接口地址"), tr("OpenAI 兼容，到 /v1 为止"), func() {
		ui.TextInput(c, &e.url).Placeholder("https://api.example.com/v1").Font(fontMono).FontSize(12.5)
	})
	fieldRow(c, tk, tr("模型名"), "", func() {
		ui.TextInput(c, &e.model).Placeholder(tr("例如：deepseek-chat")).Font(fontMono).FontSize(12.5)
	})
	hint := tr("只保存到系统钥匙串，不写入数据库或日志")
	if e.hasKey {
		hint = tr("已有 Key 存在钥匙串里；留空表示不修改")
	}
	fieldRow(c, tk, "API Key", hint, func() { ui.TextInput(c, &e.key).Password().Placeholder("sk-…") })
	rowi(c, tk, "local", tr("这是本机模型"), tr("数据不出本机，不需要 Key，不做脱敏"), func() {
		ui.Switch(c, &e.local).Label(tr("这是本机模型"))
	})
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		label := tr("测试连接")
		if e.probing {
			label = tr("测试中…")
		}
		if smallButton(c, tk, label, iRefresh).Clicked() && !e.probing {
			a.probeModel(e)
		}
		if r := e.probe; r != nil {
			if r.OK {
				pill(c, fmt.Sprintf(tr("连接正常 · %d ms"), r.Latency.Milliseconds()), tk.OK, tk.OKWeak)
			} else {
				ui.Text(c, r.Error).FontSize(12).TextColor(tk.Bad).Grow(1).MinWidth(0).Selectable()
			}
		}
	})
}

func (a *App) probeModel(e *modelEdit) {
	e.probing, e.probe = true, nil
	p, key := e.provider(), e.key
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		res := a.Core.ProbeProvider(ctx, p, key)
		a.update(func() { e.probing, e.probe = false, &res })
	}()
}

func (a *App) saveModel(ms *modelState) {
	e := ms.edit
	if _, err := a.Core.SaveProvider(context.Background(), e.provider(), strings.TrimSpace(e.key)); err != nil {
		e.err = err.Error()
		return
	}
	ms.edit = nil
	ms.reload(a)
}
