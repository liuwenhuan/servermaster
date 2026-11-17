package assistant

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/llm"
)

// imlCapModel records what each request carries (the messages with their pictures) and plays a script.
type imlCapModel struct {
	*fakeModel
	reqs [][]llm.Message
}

func (m *imlCapModel) Stream(ctx context.Context, msgs []llm.Message, tools []llm.Tool, onDelta func(llm.Delta)) (llm.Message, error) {
	m.reqs = append(m.reqs, append([]llm.Message(nil), msgs...))
	return m.fakeModel.Stream(ctx, msgs, tools, onDelta)
}

func (m *imlCapModel) pictures(req int) []llm.Image {
	var out []llm.Image
	for _, msg := range m.reqs[req] {
		out = append(out, msg.Images...)
	}
	return out
}

func (m *imlCapModel) lastPictures() []llm.Image { return m.pictures(len(m.reqs) - 1) }

func imlPicture(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 90, 60))
	for y := 0; y < 60; y++ {
		for x := 0; x < 90; x++ {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x * 2), uint8(y * 3), 90, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

type imlRig struct {
	*fileRig
	model *imlCapModel
	sess  *Session
	notes []string
	mu    sync.Mutex
}

func newImlRig(t *testing.T, vision llm.Vision, steps []modelStep) *imlRig {
	t.Helper()
	r := &imlRig{fileRig: newFileRig(t)}
	r.model = &imlCapModel{fakeModel: &fakeModel{t: t, steps: steps}}
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: r.model, Executor: newFakeExec(loadFixture(t), &scenario{}), Actions: fileReg(),
		Files: r.set, Store: r.st, Vision: vision,
		Progress: func(p actions.Progress) {
			r.mu.Lock()
			r.notes = append(r.notes, p.Note)
			r.mu.Unlock()
		}})
	if err != nil {
		t.Fatal(err)
	}
	r.sess = s
	return r
}

func (r *imlRig) attachPicture(name string, raw []byte) files.Attachment {
	r.t.Helper()
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		r.t.Fatal(err)
	}
	p := filepath.Join(r.dir, name)
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		r.t.Fatal(err)
	}
	added, errs := r.set.Add(p)
	if len(errs) > 0 {
		r.t.Fatal(errs[0])
	}
	return added[0]
}

func viewCall(id, file string) modelStep {
	return modelStep{calls: []llm.ToolCall{toolCall(id, "file", `{"op":"view","file":"`+file+`"}`)}}
}

func TestViewNeedsLevelL4(t *testing.T) {
	r := newImlRig(t, llm.VisionYes, nil)
	a := r.attachPicture("shot.png", imlPicture(t))
	r.model.steps = []modelStep{viewCall("1", a.ID), {text: "I cannot see it"}}
	l := drive(t, r.sess, "what does the screenshot say?", true, "")
	if es := toolErrors(l); len(es) != 1 || es[0] != "file:"+CodeNotPermitted {
		t.Fatalf("errors %v", es)
	}
	for i := range r.model.reqs {
		if n := len(r.model.pictures(i)); n != 0 {
			t.Fatalf("request %d carries %d pictures although the user did not allow them", i, n)
		}
	}
	if !strings.Contains(toolContent(r.sess, "1"), "not allowed") {
		t.Errorf("the model must be told why: %q", toolContent(r.sess, "1"))
	}
}

func TestViewSendsPictureThenWithdrawalStopsIt(t *testing.T) {
	r := newImlRig(t, llm.VisionYes, nil)
	a := r.attachPicture("shot.png", imlPicture(t))
	if err := r.set.SetLevel(a.ID, files.L4); err != nil {
		t.Fatal(err)
	}
	r.model.steps = []modelStep{viewCall("1", a.ID), {text: "It shows a 90x60 gradient"}, {text: "second answer"}, {text: "third answer"}}
	l := drive(t, r.sess, "what does the screenshot say?", true, "")
	if es := toolErrors(l); len(es) != 0 {
		t.Fatalf("errors %v", es)
	}
	// the picture is in the request that follows the tool call, as an image part, and not before
	if len(r.model.pictures(0)) != 0 || len(r.model.pictures(1)) != 1 {
		t.Fatalf("pictures per request: %d then %d", len(r.model.pictures(0)), len(r.model.pictures(1)))
	}
	im := r.model.pictures(1)[0]
	if im.Name != "shot.png" || im.MIME != "image/png" || len(im.Data) == 0 {
		t.Fatalf("%+v", im)
	}
	last := r.model.reqs[1][len(r.model.reqs[1])-1]
	if last.Role != "user" || !strings.Contains(last.Content, "shot.png") {
		t.Fatalf("the picture goes in a user message that names it: %+v", last)
	}
	// the tool result stays right after the assistant's tool call (the API requires it)
	if prev := r.model.reqs[1][len(r.model.reqs[1])-2]; prev.Role != "tool" {
		t.Fatalf("the picture must come after the tool result, got %q", prev.Role)
	}
	// the chat gets a line, and the summary of the result says it
	var sum string
	for _, ev := range l.events {
		if ev.Kind == EvToolResult {
			sum = ev.Summary
		}
	}
	if !strings.Contains(sum, "shot.png") {
		t.Errorf("summary %q", sum)
	}
	r.mu.Lock()
	gotNote := len(r.notes) == 1 && strings.Contains(r.notes[0], "shot.png")
	r.mu.Unlock()
	if !gotNote {
		t.Errorf("notes %v", r.notes)
	}

	// the picture stays in the history while it is allowed ...
	drive(t, r.sess, "and the colours?", true, "")
	if n := len(r.model.lastPictures()); n != 1 {
		t.Fatalf("still allowed: %d pictures", n)
	}
	// ... and is gone from the next request once the user takes it back
	if err := r.set.SetLevel(a.ID, files.L1); err != nil {
		t.Fatal(err)
	}
	drive(t, r.sess, "one more thing", true, "")
	if n := len(r.model.lastPictures()); n != 0 {
		t.Fatalf("withdrawn, but %d pictures were sent", n)
	}
	var withdrawnNote bool
	for _, m := range r.model.reqs[len(r.model.reqs)-1] {
		if strings.Contains(m.Content, "took back the permission") {
			withdrawnNote = true
		}
	}
	if !withdrawnNote {
		t.Error("the model should be told the picture is no longer there")
	}

	// view is refused again, and nothing is sent
	r.model.steps = []modelStep{viewCall("2", a.ID), {text: "ok"}}
	l = drive(t, r.sess, "look again", true, "")
	if es := toolErrors(l); len(es) != 1 || es[0] != "file:"+CodeNotPermitted {
		t.Fatalf("errors %v", es)
	}
	if n := len(r.model.lastPictures()); n != 0 {
		t.Fatalf("%d pictures after the refusal", n)
	}
}

func TestViewAuditKeepsNoPixels(t *testing.T) {
	r := newImlRig(t, llm.VisionYes, nil)
	a := r.attachPicture("shot.png", imlPicture(t))
	_ = r.set.SetLevel(a.ID, files.L4)
	r.model.steps = []modelStep{viewCall("1", a.ID), {text: "done"}}
	drive(t, r.sess, "look", true, "")
	rows, err := r.st.ChatMessages(context.Background(), r.sess.ID())
	if err != nil {
		t.Fatal(err)
	}
	pix := r.model.pictures(1)[0].Data
	b64 := base64.StdEncoding.EncodeToString(pix)
	found := false
	for _, row := range rows {
		if strings.Contains(row.Content, "data:image") || strings.Contains(row.Content, b64[:60]) {
			t.Fatalf("pixels in the audit trail: %.80s", row.Content)
		}
		if strings.Contains(row.Content, "shot.png") && strings.Contains(row.Content, a.Short()) {
			found = true
		}
	}
	if !found {
		t.Error("the audit trail should record the name and the hash")
	}
	for _, m := range r.sess.Sent() {
		if strings.Contains(m.Content+m.Tools, b64[:60]) {
			t.Fatal("pixels in the sent view")
		}
	}
}

func TestViewModelWithoutPictures(t *testing.T) {
	r := newImlRig(t, llm.VisionNo, nil)
	a := r.attachPicture("shot.png", imlPicture(t))
	_ = r.set.SetLevel(a.ID, files.L4)
	r.model.steps = []modelStep{viewCall("1", a.ID), {text: "sorry"}}
	l := drive(t, r.sess, "look", true, "")
	if es := toolErrors(l); len(es) != 1 || es[0] != "file:"+CodeNotPermitted {
		t.Fatalf("errors %v", es)
	}
	if n := len(r.model.lastPictures()); n != 0 {
		t.Fatalf("%d pictures went to a model that takes none", n)
	}
	if !strings.Contains(toolContent(r.sess, "1"), "图片") && !strings.Contains(strings.ToLower(toolContent(r.sess, "1")), "picture") && !strings.Contains(strings.ToLower(toolContent(r.sess, "1")), "image") {
		t.Errorf("the refusal should say why: %q", toolContent(r.sess, "1"))
	}
}

func TestViewUnknownModelSendsWithOneNotice(t *testing.T) {
	r := newImlRig(t, llm.VisionUnknown, nil)
	a := r.attachPicture("a.png", imlPicture(t))
	b := r.attachPicture("b.png", imlPicture(t)[:len(imlPicture(t))])
	_ = r.set.SetLevel(a.ID, files.L4)
	_ = r.set.SetLevel(b.ID, files.L4)
	r.model.steps = []modelStep{viewCall("1", a.ID), {text: "ok"}, viewCall("2", b.ID), {text: "ok"}}
	drive(t, r.sess, "look at a", true, "")
	drive(t, r.sess, "look at b", true, "")
	if n := len(r.model.lastPictures()); n != 2 {
		t.Fatalf("%d pictures", n)
	}
	notices := 0
	for _, n := range r.notes {
		if strings.Contains(n, "不确定") || strings.Contains(strings.ToLower(n), "not sure") {
			notices++
		}
	}
	if notices != 1 {
		t.Errorf("want one notice about the unknown model, got %d in %v", notices, r.notes)
	}
}

func TestViewRefusesTextAndKeys(t *testing.T) {
	r := newImlRig(t, llm.VisionYes, nil)
	txt := r.attach("notes.txt", "hello\n")
	key := r.attach(".env", "A=1\n")
	r.model.steps = []modelStep{viewCall("1", txt.ID), viewCall("2", key.ID), {text: "ok"}}
	l := drive(t, r.sess, "view both", true, "")
	es := toolErrors(l)
	if len(es) != 2 || es[0] != "file:"+CodeBadArgs || es[1] != "file:"+CodeNotPermitted {
		t.Fatalf("errors %v", es)
	}
	if n := len(r.model.lastPictures()); n != 0 {
		t.Fatalf("%d pictures", n)
	}
}

func TestViewTooManyAtOnceAndDuplicates(t *testing.T) {
	r := newImlRig(t, llm.VisionYes, nil)
	var calls []llm.ToolCall
	for i := 0; i < 6; i++ {
		a := r.attachPicture(string(rune('a'+i))+".png", imlPicture(t))
		_ = r.set.SetLevel(a.ID, files.L4)
		calls = append(calls, toolCall(string(rune('1'+i)), "file", `{"op":"view","file":"`+a.ID+`"}`))
	}
	calls = append(calls, calls[0]) // the same picture twice in one step
	r.model.steps = []modelStep{{calls: calls}, {text: "ok"}}
	l := drive(t, r.sess, "look at everything", true, "")
	if n := len(r.model.pictures(1)); n != maxPicturesPerStep {
		t.Fatalf("%d pictures in one step, want %d", n, maxPicturesPerStep)
	}
	if es := toolErrors(l); len(es) != 2 {
		t.Fatalf("errors %v (the 5th and 6th are refused, the repeat of the first is accepted silently)", es)
	}
}

func TestViewFromExternalCallerIsRefused(t *testing.T) {
	// MCP and the CLI have no way to receive a picture
	r := newImlRig(t, llm.VisionYes, nil)
	a := r.attachPicture("shot.png", imlPicture(t))
	_ = r.set.SetLevel(a.ID, files.L4)
	reg := fileReg()
	res, err := reg.Call(context.Background(), actions.Caller{Source: "mcp", Files: fileResolver{r.sess}}, "file.view", []byte(`{"file":"`+a.ID+`"}`))
	if err == nil {
		t.Fatalf("an external caller got %+v", res)
	}
	// even when the user approves the external call, no picture can be delivered to it
	approve := func(context.Context, actions.Request) error { return nil }
	_, err = reg.Call(context.Background(), actions.Caller{Source: "mcp", Files: fileResolver{r.sess}, Approve: approve}, "file.view", []byte(`{"file":"`+a.ID+`"}`))
	if err == nil || actions.Code(err) != "not_permitted" {
		t.Errorf("code %q: %v", actions.Code(err), err)
	}
}

// The whole way: a real llm.Client talks to a provider that records the requests. The picture is in the second
// request, as an image_url part of a data URL, and not in the first.
func TestViewEndToEndThroughAnHTTPProvider(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		n := len(bodies)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			io.WriteString(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"file","arguments":"{\"op\":\"view\",\"file\":\"f1\"}"}}]}}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		io.WriteString(w, `data: {"choices":[{"delta":{"content":"a gradient"}}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	r := newFileRig(t)
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(r.dir, "shot.png")
	if err := os.WriteFile(p, imlPicture(t), 0o644); err != nil {
		t.Fatal(err)
	}
	added, errs := r.set.Add(p)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	_ = r.set.SetLevel(added[0].ID, files.L4)
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: &llm.Client{BaseURL: srv.URL, Model: "gpt-4o"},
		Executor: newFakeExec(loadFixture(t), &scenario{}), Actions: fileReg(), Files: r.set, Vision: llm.ModelVision("gpt-4o", "")})
	if err != nil {
		t.Fatal(err)
	}
	drive(t, s, "what is in the picture?", true, "")
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("%d requests", len(bodies))
	}
	if strings.Contains(bodies[0], "image_url") {
		t.Error("the first request must not carry a picture")
	}
	if !strings.Contains(bodies[1], `"type":"image_url"`) || !strings.Contains(bodies[1], "data:image/png;base64,") {
		t.Errorf("the second request has no picture: %.300s", bodies[1])
	}
	if strings.Contains(bodies[1], r.dir) || strings.Contains(bodies[1], "alice-home") {
		t.Error("a local folder reached the provider")
	}
}
