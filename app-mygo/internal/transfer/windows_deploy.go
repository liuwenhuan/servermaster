package transfer

import (
	"path"
	"strings"
)

// Configuration types for Windows servers. Only what can be checked without guessing is listed: the OpenSSH server
// configuration (sshd -t) and IIS XML configuration (applicationHost.config, web.config: well-formed XML whose root
// is <configuration>). The snippets are PowerShell; $file is the candidate. sshd verified on Windows 11 (windows_real_test.go,
// against a copy in a scratch folder); IIS only as far as the XML check, there is no IIS on the test machine.
//
// Restart is only run when the caller asks (DeployOptions.Restart): restarting sshd can drop the very connection the
// deployment runs over, and IIS picks up applicationHost.config / web.config changes by itself.
type wfiConfigType struct {
	Name, Title, Validate, Restart string
	Paths                          []string // lower case, forward slashes; a trailing / is a prefix
	Files                          []string // base names (lower case) matched anywhere
}

// wfiSshdCheck runs "sshd -t -f <candidate>" with the sshd.exe of the installed service (a separately installed
// OpenSSH in Program Files is often newer than the one in System32, and the two accept different options), falling
// back to PATH and System32. It is started with Start-Process and its output goes to files: run with & inside a
// script that came in over SSH, sshd.exe never returned on Windows 11 (seen with 9.5 and 10.4), and nothing may wait
// for ever, so it is also killed after 60 s.
const wfiSshdCheck = `$s=$null
try{ $pn=(Get-CimInstance Win32_Service -Filter "Name='sshd'" -ErrorAction Stop).PathName; if($pn -match '^\s*"([^"]+)"'){ $s=$Matches[1] } elseif($pn){ $s=($pn -split '\s+')[0] } }catch{}
if(-not $s -or -not (Test-Path -LiteralPath $s)){ $s=(Get-Command sshd.exe -ErrorAction SilentlyContinue).Source }
if(-not $s){ $s=Join-Path $env:WINDIR 'System32\OpenSSH\sshd.exe' }
if(-not (Test-Path -LiteralPath $s)){ throw 'sshd.exe not found' }
$q=Join-Path ([IO.Path]::GetTempPath()) ('vpsm-sshdt-'+[guid]::NewGuid().ToString('N'))
$p=Start-Process -FilePath $s -ArgumentList '-t','-f',('"'+$file+'"') -NoNewWindow -PassThru -RedirectStandardOutput ($q+'.out') -RedirectStandardError ($q+'.err')
$null=$p.Handle
$fin=$p.WaitForExit(60000)
if(-not $fin){ try{ $p.Kill() }catch{} }
$m=((@(Get-Content -LiteralPath ($q+'.err'),($q+'.out') -ErrorAction SilentlyContinue)) -join [string][char]10).Trim()
Remove-Item -Force -LiteralPath ($q+'.out'),($q+'.err') -ErrorAction SilentlyContinue
if(-not $fin){ throw 'sshd -t did not finish within 60 seconds' }
$p.WaitForExit()
if($p.ExitCode -ne 0){ throw ('sshd -t: '+$m) }
$m`

var wfiConfigTypes = []wfiConfigType{
	{Name: "sshd", Title: "OpenSSH server (sshd_config)",
		Validate: wfiSshdCheck,
		Restart:  `Restart-Service sshd -ErrorAction Stop`,
		Paths:    []string{"c:/programdata/ssh/sshd_config"}},
	{Name: "iis", Title: "IIS configuration (XML)",
		Validate: `$x=New-Object Xml.XmlDocument; $x.Load($file); if($x.DocumentElement.LocalName -ne 'configuration'){ throw 'root element is not <configuration>' }`,
		Restart:  `& iisreset.exe /noforce; if($LASTEXITCODE -ne 0){ throw 'iisreset failed' }`,
		Paths:    []string{"c:/windows/system32/inetsrv/config/applicationhost.config"},
		Files:    []string{"web.config"}},
}

func wfiLookupType(name string) (wfiConfigType, bool) {
	for _, t := range wfiConfigTypes {
		if t.Name == name {
			return t, true
		}
	}
	return wfiConfigType{}, false
}

// WindowsConfigTypes lists the configuration type names Deploy accepts for Windows servers.
func WindowsConfigTypes() []ConfigType {
	var out []ConfigType
	for _, t := range wfiConfigTypes {
		out = append(out, ConfigType{Name: t.Name, Title: t.Title, Validate: t.Validate, Reload: t.Restart})
	}
	return out
}

// wfiDetect guesses the Windows configuration type from a remote path ("" when it cannot tell).
func wfiDetect(remotePath string) string {
	if len(remotePath) < 3 || remotePath[1] != ':' {
		return ""
	}
	p := strings.ToLower(path.Clean(strings.ReplaceAll(remotePath, `\`, "/")))
	for _, t := range wfiConfigTypes {
		for _, x := range t.Paths {
			if p == x || strings.HasSuffix(x, "/") && strings.HasPrefix(p, x) {
				return t.Name
			}
		}
		for _, f := range t.Files {
			if path.Base(p) == f {
				return t.Name
			}
		}
	}
	return ""
}
