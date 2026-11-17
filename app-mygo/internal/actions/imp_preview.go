package actions

// What an import (host list, bill, command, private key) shows in the approval card. It is computed on this machine
// from the file; passwords, passphrases and key content never appear in it (assistant-files-contract.md, "导入类接口").

// PreviewImport is Preview.Import.
type PreviewImport struct {
	Columns []ImpColumn `json:"columns,omitempty"`
	Fields  []string    `json:"fields,omitempty"` // the fields of Rows[].Cells, in that order (alias, host, … / server, provider, amount …)
	Rows    []ImpRow    `json:"rows,omitempty"`   // the first impPreviewRows rows

	Total     int `json:"total"`
	New       int `json:"new,omitempty"`
	Update    int `json:"update,omitempty"`
	Duplicate int `json:"duplicate,omitempty"`
	Invalid   int `json:"invalid,omitempty"`
	Ambiguous int `json:"ambiguous,omitempty"`
	Unmatched int `json:"unmatched,omitempty"`

	Group       string `json:"group,omitempty"`
	OnDuplicate string `json:"on_duplicate,omitempty"`
	OnExisting  string `json:"on_existing,omitempty"`

	PasswordColumn bool `json:"password_column,omitempty"` // the file has passwords: they go to the keychain, never shown
	Passwords      int  `json:"passwords,omitempty"`       // how many rows carry one

	Issues   []string         `json:"issues,omitempty"`
	Template *ImpTemplateInfo `json:"template,omitempty"`
	Key      *ImpKeyInfo      `json:"key,omitempty"`
	Notes    []string         `json:"notes,omitempty"`
}

// ImpColumn is one column of the file and the field it was read as ("" = ignored).
type ImpColumn struct {
	Name  string `json:"name"`
	Field string `json:"field,omitempty"`
}

// ImpRow is one record of the file. Line is the line of a CSV file (the header is line 1) and the number of the item
// in a JSON or YAML file. Cells follow PreviewImport.Fields; a password is "***".
type ImpRow struct {
	Line       int      `json:"line"`
	Cells      []string `json:"cells,omitempty"`
	Status     string   `json:"status"` // new update skip duplicate invalid ambiguous unmatched
	Note       string   `json:"note,omitempty"`
	Match      string   `json:"match,omitempty"`      // billing: the alias of the server it was matched to
	Candidates []string `json:"candidates,omitempty"` // billing, ambiguous: the aliases it could be
}

// ImpTemplateInfo is what template.create shows of a command file.
type ImpTemplateInfo struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Group     string   `json:"group,omitempty"`
	Risk      string   `json:"risk"`           // declared
	Effective string   `json:"effective_risk"` // after the dry run of the scripts
	Root      bool     `json:"root,omitempty"`
	Params    []string `json:"params,omitempty"`
	Scripts   []string `json:"scripts,omitempty"`
	Errors    int      `json:"errors"`
	Warnings  int      `json:"warnings"`
	Existing  string   `json:"existing,omitempty"` // "builtin", "user" or ""
}

// ImpKeyInfo is what server.add shows of a private key file: its kind and fingerprint, never its content.
type ImpKeyInfo struct {
	Type        string `json:"type"` // ssh-ed25519, ssh-rsa …
	Encrypted   bool   `json:"encrypted"`
	Fingerprint string `json:"fingerprint,omitempty"` // SHA256:…; empty for an encrypted key
}

const impPreviewRows = 50
