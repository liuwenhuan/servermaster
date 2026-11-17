package pkg

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// Packed 是 Pack/Export 的结果。
type Packed struct {
	Zip         []byte
	Hash        string // 整包哈希，与导入后 Candidate.Hash 相同
	ZipSHA256   string
	Files       []FileInfo
	ID, Version string
}

// 固定时间戳，让同样内容打出同样的 zip。
var packTime = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

// Pack 把一个插件目录打成 zip（CLI pack、Export 共用）。
// 只含目录里的插件本体；附带 EXPORT.txt（说明）与 SHA256SUMS（文件哈希清单）。
// 不含任何配置与密钥——配置和密钥本来就不在插件目录里。
func (s *Store) Pack(dir string) (*Packed, error) {
	files, err := readDir(dir)
	if err != nil {
		return nil, err
	}
	files, err = normalize(files)
	if err != nil {
		return nil, err
	}
	files, err = stripMeta(files)
	if err != nil {
		return nil, err
	}
	var m *Manifest
	var fis []FileInfo
	for _, f := range files {
		fi := FileInfo{Path: f.Path, Size: int64(len(f.Data)), SHA256: sum(f.Data)}
		if k, ok := detectExec(f.Path, f.Data, f.Mode); ok {
			fi.Exec = k
		}
		fis = append(fis, fi)
		if f.Path == "plugin.yaml" {
			mm, err := parseManifestLoose(f.Data)
			if err != nil {
				return nil, err
			}
			m = mm
		}
	}
	if m == nil {
		return nil, fmt.Errorf("plugin.yaml missing")
	}
	hash := hashFiles(fis)

	var sums, note strings.Builder
	for _, f := range fis {
		sums.WriteString(f.SHA256 + "  " + f.Path + "\n")
	}
	note.WriteString(fmt.Sprintf(i18n.Tr("ServerMaster 插件导出包\n插件：%s（%s） 版本 %s\n整包哈希（SHA-256）：%s\n\n"), m.Name, m.ID, m.Version, hash))
	note.WriteString(i18n.Tr("本包只含插件本体，不含任何个人配置与密钥。\n导入前请核对 SHA256SUMS 中的文件哈希；若插件含可执行文件或脚本，导入时应用会要求你确认风险。\n"))

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	write := func(name string, data []byte, exec bool) error {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: packTime}
		if exec {
			h.SetMode(0o755)
		} else {
			h.SetMode(0o644)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	for i, f := range files {
		if err := write(f.Path, f.Data, fis[i].Exec != ""); err != nil {
			return nil, err
		}
	}
	if err := write(exportNote, []byte(note.String()), false); err != nil {
		return nil, err
	}
	if err := write(sumsName, []byte(sums.String()), false); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	if buf.Len() > MaxDanger {
		return nil, fmt.Errorf(i18n.Tr("压缩包超过 %d MB"), MaxDanger>>20)
	}
	return &Packed{Zip: buf.Bytes(), Hash: hash, ZipSHA256: sum(buf.Bytes()), Files: fis, ID: m.ID, Version: m.Version}, nil
}

// Export 导出已安装插件（不含配置与密钥）。
func (s *Store) Export(id string) ([]byte, error) {
	if !ValidID(id) {
		return nil, ErrNotInstalled
	}
	p, err := s.Pack(s.Dir(id))
	if err != nil {
		return nil, err
	}
	return p.Zip, nil
}
