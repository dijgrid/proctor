# Installs or upgrades proctor on Windows:
#   irm https://raw.githubusercontent.com/dijgrid/proctor/main/install.ps1 | iex

# In a block of its own, so that nothing is left behind in the session.
& {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue' # The progress bar makes downloads slow.

    $from = 'https://github.com/dijgrid/proctor/releases/latest/download'
    $dir = Join-Path $env:LOCALAPPDATA 'Programs\proctor'
    $arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
    $file = "proctor-windows-$arch.exe"
    $new = Join-Path $dir 'proctor-new.exe'
    $exe = Join-Path $dir 'proctor.exe'
    $sums = Join-Path $dir 'SHA256SUMS'

    New-Item -ItemType Directory -Force $dir | Out-Null
    try {
        Invoke-WebRequest -UseBasicParsing "$from/$file" -OutFile $new
        Invoke-WebRequest -UseBasicParsing "$from/SHA256SUMS" -OutFile $sums
        $line = @(Get-Content $sums | Where-Object { ($_ -split '\s+')[1] -eq $file })
        if ($line.Count -ne 1 -or (Get-FileHash $new -Algorithm SHA256).Hash -ne ($line[0] -split '\s+')[0]) {
            throw 'The download is damaged: its checksum is wrong. Nothing was installed.'
        }
        $version = & $new version
        if ($LASTEXITCODE -ne 0) { throw 'The download does not run on this computer. Nothing was installed.' }
        Move-Item -Force $new $exe
    } finally {
        Remove-Item -Force -ErrorAction SilentlyContinue $new, $sums
    }
    Write-Host "Installed $version in $dir"

    # Read and write the raw value: the usual calls would replace entries such
    # as %USERPROFILE%\bin with what they stand for today.
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
    $path = [string]$key.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
    if (($path -split ';') -notcontains $dir) {
        $entries = @($path -split ';' | Where-Object { $_ }) + $dir
        $key.SetValue('Path', ($entries -join ';'), 'ExpandString')
        # Setting any variable this way tells running programs to reload PATH.
        [Environment]::SetEnvironmentVariable('PROCTOR_INSTALL', $null, 'User')
        Write-Host 'Added it to your PATH. Open a new terminal to use proctor.'
    }
    $key.Close()
}
