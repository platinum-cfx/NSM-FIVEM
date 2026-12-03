using module .\cfxBuildContext.psm1
using module .\cfxBuildTools.psm1

function Invoke-RunMSBuild {
    param(
        [CfxBuildContext] $Context,
        [CfxBuildTools] $Tools
    )

    # Private tooling setup
    $sogBefore = "C:\f\shadesofgray_before.ps1"
    $sogAfter = "C:\f\shadesofgray_after.ps1"
    $useSog = $false

    if (!$Context.IsDryRun -and $Context.IsPublicBuild) {
        $someToolIsMissing = ($sogBefore, "C:\f\shadesofgray.cmd", $sogAfter | Test-Path) -contains $false
        if ($someToolIsMissing) {
            throw "Private tooling not found or incomplete, but is required for release build"
        }

        $env:SOG_DISCRIMINATOR = [System.Guid]::NewGuid().ToString()
        
        $useSog = $true
    }

    # setup errors log file
    $errorsLogPath = $Context.getPathInBuildCache("MSBuild.Errors.log")

    if (Test-Path $errorsLogPath) {
        Remove-Item -Force -ErrorAction Ignore $errorsLogPath
    }

    # [SIXM] GitHub-hosted runners may not ship the premake-pinned Windows SDK (10.0.22000.0).
    # Resolve the newest installed Windows 10 SDK and retarget the build to it.
    $sdkVersion = "10.0.22621.0"
    $sdkRoot = "${env:ProgramFiles(x86)}\Windows Kits\10\Include"
    if (Test-Path $sdkRoot) {
        $newestSdk = (Get-ChildItem $sdkRoot -Directory | Where-Object { $_.Name -match '^\d+(\.\d+){3}$' } | Sort-Object -Property { [version]$_.Name } -Descending | Select-Object -First 1).Name
        if ($newestSdk) { $sdkVersion = $newestSdk }
    }
    Write-Host "[SIXM] retargeting MSBuild to Windows SDK $sdkVersion"

    # set the env vars for MSBuild
    $env:UseMultiToolTask = "true"
    $env:TargetPlatformVersion = "10.0.15063.0"
    $env:EnforceProcessCountAcrossBuilds = "true"

    if (Test-Path Env:\platform) {
        Remove-Item Env:\platform
    }

    if ($useSog) {
        Start-Process powershell -ArgumentList "-ExecutionPolicy unrestricted $sogBefore" -NoNewWindow -Wait
    }

    try {
        msbuild @(
            $Context.MSBuildSolution
            "-m"        # Use all CPU cores
            "-v:q"      # Quiet verbosity level
            "-nr:False" # Don't keep MSBuild nodes alive
            "-r"        # Run restore before build
            "-nologo"   # Disable MSBuild banner output
            # In addition to the default console logger, use file logger to store all errors during the build
            "-fl1"
            "-flp1:errorsonly;logfile={0}" -f $errorsLogPath
            "-p:Configuration=release"
            "-p:RestorePackagesConfig=true"
            "-p:PreferredToolArchitecture=x64"
            "-p:WindowsTargetPlatformVersion=$sdkVersion"
        )

        Test-LastExitCode "MSBuild failed"
    }
    catch {
        $msbuildException = $_

        if (Test-Path $errorsLogPath) {
            $esc = $([char]27)

            $red = "$esc[31m"
            $reset = "$esc[0m"

            Write-Host "${red}MSBuild Errors:"
            Write-Host (Get-Content -Raw $errorsLogPath)
            Write-Host $reset
        }

        # rethrow to break the invoker flow
        throw $msbuildException
    }
    finally {
        if ($useSog) {
            Start-Process powershell -ArgumentList "-ExecutionPolicy unrestricted $sogAfter" -NoNewWindow -Wait
        }
    }
}
