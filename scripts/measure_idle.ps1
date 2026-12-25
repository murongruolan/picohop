param([ValidateSet('before','after')] [string]$Label='after')
$ErrorActionPreference='Stop'
$root=Split-Path -Parent $PSScriptRoot
$old=$env:PICOHOP_DATA_DIR
$dir=Join-Path $root ".cache\idle-$Label-$([guid]::NewGuid())"
if (Get-Process PicoHopDev -ErrorAction Ignore) { throw 'Close PicoHopDev first' }
try {
    $env:PICOHOP_DATA_DIR=$dir
    New-Item -Type Directory $dir | Out-Null
    $p=Start-Process "$root\dist\PicoHopDev.exe" -PassThru
    foreach ($phase in 'visible','tray') {
        if ($phase -eq 'tray' -and !$p.CloseMainWindow()) { throw 'Cannot hide window' }
        Start-Sleep 15
        foreach ($i in 1..5) {
            $p.Refresh()
            if ($p.HasExited) { throw 'Unexpected exit' }
            $all=Get-CimInstance Win32_Process -Filter "Name='msedgewebview2.exe'"
            $ids=@($p.Id)
            do {
                $children=@($all | Where-Object { $_.ParentProcessId -in $ids -and $_.ProcessId -notin $ids })
                $ids+=@($children | ForEach-Object ProcessId)
            } while ($children.Count)
            $web=Get-Process -Id ($ids | Select-Object -Skip 1)
            [pscustomobject]@{phase=$phase;sample=$i;mainWS=$p.WorkingSet64;mainPrivate=$p.PrivateMemorySize64;webCount=$web.Count;webWS=($web|Measure-Object WorkingSet64 -Sum).Sum;webPrivate=($web|Measure-Object PrivateMemorySize64 -Sum).Sum} |
                Export-Csv "$dir\samples.csv" -Append -NoTypeInformation
            Start-Sleep 1
        }
    }
    Write-Output "$dir\samples.csv"
} finally {
    if ($p -and !$p.HasExited) { $p.Kill(); $p.WaitForExit() }
    $env:PICOHOP_DATA_DIR=$old
}
