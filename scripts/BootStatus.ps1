#Requires -RunAsAdministrator
[CmdletBinding()]
param([ValidateSet("Install","Remove","Status")] [string]$Action="Status")
$ErrorActionPreference="Stop"
$dest='C:\Program Files\LocalLink Boot'
$exe=Join-Path $dest 'LocalLinkBoot.exe'
$svc='LocalLinkBoot'
$rule='LocalLinkBoot-Private-43136'
function Assert-PlainPath([string]$Path) {
 if ($Path -notmatch '^C:\\' -or $Path.Substring(2).Contains(':')) { throw 'C: only' }
 $item='C:\'
 foreach ($part in $Path.Substring(3).Split('\')) {
  if ($part -eq '..') {throw 'Invalid path'}
  $item=Join-Path $item $part
  if ((Test-Path -LiteralPath $item) -and ((Get-Item -LiteralPath $item -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) {throw 'Redirected path'}
 }
}
Assert-PlainPath $dest
if ($Action -eq 'Status') { Get-Service -Name $svc; return }
if ($Action -eq 'Remove') {
 $installed=Get-CimInstance Win32_Service -Filter "Name='LocalLinkBoot'"
 if (!$installed -or $installed.PathName.Trim('"') -ne $exe) {throw 'Unexpected service image'}
 Stop-Service -Name $svc
 & C:\Windows\System32\sc.exe delete $svc
 if ($LASTEXITCODE) {throw 'Service removal failed'}
 Get-NetFirewallRule -Name $rule -ErrorAction SilentlyContinue | Remove-NetFirewallRule
 Assert-PlainPath "$dest\Grants"
 Remove-Item -LiteralPath "$dest\Grants\active.keys" -Force -ErrorAction SilentlyContinue
 Remove-Item -LiteralPath $exe -Force
 [IO.Directory]::Delete("$dest\Grants")
 [IO.Directory]::Delete($dest)
 return
}
$source="$PSScriptRoot\helpers\LocalLinkBoot.exe"
Assert-PlainPath $source
if ((Get-FileHash -LiteralPath $source -Algorithm SHA256).Hash -ne '__BOOT_SHA256__') {throw 'Package hash mismatch'}
if ((Test-Path $dest) -or (Get-Service $svc -ErrorAction SilentlyContinue) -or (Get-NetFirewallRule -Name $rule -ErrorAction SilentlyContinue)) {throw 'Existing install, verify first'}
$sid=[Security.Principal.WindowsIdentity]::GetCurrent().User.Value
New-Item $dest -ItemType Directory | Out-Null
$created=$false
$firewall=$false
try {
 Copy-Item -LiteralPath $source -Destination $exe
 if ((Get-FileHash -LiteralPath $exe -Algorithm SHA256).Hash -ne '__BOOT_SHA256__') {throw 'Installed hash mismatch'}
 New-Item "$dest\Grants" -ItemType Directory | Out-Null
 & C:\Windows\System32\icacls.exe "$dest\Grants" /inheritance:r /grant:r '*S-1-5-18:(OI)(CI)F' '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-19:(OI)(CI)RX' "*${sid}:(OI)(CI)M"
 if ($LASTEXITCODE) {throw 'Could not restrict the grants folder'}
 $result=Invoke-CimMethod -ClassName Win32_Service -MethodName Create -Arguments @{
   Name=$svc
   DisplayName='LocalLink Boot'
   PathName=('"'+$exe+'"')
   ServiceType=[uint32]16
   ErrorControl=[uint32]1
   StartMode='Automatic'
   DesktopInteract=$false
   StartName='NT AUTHORITY\LocalService'
 }
 if ($result.ReturnValue -ne 0) {throw "Service registration failed ($($result.ReturnValue))"}
 $created=$true
 $installed=Get-CimInstance Win32_Service -Filter "Name='LocalLinkBoot'"
 if (!$installed -or $installed.PathName -ne ('"'+$exe+'"') -or $installed.StartName -ne 'NT AUTHORITY\LocalService') {throw 'Unexpected service configuration'}
 New-NetFirewallRule -Name $rule -DisplayName 'LocalLink Boot status' -Program $exe -Service $svc -Protocol UDP -LocalPort 43136 -RemoteAddress LocalSubnet -Direction Inbound -Profile Private -Action Allow | Out-Null
 $firewall=$true
 Start-Service $svc
 Get-Service $svc
} catch {
 if ($firewall) {Remove-NetFirewallRule -Name $rule}
 if ($created) {Stop-Service $svc -ErrorAction SilentlyContinue; & C:\Windows\System32\sc.exe delete $svc}
 if (Test-Path $exe) {Remove-Item -LiteralPath $exe}
 if (Test-Path "$dest\Grants") {[IO.Directory]::Delete("$dest\Grants")}
 [IO.Directory]::Delete($dest)
 throw
}
