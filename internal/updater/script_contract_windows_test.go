//go:build windows

package updater

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// Item 3cz: nothing that ships can make a certificate, trust one or sign a file.
func TestNothingShippedMakesTrustsOrSignsWithACertificate3cz(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	forbidden := regexp.MustCompile(`New-SelfSignedCertificate|Import-(Pfx)?Certificate|Set-AuthenticodeSignature|X509Store\]|certutil[^\n]*-addstore|CertAddCertificateContextToStore|CertAddEncodedCertificateToStore|PFXImportCertStore|manage-signing|SigningThumbprint`)
	if !forbidden.MatchString("$store = [Security.Cryptography.X509Certificates.X509Store]::new($StoreName)") {
		t.Fatal("control: the pattern misses the old installer's trust-store code")
	}
	read := 0
	for _, tree := range []string{"cmd", "internal", "scripts", "web"} {
		err := filepath.WalkDir(filepath.Join(root, tree), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || strings.Contains(path, "_test.go") || strings.HasSuffix(path, ".test.mjs") {
				return err
			}
			switch filepath.Ext(path) {
			case ".go", ".ps1", ".js", ".html", ".cmd", ".vbs":
			default:
				return nil
			}
			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			read++
			if hit := forbidden.Find(body); hit != nil {
				t.Errorf("%s: %s", path, hit)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if read < 300 {
		t.Fatalf("only %d files were read", read)
	}
}

// Item 2eu: the installer signs nothing and builds nothing; it verifies what the release step built.
func TestTheInstallerOnlyVerifiesTheCandidate2eu(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	installer, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "scripts", "install-Agent_b.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(installer), "Assert-CandidateIdentity -SourceRoot $sourceRoot -Binary $sourceBinary -Version $displayVersion") {
		t.Error("installer does not verify the candidate's identity")
	}
	for _, forbidden := range []string{"go build", "Find-Go", "GetRSAPrivateKey", "Assert-SigningKeyNonInteractive"} {
		if strings.Contains(string(installer), forbidden) {
			t.Errorf("installer contains %q", forbidden)
		}
	}
}

func TestEverySigningPathChecksUIPolicyBeforePrivateKeyUse(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	for _, relative := range []string{
		"tools/sign-release.ps1",
		"tools/sign-test-candidate.ps1",
		"tools/new-test-signing-certificate.ps1",
	} {
		body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(relative)))
		if err != nil {
			t.Fatal(err)
		}
		text := string(body)
		if !strings.Contains(text, "signing-key-policy.ps1") || !strings.Contains(text, "Assert-SigningKeyNonInteractive") {
			t.Errorf("%s does not guard private-key use with the silent UI-policy check", relative)
		}
	}
	helper, err := os.ReadFile(filepath.Join(root, "tools", "signing-key-policy.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{
		"NCRYPT_SILENT_FLAG",
		"NTE_SILENT_CONTEXT",
		"SIGNING KEY REFUSED: certificate $Thumbprint in $Store may require interactive private-key UI; no private key was opened.",
	} {
		if !strings.Contains(string(helper), required) {
			t.Errorf("signing-key-policy.ps1 is missing %q", required)
		}
	}
}

// Item 2gc: a bare name is whatever PATH says it is. Windows' own utilities are resolved by
// absolute path.
func TestTheShippedScriptsResolveWindowsUtilitiesByPath(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	scripts, err := filepath.Glob(filepath.Join(root, "scripts", "*.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	// Every bare-name invocation of a utility that ships with Windows. A
	// developer toolchain (git, node, go) stays PATH-resolved on purpose.
	bare := []string{"& whoami", "& icacls.exe", "& icacls ", "& powershell.exe", "& cmd.exe", "& netsh", "& schtasks", "& takeown", "& robocopy.exe", "& certutil", "& reg.exe", "& sc.exe"}
	for _, path := range scripts {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(path)
		for _, line := range strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "#") {
				continue
			}
			for _, form := range bare {
				if strings.Contains(trimmed, form) {
					t.Errorf("%s resolves a Windows utility by bare name: %s", name, trimmed)
				}
			}
		}
	}
	helper, err := os.ReadFile(filepath.Join(root, "scripts", "windows-tools.ps1"))
	if err != nil {
		t.Fatalf("the shared resolver is missing: %v", err)
	}
	for _, want := range []string{"function Get-WindowsTool", "function Get-WindowsPowerShell", "Sysnative"} {
		if !strings.Contains(string(helper), want) {
			t.Errorf("windows-tools.ps1 has no %s", want)
		}
	}
}
