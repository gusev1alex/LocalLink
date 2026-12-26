# Per-user display settings only. Install/approve the exact VDD first.
# No downloads, topology change, primary-screen reassignment or registry edits.
[CmdletBinding()]
param([ValidateSet('Check','Apply','Restore')][string]$Action='Check')
$ErrorActionPreference='Stop'
Set-StrictMode -Version 2
function Assert-PlainPath([string]$Path) {
 if ($Path -notmatch '^C:\\' -or $Path.Substring(2).Contains(':') -or $Path.Contains('/')) {throw 'Use an absolute local C path'}
 $item='C:\'
 foreach ($part in $Path.Substring(3).Split('\')) {
  if (!$part -or $part.EndsWith(' ') -or $part.EndsWith('.')) {throw 'Invalid path'}
  $item=Join-Path $item $part
  if ((Test-Path -LiteralPath $item) -and ((Get-Item -LiteralPath $item -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) {throw 'Redirected path'}
 }
}
function Read-LocalJson([string]$Path) {
 Assert-PlainPath $Path
 if (!(Test-Path -LiteralPath $Path -PathType Leaf)) {throw "Missing $Path. First use LocalLink to verify and bind the active VDD."}
 if ((Get-Item -LiteralPath $Path).Length -gt 4096) {throw 'Invalid local state'}
 return ([IO.File]::ReadAllText($Path) | ConvertFrom-Json)
}
function Assert-Binding($Binding) {
 if ($Binding.catalog_sha256 -ne 'ee3501e3120210e16cf198b57cac55b23f4ad41a58f597199d99c47d6a5f5ac8' -or
     $Binding.adapter_sha256 -notmatch '^[a-f0-9]{64}$' -or $Binding.monitor_sha256 -notmatch '^[a-f0-9]{64}$') {
  throw 'Expected an approved VirtualDrivers 26.12.3 x64 output'
 }
}
function Assert-Backup($Backup,$Binding) {
 Assert-Binding $Backup
 if ($Backup.adapter_sha256 -ne $Binding.adapter_sha256 -or $Backup.monitor_sha256 -ne $Binding.monitor_sha256) {throw 'Rollback belongs to another display'}
 foreach ($n in @($Backup.width,$Backup.height,$Backup.hz)) {
  if ($n -notmatch '^[1-9][0-9]{0,4}$') {throw 'Invalid rollback mode'}
 }
}
function Assert-Driver([string]$Inf) {
 if ($Inf -notmatch '^C:\\Windows\\System32\\DriverStore\\FileRepository\\mttvdd\.inf_amd64_[0-9a-f]+\\mttvdd\.inf$') {throw 'Not the expected VDD driver store path'}
 $dir=[IO.Path]::GetDirectoryName($Inf)
 $files=@{
  'MttVDD.inf'='2cb2bbf71a3174bc37e5e12be245eb8b767b6b3aac0ab2b36da55ccc61f943b9'
  'MttVDD.dll'='b0e39e6ea01171f1dca7b047d09100400f40883ce6a4fe1b37eb80ac095d7828'
  'MttVDD.cat'='ee3501e3120210e16cf198b57cac55b23f4ad41a58f597199d99c47d6a5f5ac8'
 }
 foreach ($file in $files.Keys) {
  $path=Join-Path $dir $file
  Assert-PlainPath $path
  if ((Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash -ne $files[$file]) {throw "Installed package mismatch: $file"}
 }
 $sig=Get-AuthenticodeSignature -LiteralPath (Join-Path $dir 'MttVDD.cat')
 if ($sig.Status -ne 'Valid' -or $sig.SignerCertificate.Subject -notmatch 'O=SignPath Foundation(,|$)') {throw 'Installed VDD catalog is not trusted'}
}

# Resolve the adapter by its device interface, never by its name or HDMI type.
# QueryDisplayConfig supplies the actual rational refresh rate. Change only
# width, height and frequency on a separately extended, approved GDI source.
$native=@'
using System;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;
namespace LocalLink165 {
public static class Display {
 const string User=@"C:\Windows\System32\user32.dll", Setup=@"C:\Windows\System32\setupapi.dll";
 [StructLayout(LayoutKind.Sequential)] struct Luid { public uint lo,hi; }
 [StructLayout(LayoutKind.Sequential)] struct Path {
  public Luid src; public uint sId,sMode,sFlags;
  public Luid dst; public uint tId,tMode,tech,rotation,scale,num,den,scan,available,tFlags,flags;
 }
 [StructLayout(LayoutKind.Sequential,Size=64)] struct ModeInfo { public uint type; }
 [StructLayout(LayoutKind.Sequential)] struct Header { public uint kind,size; public Luid adapter; public uint id; }
 [StructLayout(LayoutKind.Sequential,CharSet=CharSet.Unicode)] struct Source {
  public Header hdr; [MarshalAs(UnmanagedType.ByValTStr,SizeConst=32)] public string name;
 }
 [StructLayout(LayoutKind.Sequential,CharSet=CharSet.Unicode)] struct Adapter {
  public Header hdr; [MarshalAs(UnmanagedType.ByValTStr,SizeConst=128)] public string path;
 }
 [StructLayout(LayoutKind.Sequential,CharSet=CharSet.Unicode)] struct Target {
  public Header hdr; public uint flags,tech; public ushort make,model; public uint connector;
  [MarshalAs(UnmanagedType.ByValTStr,SizeConst=64)] public string name;
  [MarshalAs(UnmanagedType.ByValTStr,SizeConst=128)] public string path;
 }
 [StructLayout(LayoutKind.Sequential)] struct Device { public uint size; public Guid guid; public uint id; public IntPtr reserved; }
 [StructLayout(LayoutKind.Sequential)] struct Property { public Guid guid; public uint pid; }
 // Native DEVMODEW, with the unused fields preserved from EnumDisplaySettingsExW.
 [StructLayout(LayoutKind.Explicit,Size=220)] struct DevMode {
  [FieldOffset(68)] public ushort size;
  [FieldOffset(72)] public uint fields;
  [FieldOffset(84)] public int rotation;
  [FieldOffset(168)] public int depth;
  [FieldOffset(172)] public int width;
  [FieldOffset(176)] public int height;
  [FieldOffset(180)] public int flags;
  [FieldOffset(184)] public int hz;
 }
 [DllImport(@"C:\Windows\System32\kernel32.dll")] public static extern uint WTSGetActiveConsoleSessionId();
 [DllImport(User)] static extern int GetDisplayConfigBufferSizes(uint f,out uint p,out uint m);
 [DllImport(User)] static extern int QueryDisplayConfig(uint f,ref uint p,[Out] Path[] paths,ref uint m,[Out] ModeInfo[] modes,IntPtr id);
 [DllImport(User)] static extern int DisplayConfigGetDeviceInfo(ref Source value);
 [DllImport(User)] static extern int DisplayConfigGetDeviceInfo(ref Adapter value);
 [DllImport(User)] static extern int DisplayConfigGetDeviceInfo(ref Target value);
 [DllImport(User,CharSet=CharSet.Unicode,ExactSpelling=true)] static extern bool EnumDisplaySettingsExW(string source,int index,ref DevMode mode,uint flags);
 [DllImport(User,CharSet=CharSet.Unicode,ExactSpelling=true)] static extern int ChangeDisplaySettingsExW(string source,ref DevMode mode,IntPtr hwnd,uint flags,IntPtr data);
 [DllImport(Setup)] static extern IntPtr SetupDiCreateDeviceInfoList(IntPtr cls,IntPtr parent);
 [DllImport(Setup)] static extern bool SetupDiDestroyDeviceInfoList(IntPtr set);
 [DllImport(Setup,CharSet=CharSet.Unicode,ExactSpelling=true)] static extern bool SetupDiOpenDeviceInterfaceW(IntPtr set,string path,uint flags,ref Device iface);
 [DllImport(Setup,SetLastError=true)] static extern bool SetupDiGetDeviceInterfaceDetailW(IntPtr set,ref Device iface,IntPtr data,uint size,out uint required,ref Device device);
 [DllImport(Setup)] static extern bool SetupDiGetDevicePropertyW(IntPtr set,ref Device device,ref Property key,out uint type,[Out] byte[] value,uint size,out uint needed,uint flags);
 [DllImport(Setup,CharSet=CharSet.Unicode,ExactSpelling=true)] static extern bool SetupGetInfDriverStoreLocationW(string inf,IntPtr platform,IntPtr locale,StringBuilder result,uint length,IntPtr needed);
 public static string DriverInf(string path) {
  IntPtr set=SetupDiCreateDeviceInfoList(IntPtr.Zero,IntPtr.Zero);
  if (set==new IntPtr(-1)) throw new Exception("SetupAPI unavailable");
  try {
   Device iface=new Device {size=(uint)Marshal.SizeOf(typeof(Device))}, dev=iface;
   uint required, type;
   if (!SetupDiOpenDeviceInterfaceW(set,path,0,ref iface)) throw new Exception("Adapter interface unavailable");
   if (SetupDiGetDeviceInterfaceDetailW(set,ref iface,IntPtr.Zero,0,out required,ref dev) || Marshal.GetLastWin32Error()!=122)
    throw new Exception("Adapter instance unavailable");
   Property key=new Property {guid=new Guid("a8b865dd-2e3d-4094-ad97-e593a70c75d6"),pid=5};
   byte[] file=new byte[520];
   if (!SetupDiGetDevicePropertyW(set,ref dev,ref key,out type,file,520,out required,0) || type!=18 || required<4 || required>520)
    throw new Exception("Driver INF unavailable");
   string name=Encoding.Unicode.GetString(file,0,(int)required).TrimEnd('\0');
   if (!System.Text.RegularExpressions.Regex.IsMatch(name,@"^oem[0-9]+\.inf$",System.Text.RegularExpressions.RegexOptions.IgnoreCase)) throw new Exception("Unexpected OEM INF");
   StringBuilder result=new StringBuilder(260);
   if (!SetupGetInfDriverStoreLocationW(name,IntPtr.Zero,IntPtr.Zero,result,260,IntPtr.Zero)) throw new Exception("Driver store unavailable");
   return result.ToString();
  } finally {SetupDiDestroyDeviceInfoList(set);}
 }
 public class Output {
  public string Name,Adapter; public int Width,Height,Hz; public double ActiveHz; public bool Extended;
 }
 static string Hash(string path) {
  using (SHA256 h=SHA256.Create()) {
   return BitConverter.ToString(h.ComputeHash(Encoding.UTF8.GetBytes(path.ToUpperInvariant()))).Replace("-","");
  }
 }
 static DevMode Read(string name,int index) {
  DevMode m=new DevMode {size=220};
  if (!EnumDisplaySettingsExW(name,index,ref m,0) || m.rotation!=0 || (m.flags&2)!=0) throw new Exception("Expected an active progressive, unrotated output");
  return m;
 }
 public static Output Get(string adapterHash,string monitorHash) {
  uint n,m;
  if (GetDisplayConfigBufferSizes(2,out n,out m)!=0 || n==0 || n>256 || m>1024) throw new Exception("Active paths unavailable");
  Path[] paths=new Path[n];
  if (QueryDisplayConfig(2,ref n,paths,ref m,new ModeInfo[m],IntPtr.Zero)!=0) throw new Exception("Topology changed; retry");
  Output found=null;
  string[] names=new string[n];
  for (int i=0;i<n;i++) {
   Path p=paths[i];
   Source s=new Source {hdr=new Header {kind=1,size=(uint)Marshal.SizeOf(typeof(Source)),adapter=p.src,id=p.sId}};
   if (DisplayConfigGetDeviceInfo(ref s)!=0 || String.IsNullOrEmpty(s.name)) throw new Exception("Cannot identify every display source");
   names[i]=s.name;
   if ((p.flags&1)==0 || p.available==0 || (p.tech!=5 && p.tech!=16 && p.tech!=17)) continue;
   Adapter a=new Adapter {hdr=new Header {kind=4,size=(uint)Marshal.SizeOf(typeof(Adapter)),adapter=p.dst}};
   Target t=new Target {hdr=new Header {kind=2,size=(uint)Marshal.SizeOf(typeof(Target)),adapter=p.dst,id=p.tId}};
   if (DisplayConfigGetDeviceInfo(ref a)!=0 || DisplayConfigGetDeviceInfo(ref t)!=0 || String.IsNullOrEmpty(a.path) || String.IsNullOrEmpty(t.path)) continue;
   if (Hash(a.path)!=adapterHash.ToUpperInvariant() || Hash(t.path)!=monitorHash.ToUpperInvariant()) continue;
   if (found!=null) throw new Exception("Ambiguous VDD binding");
   DevMode mode=Read(s.name,-1);
   found=new Output { Name=s.name, Adapter=a.path, Width=mode.width, Height=mode.height, Hz=mode.hz, ActiveHz=p.den==0 ? 0 : (double)p.num/p.den, Extended=n>1 };
  }
  if (found==null) throw new Exception("No matching active VDD. Verify the display in LocalLink.");
  int matches=0;
  foreach(string name in names) if (String.Equals(name,found.Name,StringComparison.OrdinalIgnoreCase)) matches++;
  if (matches!=1) throw new Exception("Mirrored screen. Choose Extend in Windows.");
  return found;
 }
 public static void Set(string adapterHash,string monitorHash,string expectedName,int width,int height,int hz,uint flags) {
  Output o=Get(adapterHash,monitorHash);
  if (o.Name!=expectedName || flags>2) throw new Exception("Display mapping changed");
  DevMode current=Read(o.Name,-1);
  for(int i=0;i<8192;i++) {
   DevMode d=new DevMode {size=220};
   if (!EnumDisplaySettingsExW(o.Name,i,ref d,0)) break;
   if (d.width!=width || d.height!=height || d.hz!=hz || d.depth!=current.depth || d.rotation!=0 || (d.flags&2)!=0) continue;
   d.fields=0x00580000; // DM_PELSWIDTH | DM_PELSHEIGHT | DM_DISPLAYFREQUENCY
   int result=ChangeDisplaySettingsExW(o.Name,ref d,IntPtr.Zero,flags,IntPtr.Zero);
   if (result!=0) throw new Exception("ChangeDisplaySettingsExW returned "+result);
   return;
  }
  throw new Exception("The requested mode is not advertised by this output");
 }
}
}
'@

function Get-ApprovedOutput {
 return [LocalLink165.Display]::Get($binding.adapter_sha256,$binding.monitor_sha256)
}
function Test-Mode($Output,$Mode) {
 return ($Output.Width -eq $Mode.width -and $Output.Height -eq $Mode.height -and
   $Output.Hz -eq $Mode.hz -and [Math]::Abs($Output.ActiveHz - [double]$Mode.hz) -le 0.6)
}
function Set-ApprovedMode($Mode,[uint32]$Flags) {
 $live=Get-ApprovedOutput
 if ($live.Name -ne $initial.Name -or $live.Adapter -ne $initial.Adapter) {throw 'Topology changed. Check the VDD again.'}
 [LocalLink165.Display]::Set($binding.adapter_sha256,$binding.monitor_sha256,$initial.Name,$Mode.width,$Mode.height,$Mode.hz,$Flags)
 if ($Flags -eq 2) {return} # CDS_TEST
 for ($i=0; $i -lt 20; $i++) {
  Start-Sleep -Milliseconds 150
  try {
   $actual=Get-ApprovedOutput
   if ((Test-Mode $actual $Mode) -and $actual.Name -eq $initial.Name) {
    Write-Host ('{0}   {1}x{2}   {3:N3} Hz' -f $actual.Name,$actual.Width,$actual.Height,$actual.ActiveHz)
    return
   }
  } catch { if ($i -eq 19) {throw} }
 }
 throw 'Windows did not confirm the requested size and active refresh rate'
}
function Confirm-TemporaryMode {
 while ([Console]::KeyAvailable) {[void][Console]::ReadKey($true)}
 Write-Host 'Press Y within 20 seconds to save. Any other key or timeout restores the old mode.'
 $timer=[Diagnostics.Stopwatch]::StartNew()
 while ($timer.Elapsed.TotalSeconds -lt 20) {
  if ([Console]::KeyAvailable) {return ([Console]::ReadKey($true).Key -eq [ConsoleKey]::Y)}
  Start-Sleep -Milliseconds 100
 }
 return $false
}
function Restore-PreviousMode($Mode) {
 Set-ApprovedMode $Mode 2
 Set-ApprovedMode $Mode 1
 $archived=$statePath+'.restored-'+[guid]::NewGuid().ToString('N')
 [IO.File]::Move($statePath,$archived)
 Write-Host 'Previous VDD mode restored.'
}
function Invoke-ProfileChange {
 $goal=[pscustomobject]@{width=2560;height=1440;hz=165}
 Write-Host ('Approved VDD   {0}   {1}x{2}   {3:N3} Hz' -f $initial.Name,$initial.Width,$initial.Height,$initial.ActiveHz)
 if ($Action -eq 'Check') {
  Set-ApprovedMode $goal 2
  if (Test-Mode $initial $goal) {Write-Host '2560x1440 165 Hz is active.'}
  else {Write-Host '2560x1440 165 Hz passed CDS_TEST but is not active.'}
  return
 }
 if ([Console]::IsInputRedirected -or [Console]::IsOutputRedirected) {throw 'An interactive console is required'}
 if ($Action -eq 'Restore') {
  $old=Read-LocalJson $statePath
  Assert-Backup $old $binding
  Set-ApprovedMode $old 2
  if ((Read-Host "Type RESTORE for $($old.width)x$($old.height) $($old.hz) Hz on this VDD only") -cne 'RESTORE') {throw 'Cancelled'}
  Restore-PreviousMode $old
  return
 }
 if (Test-Mode $initial $goal) {Write-Host 'Already active. No change.'; return}
 if (!$initial.Extended) {throw 'Keep a physical monitor active in Extend mode for the first switch'}
 if (Test-Path -LiteralPath $statePath) {throw "Restore the previous session first. Backup: $statePath"}
 if (!(Test-Mode $initial $initial)) {throw 'Current frequency is unknown or inconsistent. Cannot guarantee rollback.'}
 $old=[pscustomobject]@{
  adapter_sha256=$binding.adapter_sha256; monitor_sha256=$binding.monitor_sha256; catalog_sha256=$binding.catalog_sha256
  width=$initial.Width; height=$initial.Height; hz=$initial.Hz
 }
 Assert-Backup $old $binding
 Set-ApprovedMode $old 2
 Set-ApprovedMode $goal 2
 if ((Read-Host 'Check the physical fallback monitor. Type APPLY to try 2560x1440 165 Hz on this VDD only') -cne 'APPLY') {throw 'Cancelled'}
 $live=Get-ApprovedOutput
 if (!$live.Extended -or !(Test-Mode $live $old) -or $live.Name -ne $initial.Name) {throw 'Topology changed during confirmation'}
 Assert-Driver ([LocalLink165.Display]::DriverInf($live.Adapter))
 $bytes=[Text.Encoding]::UTF8.GetBytes(($old | ConvertTo-Json -Compress))
 $handle=[IO.File]::Open($statePath,[IO.FileMode]::CreateNew,[IO.FileAccess]::Write,[IO.FileShare]::None)
 try {$handle.Write($bytes,0,$bytes.Length); $handle.Flush($true)} finally {$handle.Dispose()}
 Write-Host "Rollback saved to $statePath"
 $saved=$false
 try {
  Set-ApprovedMode $goal 0 # Temporary only
  if (Confirm-TemporaryMode) {
   Set-ApprovedMode $goal 1 # CDS_UPDATEREGISTRY for the current user
   $saved=$true
   Write-Host 'Mode saved. Run -Action Restore here before uninstalling the VDD.'
  }
 } finally {
  if (!$saved) {Restore-PreviousMode $old}
 }
}

if ($env:PROCESSOR_ARCHITECTURE -ne 'AMD64' -or $env:SystemRoot -ne 'C:\Windows' -or ![Environment]::Is64BitProcess) {throw 'Native Windows x64 on C is required'}
Assert-PlainPath $env:APPDATA
Assert-PlainPath ([IO.Path]::GetTempPath().TrimEnd('\'))
$dir=Join-Path $env:APPDATA 'LocalLink'
$statePath=Join-Path $dir 'display165-rollback.json'
Assert-PlainPath $statePath
$binding=Read-LocalJson (Join-Path $dir 'verified-virtual-display.json')
Assert-Binding $binding
if (!('LocalLink165.Display' -as [type])) {Add-Type -TypeDefinition $native -Language CSharp}
if ([LocalLink165.Display]::WTSGetActiveConsoleSessionId() -ne [Diagnostics.Process]::GetCurrentProcess().SessionId) {throw 'Use the interactive Windows console session'}
$initial=Get-ApprovedOutput
Assert-Driver ([LocalLink165.Display]::DriverInf($initial.Adapter))
Invoke-ProfileChange
