package actions

import (
	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// The limits and defaults of file attachments. They decide how much the assistant may move, so it cannot change them
// (AIWritable false).
func init() {
	for _, s := range []Setting{
		{Key: files.SettingMaxFileMB, Label: i18n.Tr("单个附件大小上限（MB）"), Type: Int, Min: bsNum(1), Max: bsNum(10240), Default: "200",
			Desc: "Largest single file that can be attached to the assistant, in MB. Not changeable by the assistant."},
		{Key: files.SettingMaxTotalMB, Label: i18n.Tr("会话附件总大小上限（MB）"), Type: Int, Min: bsNum(1), Max: bsNum(102400), Default: "1024",
			Desc: "Total size of all attachments of one conversation, in MB. Not changeable by the assistant."},
		{Key: files.SettingMaxDirFiles, Label: i18n.Tr("上传目录的文件数上限"), Type: Int, Min: bsNum(1), Max: bsNum(100000), Default: "5000",
			Desc: "Most files a folder may hold to be attached or uploaded. Not changeable by the assistant."},
		{Key: files.SettingBackup, Label: i18n.Tr("覆盖前在服务器上备份"), Type: Bool, Default: "true",
			Desc: "Before an upload replaces a file on a server, keep the old one as <name>.vpsm-bak-<time>. Not changeable by the assistant."},
		{Key: files.SettingUploadDir, Label: i18n.Tr("默认上传目录"), Type: String, Default: "/tmp/servermaster-upload/",
			Desc: "Folder on a server that uploads go to when no path is given. Not changeable by the assistant."},
	} {
		s.AIWritable = false
		RegisterSetting(s)
	}
}
