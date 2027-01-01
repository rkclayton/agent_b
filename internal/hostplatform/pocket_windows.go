package hostplatform

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func PocketClipboardAvailable() bool { return true }
func PocketScreenAvailable() bool    { return true }

func pocketClipboardCommand(script, text string) ([]byte, error) {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-STA", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	cmd.Stdin = strings.NewReader(text)
	PrepareCommand(cmd)
	return cmd.Output()
}

func ReadPocketClipboard() (PocketClipboard, error) {
	script := `$ErrorActionPreference='Stop'
Add-Type -AssemblyName System.Windows.Forms
$data=[Windows.Forms.Clipboard]::GetDataObject()
if ($null -eq $data) { '{"kind":"empty"}'; exit }
$formats=@($data.GetFormats($false))
if ($formats -contains 'ExcludeClipboardContentFromMonitorProcessing' -or $formats -contains 'CanIncludeInClipboardHistory' -or $formats -contains 'CanUploadToCloudClipboard') { '{"kind":"private"}'; exit }
if ($formats.Count -eq 0) { '{"kind":"empty"}'; exit }
if (-not $data.GetDataPresent([Windows.Forms.DataFormats]::UnicodeText)) { '{"kind":"not_text"}'; exit }
$text=[string]$data.GetData([Windows.Forms.DataFormats]::UnicodeText)
$utf8=[Text.Encoding]::UTF8
if ($utf8.GetByteCount($text) -gt 1048576) { '{"kind":"too_large"}'; exit }
if ($text.Length -eq 0) { '{"kind":"empty"}'; exit }
@{kind='text';text=[Convert]::ToBase64String($utf8.GetBytes($text))}|ConvertTo-Json -Compress`
	out, err := pocketClipboardCommand(script, "")
	var value PocketClipboard
	if err != nil || json.Unmarshal(out, &value) != nil {
		return PocketClipboard{}, errors.New("clipboard_busy")
	}
	if value.Kind == "text" {
		data, err := base64.StdEncoding.DecodeString(value.Text)
		if err != nil {
			return PocketClipboard{}, errors.New("clipboard_busy")
		}
		value.Text = string(data)
	}
	return value, nil
}

func WritePocketClipboard(text string) error {
	script := `$ErrorActionPreference='Stop'
Add-Type -AssemblyName System.Windows.Forms
$text=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String([Console]::In.ReadToEnd()))
[Windows.Forms.Clipboard]::SetText($text)`
	_, err := pocketClipboardCommand(script, base64.StdEncoding.EncodeToString([]byte(text)))
	if err != nil {
		return errors.New("clipboard_busy")
	}
	return nil
}
func ReadPocketScreen(display int) (PocketScreen, error) {
	// Capture in a non-activating process, with no temporary image file.
	script := `$ErrorActionPreference='Stop'
Add-Type -AssemblyName System.Windows.Forms,System.Drawing
Add-Type -ReferencedAssemblies System.Drawing -TypeDefinition 'using System; using System.Runtime.InteropServices; using System.Text; public static class PocketDesktop {
[DllImport("user32.dll")] public static extern IntPtr SetThreadDpiAwarenessContext(IntPtr value);
[DllImport("user32.dll")] static extern IntPtr MonitorFromPoint(System.Drawing.Point pt,uint flags);
[DllImport("shcore.dll")] static extern int GetScaleFactorForMonitor(IntPtr monitor,out int percent);
public static double Scale(System.Drawing.Point pt){int percent;return GetScaleFactorForMonitor(MonitorFromPoint(pt,2),out percent)==0 ? percent/100.0 : 1.0;}
 [DllImport("user32.dll")] public static extern IntPtr OpenInputDesktop(uint a,bool b,uint c); [DllImport("user32.dll")] public static extern bool CloseDesktop(IntPtr a); [DllImport("user32.dll",CharSet=CharSet.Unicode)] public static extern bool GetUserObjectInformation(IntPtr a,int b,StringBuilder c,int d,out int e); }'
if ([Diagnostics.Process]::GetCurrentProcess().SessionId -eq 0) { 'no_screen'; exit }
$desktop=[PocketDesktop]::OpenInputDesktop(0,$false,1)
if ($desktop -eq [IntPtr]::Zero) { 'screen_locked'; exit }
try {$name=New-Object Text.StringBuilder 256; $needed=0; if (-not [PocketDesktop]::GetUserObjectInformation($desktop,2,$name,512,[ref]$needed) -or $name.ToString() -ne 'Default') { 'screen_locked'; exit }} finally {[PocketDesktop]::CloseDesktop($desktop)|Out-Null}
# The Forms bounds and the capture must use the same physical pixels.
if ([PocketDesktop]::SetThreadDpiAwarenessContext([IntPtr](-4)) -eq [IntPtr]::Zero) { 'no_screen'; exit }
$screens=@([Windows.Forms.Screen]::AllScreens | Sort-Object Primary -Descending)
if ($screens.Count -eq 0) { 'no_screen'; exit }
$list=@(for($i=0;$i -lt $screens.Count;$i++){
 $s=$screens[$i];$b=$s.Bounds
 @{display=$i+1;width=$b.Width;height=$b.Height;scale=[PocketDesktop]::Scale($b.Location);primary=$s.Primary}
})
$index=DISPLAY_INDEX
if ($index -eq 0) { @{screens=$list}|ConvertTo-Json -Depth 4 -Compress;exit }
if ($index -lt 1 -or $index -gt $screens.Count) { 'invalid_body'; exit }
$bounds=$screens[$index-1].Bounds
$original=New-Object Drawing.Bitmap($bounds.Width,$bounds.Height)
try {
 $graphics=[Drawing.Graphics]::FromImage($original)
 try {$graphics.CopyFromScreen($bounds.Location,[Drawing.Point]::Empty,$bounds.Size)} finally {$graphics.Dispose()}
 $stream=New-Object IO.MemoryStream
 try {
  $original.Save($stream,[Drawing.Imaging.ImageFormat]::Png)
  @{width=$bounds.Width;height=$bounds.Height;display=$index;displays=$screens.Count;screens=$list;content=[Convert]::ToBase64String($stream.ToArray())}|ConvertTo-Json -Depth 4 -Compress
 }finally{$stream.Dispose()}
}finally{$original.Dispose()}`
	// DISPLAY_INDEX is an integer supplied by the decoded request.
	script = replacePocketDisplay(script, strconv.Itoa(display))
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	PrepareCommand(cmd)
	out, err := cmd.Output()
	if err != nil {
		return PocketScreen{}, errors.New("no_screen")
	}
	return decodePocketScreen(out, base64.StdEncoding, time.Now())
}
