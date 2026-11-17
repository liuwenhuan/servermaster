package gui

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// igFake is an import service whose plans and results the tests control.
type igFake struct {
	mu       sync.Mutex
	plans    map[fgImport]*igPlan
	planErr  map[fgImport]error
	password string // the backup password it wants
	res      igResult
	commit   error
	planned  []igOpts
	commits  []*igPlan
	pwSeen   []string
}

func newIGFake() *igFake {
	return &igFake{plans: map[fgImport]*igPlan{}, planErr: map[fgImport]error{}}
}

func (f *igFake) Plan(ctx context.Context, kind fgImport, path string, o igOpts) (*igPlan, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.planned = append(f.planned, o)
	if err := f.planErr[kind]; err != nil {
		return nil, err
	}
	if kind == fgImpBackup && f.password != "" && o.Password != f.password {
		if o.Password != "" {
			return nil, errIGPassword
		}
		return &igPlan{Kind: kind, Path: path, Encrypted: true, Risk: risk.High, RestoreSecrets: true}, nil
	}
	p := *f.plans[kind]
	p.Kind, p.Path = kind, path
	items := make([]*igItem, len(p.Items))
	for i, it := range p.Items {
		c := *it
		items[i] = &c
	}
	p.Items = items
	return &p, nil
}

func (f *igFake) Commit(ctx context.Context, p *igPlan, o igOpts, pw string) (igResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commits = append(f.commits, p)
	f.pwSeen = append(f.pwSeen, pw)
	if f.commit != nil {
		err := f.commit
		f.commit = nil
		return igResult{}, err
	}
	return f.res, nil
}

func igPlans() *igFake {
	f := newIGFake()
	f.plans[fgImpSSH] = &igPlan{Risk: risk.Medium, Items: []*igItem{
		{ID: "web", Label: "web", Sub: "root@10.0.0.1", On: true},
		{ID: "db", Label: "db", Sub: "ops@10.0.0.2", On: true},
		{ID: "old", Label: "old", Sub: "x@10.0.0.3", Disabled: true, Note: "已存在，会跳过"},
	}}
	f.plans[fgImpHosts] = &igPlan{Risk: risk.Medium, Total: 3, Dupes: 1, Dup: "skip",
		Cols: []string{"name", "ip", "port", "login", "password"},
		Rows: [][]string{{"hk-1", "1.1.1.1", "22", "root", "hunter2"}, {"us-1", "2.2.2.2", "2222", "root", "hunter3"}},
		Map:  map[string]string{"alias": "name", "host": "ip", "port": "port", "username": "login"}}
	f.plans[fgImpBackup] = &igPlan{Risk: risk.High, RestoreSecrets: true, Facts: []string{"服务器 4", "分组 2"}}
	f.plans[fgImpCmd] = &igPlan{Risk: risk.Medium, CmdName: "disk-usage", Warnings: 1,
		Findings: []igFinding{{Level: "warning", Where: "scripts", Message: "没有声明 effects"}}}
	f.plans[fgImpBill] = &igPlan{Risk: risk.Medium, Items: []*igItem{
		{ID: "b1", Label: "VPS 月付", Sub: "hk-cn2-gia", Value: "$5.00 · 2026-12-01", On: true, Choices: []string{"hk-cn2-gia"}, Pick: "hk-cn2-gia"},
		{ID: "b2", Label: "VPS 年付", Value: "$60.00", On: true, Choices: []string{"tokyo-web-01", "fra-db-01"}},
	}}
	f.res = igResult{Added: 2, Skipped: 1, Message: "导入 2 台，跳过 1 台"}
	return f
}

func igDrop(t *testing.T, a *App, tt *ui.Tester, path string) {
	t.Helper()
	if !tt.DropFiles(500, 714, path) {
		t.Fatal("the window did not take the file on its blank edge")
	}
	settle(tt)
}

func igApp(t *testing.T, w, h int) (*App, *igFake, *ui.Tester, string) {
	t.Helper()
	a := fixture(t)
	a.files = newFGCore(nil)
	f := igPlans()
	a.igs = f
	tt := ui.NewTester(a.View, w, h)
	settle(tt)
	return a, f, tt, t.TempDir()
}

func TestImportFiveKindsThroughTheWindow(t *testing.T) {
	a, fk, tt, dir := igApp(t, 1100, 720)
	cases := []struct {
		name, content, ask, yes, want string
		kind                          fgImport
	}{
		{"ssh_config", "Host web\n  HostName 10.0.0.1\n", "这是 SSH 配置，导入其中的主机吗？", "导入主机", "导入 2 台，跳过 1 台", fgImpSSH},
		{"hosts.csv", "name,ip,port,login,password\nhk-1,1.1.1.1,22,root,hunter2\n", "这是主机清单，导入其中的主机吗？", "导入主机", "导入 2 台，跳过 1 台", fgImpHosts},
		{"backup.vpsm", "{\"version\":1}", "这是备份文件，导入吗？", "确认导入", "导入 2 台，跳过 1 台", fgImpBackup},
		{"disk.yaml", "spec: 2\nid: disk-usage\n", "这是自定义命令，添加吗？", "保存命令", "导入 2 台，跳过 1 台", fgImpCmd},
		{"bill.csv", "date,item,amount\n2026-12-01,VPS,5\n", "这是账单，导入费用吗？", "导入勾选的账单项", "导入 2 台，跳过 1 台", fgImpBill},
	}
	for _, c := range cases {
		p := fgTmp(t, dir, c.name, c.content)
		igDrop(t, a, tt, p)
		if !tt.HasText(c.ask) {
			t.Fatalf("%s: no question: %q", c.name, tt.Texts())
		}
		if err := tt.Click(tr(map[fgImport]string{fgImpSSH: "导入主机", fgImpHosts: "导入主机", fgImpBackup: "导入备份", fgImpCmd: "添加命令", fgImpBill: "导入账单"}[c.kind])); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		pumpUntil(t, a, tt, c.name+" plan", func() bool { return a.ig != nil && a.ig.plan != nil && !a.ig.busy })
		settle(tt)
		shot(t, tt, "imp-plan-"+strings.ReplaceAll(c.name, ".", "-"))
		switch c.kind {
		case fgImpBill:
			// the ambiguous entry must be chosen, it is not guessed
			if err := tt.Click(c.yes); err != nil {
				t.Fatal(err)
			}
			pumpUntil(t, a, tt, "no pick", func() bool { return a.ig.err != "" })
			if !strings.Contains(a.ig.err, "$60.00") {
				t.Errorf("error %q", a.ig.err)
			}
			a.ig.plan.Items[1].On = false // the user leaves it out
		case fgImpBackup:
			before := len(fk.commits)
			_ = tt.Click(c.yes)
			settle(tt)
			if len(fk.commits) != before {
				t.Error("a high-risk import needs the acknowledgement first")
			}
			a.ig.ack = true
		case fgImpHosts:
			for _, s := range []string{"hunter2", "hunter3", "password"} {
				if tt.HasText(s) {
					t.Errorf("the password column shows (%q)", s)
				}
			}
			if !tt.HasText("hk-1") || !tt.HasText("密码列不会显示，也不会导入：请在导入后用密钥或另行设置") {
				t.Errorf("host rows: %q", tt.Texts())
			}
		}
		settle(tt)
		if err := tt.Click(c.yes); err != nil {
			t.Fatalf("%s commit: %v", c.name, err)
		}
		pumpUntil(t, a, tt, c.name+" result", func() bool { return a.ig != nil && a.ig.res != nil })
		settle(tt)
		if !tt.HasText(c.want) || !tt.HasText("新增 2，更新 0，跳过 1，失败 0") {
			t.Errorf("%s result: %q", c.name, tt.Texts())
		}
		shot(t, tt, "imp-result-"+c.name[:3])
		if err := tt.Click("完成"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		if a.ig != nil {
			t.Errorf("%s: window stays", c.name)
		}
	}
	if len(fk.commits) != 5 {
		t.Errorf("commits %d", len(fk.commits))
	}
	// the unticked bill entry and the existing ssh host were not part of the commit
	ssh := fk.commits[0]
	for _, it := range ssh.Items {
		if it.ID == "old" && it.On {
			t.Error("an existing host must not be ticked")
		}
	}
}

func TestImportHostMappingReplans(t *testing.T) {
	a, fk, tt, dir := igApp(t, 1100, 720)
	igDrop(t, a, tt, fgTmp(t, dir, "hosts.csv", "a,b\n1,2\n"))
	_ = tt.Click("导入主机")
	pumpUntil(t, a, tt, "plan", func() bool { return a.ig != nil && a.ig.plan != nil && !a.ig.busy })
	settle(tt)
	n := len(fk.planned)
	a.ig.mapSel["host"] = "login" // as if picked in the list
	a.ig.group = "生产"
	settle(tt)
	pumpUntil(t, a, tt, "replan", func() bool { return len(fk.planned) > n && !a.ig.busy })
	o := fk.planned[len(fk.planned)-1]
	if o.Map["host"] != "login" || o.Group != "生产" {
		t.Errorf("opts %+v", o)
	}
	if a.ig.plan.Secrets != 1 {
		t.Errorf("secret columns %d", a.ig.plan.Secrets)
	}
}

func TestImportBackupPassword(t *testing.T) {
	a, fk, tt, dir := igApp(t, 1100, 720)
	fk.password = "correct horse"
	igDrop(t, a, tt, fgTmp(t, dir, "all.vpsm", "x"))
	_ = tt.Click("导入备份")
	pumpUntil(t, a, tt, "ask", func() bool { return a.ig != nil && a.ig.plan != nil && a.ig.plan.Encrypted })
	settle(tt)
	if !tt.HasText("这个备份已加密。输入导出时设的密码（不会显示，也不会记录）。") {
		t.Fatalf("no password question: %q", tt.Texts())
	}
	a.ig.pw = "nope"
	_ = tt.Click("解锁")
	pumpUntil(t, a, tt, "wrong", func() bool { return a.ig.pwErr })
	settle(tt)
	if !tt.HasText("密码不对，或文件已损坏") {
		t.Errorf("no wrong password note: %q", tt.Texts())
	}
	for _, s := range tt.Texts() {
		if strings.Contains(s, "nope") || strings.Contains(s, "correct horse") {
			t.Errorf("the password is on screen: %q", s)
		}
	}
	a.ig.pw = "correct horse"
	_ = tt.Click("解锁")
	pumpUntil(t, a, tt, "plan", func() bool { return a.ig.plan != nil && !a.ig.plan.Encrypted })
	settle(tt)
	if !tt.HasText("服务器 4") || !tt.HasText("高风险") {
		t.Errorf("backup plan: %q", tt.Texts())
	}
	a.ig.ack = true
	settle(tt)
	_ = tt.Click("确认导入")
	pumpUntil(t, a, tt, "done", func() bool { return a.ig.res != nil })
	if fk.pwSeen[0] != "correct horse" {
		t.Errorf("the commit did not carry the password")
	}
	if a.ig.pw != "" {
		t.Error("the password stays in memory after the import")
	}
}

func TestImportCommandWithErrorsCannotBeSaved(t *testing.T) {
	a, fk, tt, dir := igApp(t, 1100, 720)
	fk.plans[fgImpCmd] = &igPlan{Risk: risk.Medium, CmdName: "x", Errors: 1, Findings: []igFinding{{Level: "error", Where: "scripts", Message: "语法错误"}}}
	igDrop(t, a, tt, fgTmp(t, dir, "bad.yaml", "spec: 2\n"))
	_ = tt.Click("添加命令")
	pumpUntil(t, a, tt, "plan", func() bool { return a.ig != nil && a.ig.plan != nil })
	settle(tt)
	if !tt.HasText("有错误，不能保存。请改好文件后重新拖入。") || !tt.HasText("语法错误") {
		t.Fatalf("lint not shown: %q", tt.Texts())
	}
	_ = tt.Click("保存命令")
	settle(tt)
	if len(fk.commits) != 0 {
		t.Error("a command with errors was saved")
	}
}

func TestImportFailureCanBeRetried(t *testing.T) {
	a, fk, tt, dir := igApp(t, 1100, 720)
	fk.commit = errors.New("数据库忙")
	igDrop(t, a, tt, fgTmp(t, dir, "ssh_config", "Host a\n  HostName 1.2.3.4\n"))
	_ = tt.Click("导入主机")
	pumpUntil(t, a, tt, "plan", func() bool { return a.ig != nil && a.ig.plan != nil })
	settle(tt)
	_ = tt.Click("导入主机")
	pumpUntil(t, a, tt, "err", func() bool { return a.ig.err != "" })
	settle(tt)
	if !tt.HasText("数据库忙") || !tt.HasText("重试") {
		t.Fatalf("no retry: %q", tt.Texts())
	}
	_ = tt.Click("重试")
	pumpUntil(t, a, tt, "ok", func() bool { return a.ig.res != nil })
	// partial failures are listed and can be retried too
	fk.res = igResult{Added: 1, Failed: 1, Reasons: []string{"hk-2：端口不对"}}
	a.ig.res = nil
	a.igCommitNow(a.ig)
	pumpUntil(t, a, tt, "partial", func() bool { return a.ig.res != nil })
	settle(tt)
	if !tt.HasText("· hk-2：端口不对") || !tt.HasText("重试") {
		t.Errorf("failure reasons: %q", tt.Texts())
	}
}

func TestImportBadFiles(t *testing.T) {
	a, fk, tt, dir := igApp(t, 1100, 720)
	// empty
	igDrop(t, a, tt, fgTmp(t, dir, "empty.csv", ""))
	// an empty .csv is not a host list; use a name that is
	igDrop(t, a, tt, fgTmp(t, dir, "hosts.csv", ""))
	if !tt.HasText("文件是空的") || tt.HasText("导入主机") && a.fgd.probe[0].Import != fgImpNone && igPrecheck(a.fgd.probe[0]) == "" {
		t.Errorf("empty file: %q", tt.Texts())
	}
	_ = tt.Click("取消")
	settle(tt)
	// too large (a sparse file)
	big := dir + "/bill-big.csv"
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Truncate(9 << 20)
	f.Close()
	igDrop(t, a, tt, big)
	if !tt.HasText("文件太大（超过 8.0 MB）") && !strings.Contains(strings.Join(tt.Texts(), "|"), "文件太大") {
		t.Errorf("large file: %q", tt.Texts())
	}
	_ = tt.Click("取消")
	settle(tt)
	// not a format the service understands
	fk.planErr[fgImpHosts] = errors.New("第 1 行：不是 CSV")
	igDrop(t, a, tt, fgTmp(t, dir, "servers.csv", "\x00\x01"))
	_ = tt.Click("导入主机")
	pumpUntil(t, a, tt, "bad", func() bool { return a.ig != nil && a.ig.err != "" })
	settle(tt)
	if !tt.HasText("不能导入这个文件：第 1 行：不是 CSV") {
		t.Errorf("bad format: %q", tt.Texts())
	}
	_ = tt.Click("取消")
	settle(tt)
	if a.ig != nil {
		t.Error("window stays")
	}
	// a private key: a hint, nothing offered to the assistant
	igDrop(t, a, tt, fgTmp(t, dir, "id_ed25519", "-----BEGIN OPENSSH PRIVATE KEY-----\nxx\n"))
	if !tt.HasText("私钥：在添加服务器的表单里选择，或让助手添加") || tt.HasText("在助手里打开") {
		t.Errorf("private key: %q", tt.Texts())
	}
}

func TestImportRecommendedActionOnAChip(t *testing.T) {
	a, _, fk, tt := fgSetup(t, 1100, 720, say("好的"))
	ig := igPlans()
	a.igs = ig
	_ = fk
	dir := t.TempDir()
	p := fgTmp(t, dir, "ssh_config", "Host a\n  HostName 1.2.3.4\n  User root\n")
	if !tt.DropFiles(900, 300, p) {
		t.Fatal("assistant took no file")
	}
	pumpUntil(t, a, tt, "chip", func() bool { return len(a.ai.fx.atts) == 1 })
	settle(tt)
	if err := tt.Click("ssh_config 的操作"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("导入主机"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "window", func() bool { return a.ig != nil && a.ig.plan != nil })
	settle(tt)
	if !tt.HasText("导入 SSH 配置里的主机") || len(a.ai.msgs) > 1 {
		t.Errorf("the button must open the import window, not talk to the model: %q", tt.Texts())
	}
	for _, msgs := range a.ai.msgs {
		if msgs.kind == aiUser {
			t.Errorf("a message went to the model: %+v", msgs)
		}
	}
}

func TestImportNarrowDarkEnglish(t *testing.T) {
	defer i18n.Set(i18n.ZH)
	a, _, tt, dir := igApp(t, 480, 760)
	a.setLang("en")
	settle(tt)
	a.themeMode = ThemeDark
	a.themeAnimAt = time.Time{}
	settle(tt)
	if !tt.DropFiles(240, 754, fgTmp(t, dir, "hosts.csv", "a\n")) {
		t.Fatal("the narrow window took no file")
	}
	settle(tt)
	if !tt.HasText("This is a host list. Import the hosts in it?") {
		t.Fatalf("english question: %q", tt.Texts())
	}
	_ = tt.Click("Import hosts")
	pumpUntil(t, a, tt, "plan", func() bool { return a.ig != nil && a.ig.plan != nil && !a.ig.busy })
	settle(tt)
	shot(t, tt, "imp-hosts-narrow-en-dark")
	data := map[string]bool{"CPU 偏高": true, "离线": true, "生产": true, "备份": true, "东京": true, "法兰克福": true, "香港": true, "洛杉矶": true, "新加坡": true}
	for _, s := range tt.Texts() {
		if hanzi.MatchString(s) && !hanziOnlyData(s, data) {
			t.Errorf("Chinese in the English interface: %q", s)
		}
	}
}

// The real service: plans come from the actions' own previews and nothing secret reaches the plan.
func TestImportRealActions(t *testing.T) {
	a := fixture(t)
	dir := t.TempDir()
	svc := igActions{a}
	ctx := context.Background()

	csv := fgTmp(t, dir, "hosts.csv", "name,ip,port,user,password\nimp-a,203.0.113.5,22,root,hunter2\nimp-b,203.0.113.6,2222,ops,hunter3\n")
	p, err := svc.Plan(ctx, fgImpHosts, csv, igOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Total != 2 || len(p.Rows) != 2 || !p.PwCol || p.Passwords != 2 {
		t.Errorf("hosts plan %+v", p)
	}
	for _, r := range p.Rows {
		for _, c := range r {
			if strings.Contains(c, "hunter") {
				t.Errorf("a password in the plan: %v", r)
			}
		}
	}
	for _, c := range p.Cols {
		if igSecretCol(c) {
			t.Errorf("secret column %q listed", c)
		}
	}
	res, err := svc.Commit(ctx, p, igOpts{NoPw: true}, "")
	if err != nil || res.Added != 2 {
		t.Fatalf("commit %+v %v", res, err)
	}
	if all, _ := a.Core.Store.Servers(ctx); len(all) != 7 {
		t.Errorf("%d servers after the import", len(all))
	}
	// again: the same hosts are duplicates now
	p2, err := svc.Plan(ctx, fgImpHosts, csv, igOpts{})
	if p2 != nil || err == nil || !strings.Contains(err.Error(), "2 行重复") {
		t.Errorf("second plan %+v %v", p2, err)
	}

	ssh := fgTmp(t, dir, "ssh_config", "Host web1\n  HostName 198.51.100.7\n  User root\nHost imp-a\n  HostName 1.1.1.1\n")
	sp, err := svc.Plan(ctx, fgImpSSH, ssh, igOpts{})
	if err != nil || len(sp.Items) != 2 {
		t.Fatalf("ssh plan %+v %v", sp, err)
	}
	if !sp.Items[1].Disabled {
		t.Error("an existing host must not be selectable")
	}

	if _, err := svc.Plan(ctx, fgImpBackup, fgTmp(t, dir, "x.vpsm", "not a backup"), igOpts{}); err == nil {
		t.Error("a bad backup must fail to plan")
	}
	bad := fgTmp(t, dir, "bad.yaml", "spec: 2\nid: \n")
	if cp, err := svc.Plan(ctx, fgImpCmd, bad, igOpts{}); err == nil && cp.Errors == 0 {
		t.Errorf("a broken command planned clean: %+v", cp)
	}
}
