package actions

import (
	"bytes"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/portable"
)

// ImpKind says which import a file is for (assistant-files-contract.md, "导入类接口").
type ImpKind string

const (
	ImpHosts     ImpKind = "hosts"
	ImpSSHConfig ImpKind = "sshconfig"
	ImpBackup    ImpKind = "backup"
	ImpTemplate  ImpKind = "template"
	ImpBilling   ImpKind = "billing"
	ImpKey       ImpKind = "key"
	ImpOther     ImpKind = ""
)

// ImpPlan is how the interface imports a file of one kind: the action to call and the question to ask the user.
type ImpPlan struct {
	Kind          ImpKind
	Action        string
	Param         string // the file parameter of Action
	Title         string // the question, in the interface language
	Confirm       string // the label of the confirm button
	NeedsPassword bool   // set by the caller from ImpEncrypted: a backup that is encrypted needs the password parameter
	Needs         []string
}

// ImpPlanFor returns the plan of a kind (a zero plan with Action "" for ImpOther).
func ImpPlanFor(kind ImpKind) ImpPlan {
	switch kind {
	case ImpHosts:
		return ImpPlan{Kind: kind, Action: "server.import_list", Param: "file", Title: i18n.Tr("这是主机清单，导入其中的服务器吗？"), Confirm: i18n.Tr("导入服务器"), Needs: []string{"group"}}
	case ImpSSHConfig:
		return ImpPlan{Kind: kind, Action: "server.import_ssh_config", Param: "path", Title: i18n.Tr("这是 SSH 配置，导入其中的主机吗？"), Confirm: i18n.Tr("导入主机")}
	case ImpBackup:
		return ImpPlan{Kind: kind, Action: "data.import", Param: "path", Title: i18n.Tr("这是备份文件，导入吗？"), Confirm: i18n.Tr("导入备份")}
	case ImpTemplate:
		return ImpPlan{Kind: kind, Action: "template.create", Param: "manifest_file", Title: i18n.Tr("这是自定义命令，添加吗？"), Confirm: i18n.Tr("添加命令")}
	case ImpBilling:
		return ImpPlan{Kind: kind, Action: "billing.import", Param: "file", Title: i18n.Tr("这是账单，导入费用吗？"), Confirm: i18n.Tr("导入费用")}
	case ImpKey:
		return ImpPlan{Kind: kind, Action: "server.add", Param: "key_file", Title: i18n.Tr("这是私钥，用它添加一台服务器吗？私钥只存入系统钥匙串。"), Confirm: i18n.Tr("添加服务器"), Needs: []string{"alias", "host"}}
	}
	return ImpPlan{}
}

// ImpEncrypted says whether a backup file is encrypted (it then needs the export password).
func ImpEncrypted(att files.Attachment) bool {
	head := impHead(att.Path, 64)
	return portable.IsSealed(head)
}

func impHead(path string, n int) []byte {
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, int64(n)))
	return b
}

// ImpDetect reads the start of an attachment (structure only) and says which import it is for.
func ImpDetect(att files.Attachment) ImpKind {
	if att.Kind == files.KindDir || att.Generated || att.Path == "" {
		return ImpOther
	}
	head := impHead(att.Path, 256<<10)
	return ImpDetectBytes(att.Name, head)
}

var (
	impKeyRx      = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
	impBackupRx   = regexp.MustCompile(`"servers"\s*:`)
	impBackupVer  = regexp.MustCompile(`"version"\s*:\s*\d`)
	impTemplateID = regexp.MustCompile(`(?m)^["']?id["']?\s*:`)
	impTemplateSc = regexp.MustCompile(`(?m)^["']?scripts?["']?\s*:`)
)

// ImpDetectBytes is ImpDetect for a name and the first bytes of a file (the more of it the better, up to 256 KB).
func ImpDetectBytes(name string, head []byte) ImpKind {
	if len(head) > 256<<10 {
		head = head[:256<<10]
	}
	switch {
	case portable.IsSealed(head):
		return ImpBackup
	case impKeyRx.Match(head):
		return ImpKey
	case bytes.HasPrefix(head, []byte("%PDF-")):
		return ImpBilling
	}
	switch files.DetectKind(name, head) {
	case files.KindKey:
		return ImpKey
	case files.KindSSHConfig:
		return ImpSSHConfig
	case files.KindBackup:
		return ImpBackup
	case files.KindTemplate:
		return ImpTemplate
	case files.KindPDF:
		return ImpBilling
	case files.KindCSV, files.KindJSON, files.KindYAML, files.KindText:
	default:
		return ImpOther
	}
	ext := strings.ToLower(name[strings.LastIndex(name, ".")+1:])
	text, err := impDecode(head)
	if err != nil {
		return ImpOther
	}
	if ext == "json" && impBackupVer.MatchString(text) && impBackupRx.MatchString(text) && strings.Contains(text, `"groups"`) {
		return ImpBackup // what data.export writes
	}
	if (ext == "yaml" || ext == "yml") && impTemplateID.MatchString(text) && impTemplateSc.MatchString(text) {
		return ImpTemplate
	}
	t, err := parseImpTable(name, []byte(text))
	if err != nil || len(t.Header) == 0 {
		if err != nil && (ext == "json" || ext == "yaml" || ext == "yml") {
			return impDetectTruncated(text)
		}
		return ImpOther
	}
	return impKindOfHeader(t.Header)
}

// impDetectTruncated is for a JSON or YAML file longer than what was read: look for the usual field names.
func impDetectTruncated(text string) ImpKind {
	low := strings.ToLower(text)
	switch {
	case strings.Contains(low, `"amount"`) || strings.Contains(low, `"price"`) || strings.Contains(low, "\namount:") || strings.Contains(low, "\nprice:"):
		return ImpBilling
	case strings.Contains(low, `"host"`) || strings.Contains(low, `"ip"`) || strings.Contains(low, "\nhost:") || strings.Contains(low, "\nip:") || strings.Contains(low, "- host:"):
		return ImpHosts
	}
	return ImpOther
}

// impKindOfHeader decides between a host list and a bill from the columns.
func impKindOfHeader(header []string) ImpKind {
	bill := impMap(header, billSyn, nil, false)
	has := func(fs []string, want ...string) bool {
		for _, f := range fs {
			for _, w := range want {
				if f == w {
					return true
				}
			}
		}
		return false
	}
	if has(bill, "amount") && has(bill, "due", "cycle", "currency") {
		return ImpBilling
	}
	host := impMap(header, hostSyn, nil, true)
	if has(host, "host") {
		return ImpHosts
	}
	return ImpOther
}
