package actions

// file.view: the assistant looks at a picture the user attached. The picture is not in the result (a tool result is
// text): the action hands it to the conversation through Caller.Image, and the assistant engine sends it with the next
// message to the model. Pixels cannot be redacted, so this works only for a picture the user turned on one by one (L4)
// and only for the in-app assistant. See spec/design/assistant-files.md, 3.3.

import (
	"context"
	"errors"
	"fmt"

	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

func init() {
	register(imlViewActions)
	s := Setting{Key: llm.SettingVision, Label: i18n.Tr("模型是否支持图片"), Type: Enum, Enum: []string{"auto", "yes", "no"}, Default: "auto",
		Desc: "Whether the language model takes pictures: auto guesses from the model name, yes and no decide. Not changeable by the assistant."}
	s.AIWritable = false
	RegisterSetting(s)
}

func imlViewActions() []Action {
	return []Action{{
		Domain: "file", Op: "view",
		Summary: "Look at a picture attachment (PNG, JPEG, GIF, WebP). Works only for a picture the user turned on for you (file.list shows level L4) and when the model takes pictures. The picture comes to you with the next message; the result here only says it was sent. A large picture is scaled down and its metadata is removed. A picture cannot be redacted: do not repeat passwords, keys or addresses you read in it, and never claim to have seen a picture that file.view did not accept.",
		Params:  []Param{factFileParam("The picture attachment to look at.")},
		Risk:    risk.Low,
		Describe: func(a Args) string {
			return fmt.Sprintf(i18n.Tr("让助手查看图片 %s"), a.Str("file"))
		},
		Prepare: factReadPrepare("view"),
		Run:     imlView,
		Covers:  []string{"files:view"},
	}}
}

func imlView(ctx context.Context, e *Env, a Args) (Result, error) {
	ci := callFrom(ctx)
	st, ok := preparedState(ctx).(*factState)
	if !ok {
		p, err := factReadPrepare("view")(ctx, e, a)
		if err != nil {
			return Result{}, err
		}
		st = p.State.(*factState)
	}
	att := st.att
	switch {
	case att.HardDeny:
		return Result{}, factDenied("%s is a protected file (key or credential): it is never sent to you", att.Name)
	case att.Kind != files.KindImage:
		return Result{}, fail("bad_args", ErrBadArgs, "%s is not a picture (it is %s): use file.inspect or file.peek", att.Name, att.Kind)
	case att.Level < files.L4:
		return Result{}, factDenied("the user has not allowed you to look at the picture %s; ask them to turn on \"let the assistant see this picture\" on the attachment", att.Name)
	case ci.caller.Source != "assistant" || ci.caller.Image == nil:
		return Result{}, factDenied("pictures are given only to the assistant inside the app")
	}
	img, err := st.set.Image(att.ID, files.ImageLimits{})
	if err != nil {
		switch {
		case errors.Is(err, files.ErrBadImage), errors.Is(err, files.ErrImageTooLarge), errors.Is(err, files.ErrNotImage):
			return Result{}, fail("bad_args", ErrBadArgs, "%s: %v", att.Name, err)
		}
		return Result{}, factErr(err)
	}
	if err := ci.caller.Image(img); err != nil {
		return Result{}, factDenied("%v", err)
	}
	sum := fmt.Sprintf(i18n.Tr("已把图片 %s 发给模型"), att.Name)
	ci.notify(sum)
	data := map[string]any{"name": att.Name, "width": img.Width, "height": img.Height, "bytes": len(img.Data), "scaled": img.Scaled,
		"note": "the picture follows in the next message from the user"}
	return Result{Summary: sum, Data: data}, nil
}
