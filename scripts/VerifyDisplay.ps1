# The caller supplies the original, unmodified x64 archive on C:. This verifier
# never installs a certificate, starts a downloaded file or changes signing
# policy. Use the manufacturer's Device Manager wizard for the actual install.
[CmdletBinding(DefaultParameterSetName='Prepare')]
param(
 [Parameter(Mandatory=$true)] [string]$Archive,
 [string]$SignTool,
 [Parameter(ParameterSetName='Prepare')] [switch]$Stage,
 [Parameter(ParameterSetName='Undo')] [switch]$UndoStage
)
$ErrorActionPreference='Stop'
function Assert-PlainPath([string]$Path) {
 if ($Path -notmatch '^C:\\' -or $Path.Substring(2).Contains(':') -or $Path.Contains('/')) { throw 'Use an absolute local C path' }
 $item='C:\'
 foreach ($part in $Path.Substring(3).Split('\')) {
  if (!$part -or $part -eq '..' -or $part -eq '.' -or $part.EndsWith(' ') -or $part.EndsWith('.')) {throw 'Invalid path'}
  $item=Join-Path $item $part
  if ((Test-Path -LiteralPath $item) -and ((Get-Item -LiteralPath $item -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) {throw 'Redirected path'}
 }
}
function Assert-NoExistingDriver {
 $path=[Microsoft.Win32.Registry]::GetValue('HKEY_LOCAL_MACHINE\SOFTWARE\MikeTheTech\VirtualDisplayDriver','VDDPATH',$null)
 if ($path -and $path -ne 'C:\VirtualDisplayDriver') {throw 'Existing VDDPATH override. Stop and review the current installation.'}
 $devices=@(Get-CimInstance -ClassName Win32_PnPEntity -Filter "PNPClass='Display'" |
  Where-Object { $_.HardwareID -contains 'Root\MttVDD' -or $_.HardwareID -contains 'MttVDD' })
 if ($devices.Count -ne 0) {throw 'An MttVDD adapter already exists. Do not duplicate it. Uninstall in Device Manager before undoing staging.'}
}
function Set-RenderAdapter([string]$XmlPath) {
 # Documented settings file, not a catalog member. Leave all signed files
 # unchanged. The shipped XML already advertises 165 Hz for all resolutions.
 $text=[IO.File]::ReadAllText($XmlPath)
 $xml=[xml]$text
 $res=@($xml.vdd_settings.resolutions.resolution | Where-Object { $_.width -eq '2560' -and $_.height -eq '1440' })
 if ($res.Count -ne 1 -or $xml.vdd_settings.global.g_refresh_rate -notcontains '165' -or
     $xml.vdd_settings.monitors.count -ne '1' -or !$text.Contains('<friendlyname>default</friendlyname>')) {throw 'Unexpected VDD configuration'}
 [IO.File]::WriteAllText($XmlPath,$text.Replace('<friendlyname>default</friendlyname>','<friendlyname>NVIDIA GeForce RTX 3080</friendlyname>'),[Text.UTF8Encoding]::new($false))
}
if ($env:PROCESSOR_ARCHITECTURE -ne 'AMD64' -or $env:SystemRoot -ne 'C:\Windows' -or ![Environment]::Is64BitProcess) {throw 'Native Windows x64 on C is required'}
Assert-PlainPath $Archive
if ($SignTool) {
 Assert-PlainPath $SignTool
 if ($SignTool -notmatch '^C:\\Program Files( \(x86\))?\\Windows Kits\\10\\bin\\[0-9.]+\\x64\\signtool\.exe$') {throw 'Use the x64 SignTool supplied with the Windows SDK'}
 $toolSignature=Get-AuthenticodeSignature -LiteralPath $SignTool
 if ($toolSignature.Status -ne 'Valid' -or $toolSignature.SignerCertificate.Subject -notmatch 'O=Microsoft Corporation(,|$)') {throw 'Invalid Microsoft SDK tool signature'}
}
$source='https://github.com/VirtualDrivers/Virtual-Display-Driver/releases/download/26.12.3/VirtualDisplayDriver-x64.Driver.Only.zip'
$archiveHash='9238068c6288e05445381e7bfb111d71e1a554d44f5f9293d5156d181c83c066'
$files=@{
 'MttVDD.cat'='ee3501e3120210e16cf198b57cac55b23f4ad41a58f597199d99c47d6a5f5ac8'
 'MttVDD.inf'='2cb2bbf71a3174bc37e5e12be245eb8b767b6b3aac0ab2b36da55ccc61f943b9'
 'MttVDD.dll'='b0e39e6ea01171f1dca7b047d09100400f40883ce6a4fe1b37eb80ac095d7828'
 'vdd_settings.xml'='f2d9d56cb62ab7f406b47b0c351aebe8b22486e7567953d591f69d439e03a535'
}
$change=$Stage -or $UndoStage
if ($change -and !([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {throw 'Staging requires a separately approved UAC elevation. Run verification first.'}
$base=if($change){'C:\Program Files'}else{$env:LOCALAPPDATA}
$destination='C:\VirtualDisplayDriver'
$moved=$false
Assert-PlainPath $base
$folder=Join-Path $base ('LocalLink-Verify-'+[guid]::NewGuid().ToString('N'))
Add-Type -AssemblyName System.IO.Compression
Add-Type -AssemblyName System.IO.Compression.FileSystem
New-Item $folder -ItemType Directory | Out-Null
try {
 # Keep the exact stream hashed below open through extraction, including
 # when an elevated process reads a file from the user's incoming folder.
 $stream=[IO.File]::Open($Archive,[IO.FileMode]::Open,[IO.FileAccess]::Read,[IO.FileShare]::Read)
 $zip=$null
 try {
  if ($stream.Length -gt 1048576 -or (Get-FileHash -InputStream $stream -Algorithm SHA256).Hash -ne $archiveHash) {throw "Expected the exact x64 package from $source"}
  $stream.Position=0
  $zip=[IO.Compression.ZipArchive]::new($stream,[IO.Compression.ZipArchiveMode]::Read,$true)
  if ($zip.Entries.Count -ne $files.Count) {throw 'Unexpected archive contents'}
  foreach ($name in $files.Keys) {
   $entry=$zip.GetEntry($name)
   if (!$entry -or $entry.Length -gt 1048576) {throw "Missing or unexpected file: $name"}
   $target=Join-Path $folder $name
   [IO.Compression.ZipFileExtensions]::ExtractToFile($entry,$target,$false)
   if ((Get-FileHash -LiteralPath $target -Algorithm SHA256).Hash -ne $files[$name]) {throw "File hash mismatch: $name"}
  }
 } finally { if ($null -ne $zip) {$zip.Dispose()}; $stream.Dispose() }
 $cat=Join-Path $folder 'MttVDD.cat'
 $inf=Join-Path $folder 'MttVDD.inf'
 $signed=Get-AuthenticodeSignature -LiteralPath $cat
 if ($signed.Status -ne 'Valid' -or $signed.SignerCertificate.Subject -notmatch 'O=SignPath Foundation(,|$)') {throw "Unexpected publisher or trust status: $($signed.Status)"}
 $sha=[Security.Cryptography.SHA256]::Create()
 try {$leaf=[BitConverter]::ToString($sha.ComputeHash($signed.SignerCertificate.RawData)).Replace('-','')} finally {$sha.Dispose()}
 if ($leaf -ne '69dfd3e1cbd49f039463edfe4c0d876c1dc7fdcd3aef08700a41355dc6c15fdb') {throw 'Unexpected catalog signing certificate'}
 # Before registration the catalog need not exist in CatRoot. Use the
 # neighboring file explicitly with WinVerifyTrust for both members.
 # This verifies Authenticode and does not change Windows PnP policy.
 Assert-PlainPath ([IO.Path]::GetTempPath().TrimEnd('\'))
 if (!('LocalLinkVDD.Trust26123' -as [type])) {
  Add-Type -Language CSharp -TypeDefinition @'
using System;
using System.IO;
using System.ComponentModel;
using System.Runtime.InteropServices;
namespace LocalLinkVDD {
 public static class Trust26123 {
  const string Trust=@"C:\Windows\System32\wintrust.dll";
  [StructLayout(LayoutKind.Sequential)] struct Data {
   public uint size;
   public IntPtr policy,sip;
   public uint ui,revocation,choice;
   public IntPtr subject;
   public uint action;
   public IntPtr state,url;
   public uint flags,context;
   public IntPtr settings;
  }
  [StructLayout(LayoutKind.Sequential,CharSet=CharSet.Unicode)] struct FileInfo {
   public uint size;
   public string path;
   public IntPtr handle,knownSubject;
  }
  [StructLayout(LayoutKind.Sequential,CharSet=CharSet.Unicode)] struct CatalogInfo {
   public uint size,version;
   public string catalog,tag,member;
   public IntPtr handle,digest;
   public uint digestLen;
   public IntPtr ctl,admin;
  }
  [DllImport(Trust,ExactSpelling=true)] static extern uint WinVerifyTrust(IntPtr hwnd,ref Guid action,ref Data data);
  [DllImport(Trust,ExactSpelling=true,CharSet=CharSet.Unicode,SetLastError=true)]
  static extern bool CryptCATAdminAcquireContext2(out IntPtr admin,IntPtr subsystem,string algorithm,IntPtr policy,uint flags);
  [DllImport(Trust,ExactSpelling=true,SetLastError=true)]
  static extern bool CryptCATAdminCalcHashFromFileHandle2(IntPtr admin,IntPtr file,ref uint length,[Out] byte[] digest,uint flags);
  [DllImport(Trust,ExactSpelling=true)] static extern bool CryptCATAdminReleaseContext(IntPtr admin,uint flags);
  static void VerifySubject(uint choice,object subject) {
   Guid action=new Guid("00AAC56B-CD44-11D0-8CC2-00C04FC295EE");
   Data data=new Data {size=(uint)Marshal.SizeOf(typeof(Data)),ui=2,revocation=1,choice=choice,action=1,flags=0x2080};
   data.subject=Marshal.AllocHGlobal(Marshal.SizeOf(subject));
   try {
    Marshal.StructureToPtr(subject,data.subject,false);
    try {
     uint status=WinVerifyTrust(new IntPtr(-1),ref action,ref data);
     if (status!=0) throw new Exception("Windows rejected the signature or certificate chain: 0x"+status.ToString("X8"));
    } finally {
     data.action=2;
     uint closed=WinVerifyTrust(new IntPtr(-1),ref action,ref data);
     Marshal.DestroyStructure(data.subject,subject.GetType());
     if (closed!=0) throw new Exception("WinVerifyTrust cleanup failed: 0x"+closed.ToString("X8"));
    }
   } finally {Marshal.FreeHGlobal(data.subject);}
  }
  static void VerifyMember(IntPtr admin,string cat,FileStream file,string expected) {
   byte[] digest=new byte[32];
   uint size=(uint)digest.Length;
   IntPtr handle=file.SafeFileHandle.DangerousGetHandle();
   if (!CryptCATAdminCalcHashFromFileHandle2(admin,handle,ref size,digest,0)) throw new Win32Exception(Marshal.GetLastWin32Error());
   string tag=BitConverter.ToString(digest).Replace("-","");
   if (size!=32 || tag!=expected) throw new Exception("Unexpected catalog hash: "+file.Name);
   file.Seek(0,SeekOrigin.Begin);
   GCHandle pin=GCHandle.Alloc(digest,GCHandleType.Pinned);
   try {
    VerifySubject(2,new CatalogInfo {size=(uint)Marshal.SizeOf(typeof(CatalogInfo)),catalog=cat,tag=tag,member=file.Name,
      handle=handle,digest=pin.AddrOfPinnedObject(),digestLen=size,admin=admin});
   } finally {pin.Free();}
  }
  public static void Verify(string cat,string inf,string dll) {
   using (FileStream c=File.Open(cat,FileMode.Open,FileAccess.Read,FileShare.Read))
   using (FileStream i=File.Open(inf,FileMode.Open,FileAccess.Read,FileShare.Read))
   using (FileStream d=File.Open(dll,FileMode.Open,FileAccess.Read,FileShare.Read)) {
    VerifySubject(1,new FileInfo {size=(uint)Marshal.SizeOf(typeof(FileInfo)),path=cat,handle=c.SafeFileHandle.DangerousGetHandle()});
    IntPtr admin;
    if (!CryptCATAdminAcquireContext2(out admin,IntPtr.Zero,"SHA256",IntPtr.Zero,0)) throw new Win32Exception(Marshal.GetLastWin32Error());
    try {
     VerifyMember(admin,cat,i,"2CB2BBF71A3174BC37E5E12BE245EB8B767B6B3AAC0AB2B36DA55CCC61F943B9");
     // SHA-256 Authenticode digest of the PE, distinct from its raw file hash.
     VerifyMember(admin,cat,d,"A43BD31DAE0ADB8353BDA999FD6F6D2F9C6D9C8C2919C1D9437121282ABE667A");
    } finally {CryptCATAdminReleaseContext(admin,0);}
   }
  }
 }
}
'@
 }
 [LocalLinkVDD.Trust26123]::Verify($cat,$inf,(Join-Path $folder 'MttVDD.dll'))
 if ($SignTool) {
  $build=[Environment]::OSVersion.Version.Build
  $os="2:10.0.$build"
  # Default SignTool verification policy for PnP packages.
  & $SignTool verify /v /o $os $cat
  if ($LASTEXITCODE -ne 0) {throw 'Windows did not confirm the catalog under driver policy. Stop here.'}
  foreach ($file in @($inf,(Join-Path $folder 'MttVDD.dll'))) {
   & $SignTool verify /v /o $os /c $cat $file
   if ($LASTEXITCODE -ne 0) {throw "Driver catalog membership or signature rejected: $file"}
  }
 }
 Write-Output "Verified source $source, SHA-256 $archiveHash, publisher $($signed.SignerCertificate.Subject). Display activation and DXGI compatibility are separate checks."
 if ($change) {
  Assert-PlainPath $destination
  Assert-NoExistingDriver
  Set-RenderAdapter (Join-Path $folder 'vdd_settings.xml')
  if ($Stage) {
   if (Test-Path -LiteralPath $destination) {throw 'C:\VirtualDisplayDriver already exists. No files replaced.'}
   $gpu=@(Get-CimInstance -ClassName Win32_VideoController | Where-Object { $_.Name -eq 'NVIDIA GeForce RTX 3080' -and $_.ConfigManagerErrorCode -eq 0 })
   if ($gpu.Count -ne 1) {throw 'Expected one active NVIDIA GeForce RTX 3080. Nothing staged.'}
   if ((Read-Host 'Keep a physical monitor connected. Type STAGE to prepare C:\VirtualDisplayDriver for one RTX 3080 display') -cne 'STAGE') {throw 'Cancelled'}
   [IO.Directory]::Move($folder,$destination)
   $moved=$true
   Write-Output 'Prepared only. Use Device Manager > Action > Add legacy hardware > Manual > Display adapters > Have Disk > C:\VirtualDisplayDriver\MttVDD.inf. Confirm Windows publisher and UAC. Keep the published oemNN.inf for rollback.'
  } else {
   if ((Get-ChildItem -LiteralPath $destination -Force | Measure-Object).Count -ne $files.Count) {throw 'Folder contents changed. No files moved.'}
   foreach ($name in $files.Keys) {
    $current=Join-Path $destination $name
    Assert-PlainPath $current
    if ((Get-FileHash -LiteralPath $current -Algorithm SHA256).Hash -ne (Get-FileHash -LiteralPath (Join-Path $folder $name) -Algorithm SHA256).Hash) {throw "Modified file: $name. No files moved."}
   }
   $backup=$destination+'-backup-'+[guid]::NewGuid().ToString('N')
   if ((Read-Host "Type UNSTAGE to archive the unmodified LocalLink staging folder as $backup") -cne 'UNSTAGE') {throw 'Cancelled'}
   [IO.Directory]::Move($destination,$backup)
   Write-Output "Staged files preserved in $backup. Windows drivers were not changed."
  }
 }
} finally {
 if (!$moved -and [IO.Directory]::Exists($folder)) {
  foreach($name in $files.Keys) {Remove-Item -LiteralPath (Join-Path $folder $name) -ErrorAction SilentlyContinue}
  [IO.Directory]::Delete($folder)
 }
}
