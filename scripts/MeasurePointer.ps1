[CmdletBinding()]
param(
    [Parameter(Mandatory=$true)][string]$DisplayName,
    [ValidateRange(5,60)][int]$Seconds = 20
)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms,System.Drawing
Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class PointerTestDpi {
    [DllImport("user32.dll")] public static extern IntPtr SetThreadDpiAwarenessContext(IntPtr context);
}
'@
[void][PointerTestDpi]::SetThreadDpiAwarenessContext([IntPtr](-4))
$screen = [Windows.Forms.Screen]::AllScreens | Where-Object { $_.DeviceName -eq $DisplayName }
if (@($screen).Count -ne 1) {
    $choices = ([Windows.Forms.Screen]::AllScreens | ForEach-Object { $_.DeviceName }) -join ', '
    throw "Choose one active display: $choices"
}
$form = [Windows.Forms.Form]::new()
$form.Text = 'LocalLink · проверка указателя'
$form.StartPosition = 'Manual'
$form.FormBorderStyle = 'None'
$form.Bounds = $screen.Bounds
$form.KeyPreview = $true
$start = [Windows.Forms.Button]::new()
$start.Text = 'Начать проверку мыши'
$start.Width = 210
$start.Height = 36
$start.Left = [int](($form.ClientSize.Width - $start.Width) / 2)
$start.Top = [int](($form.ClientSize.Height - $start.Height) / 2)
$form.Controls.Add($start)
$help = [Windows.Forms.Label]::new()
$help.Text = 'Esc закрывает окно. После старта отправь тест с Mac.'
$help.AutoSize = $true
$help.Left = 12
$help.Top = 12
$form.Controls.Add($help)
$state = @{
    Clock = [Diagnostics.Stopwatch]::new()
    Events = [Collections.Generic.List[object]]::new()
    Last = $null
}
$timer = [Windows.Forms.Timer]::new()
$timer.Interval = 100
$timer.Add_Tick({
    if ($state.Clock.Elapsed.TotalSeconds -ge $Seconds) { $form.Close() }
})
$start.Add_Click({
    $start.Hide()
    $help.Hide()
    $state.Clock.Start()
    $timer.Start()
})
$form.Add_MouseMove({
    param($sender, $eventArgs)
    if (!$state.Clock.IsRunning -or $state.Events.Count -ge 12000) { return }
    $p = [Windows.Forms.Cursor]::Position
    $state.Events.Add([pscustomobject]@{
        t_ms = [math]::Round($state.Clock.Elapsed.TotalMilliseconds,3)
        x = $p.X
        y = $p.Y
        dx = if ($null -ne $state.Last) { $p.X - $state.Last.X } else { 0 }
        dy = if ($null -ne $state.Last) { $p.Y - $state.Last.Y } else { 0 }
    })
    $state.Last = $p
})
$form.Add_KeyDown({
    param($sender, $eventArgs)
    if ($eventArgs.KeyCode -eq [Windows.Forms.Keys]::Escape) { $form.Close() }
})
try {
    [void]$form.ShowDialog()
    [pscustomobject]@{
        display = $screen.DeviceName
        bounds = [ordered]@{
            x=$screen.Bounds.X; y=$screen.Bounds.Y
            width=$screen.Bounds.Width; height=$screen.Bounds.Height
        }
        mouse_move = $state.Events.ToArray()
    } | ConvertTo-Json -Depth 4 -Compress
} finally {
    $timer.Stop()
    $timer.Dispose()
    $form.Dispose()
}
