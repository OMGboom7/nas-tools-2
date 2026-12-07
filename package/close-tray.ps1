param([int]$ProcessId)
$ErrorActionPreference = "Stop"
Add-Type -TypeDefinition @"
using System;
using System.Runtime.InteropServices;
public static class TrayWindow {
    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    public static extern IntPtr FindWindowEx(IntPtr parent, IntPtr after, string className, string title);
    [DllImport("user32.dll")]
    public static extern uint GetWindowThreadProcessId(IntPtr window, out uint process);
    [DllImport("user32.dll")]
    public static extern bool PostMessage(IntPtr window, uint message, UIntPtr wParam, IntPtr lParam);
}
"@
$window = [IntPtr]::Zero
while ($true) {
    $window = [TrayWindow]::FindWindowEx([IntPtr]::Zero, $window, "NASToolsDesktopWindow", $null)
    if ($window -eq [IntPtr]::Zero) { throw "Desktop window for test process not found" }
    [uint32]$owner = 0
    [void][TrayWindow]::GetWindowThreadProcessId($window, [ref]$owner)
    if ($owner -eq $ProcessId) {
        # WM_COMMAND with the Exit menu item, delivered only to this fixture.
        if (![TrayWindow]::PostMessage($window, 0x111, [UIntPtr]::new(3), [IntPtr]::Zero)) {
            throw "Could not select Exit on the test tray"
        }
        break
    }
}
