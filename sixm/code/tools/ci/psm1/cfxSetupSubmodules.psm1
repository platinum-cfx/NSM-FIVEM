function Invoke-SetupSubmodules {
    param(
        [string] $Root
    )

    if (!(Test-Path $Root)) {
        throw "Unable to setup submodule in $Root, path does not exist"
    }

    Push-Location $Root
        # SIXM is a standalone source copy nested inside the NSM checkout. It
        # therefore carries its own .gitmodules and pin lock instead of using
        # the parent repository's submodule worktree or Git configuration.
        $pinFile = Join-Path $Root "submodules.lock"
        if (!(Test-Path $pinFile)) {
            throw "SIXM submodule pin lock not found: $pinFile"
        }

        $pathToName = @{}
        $moduleDeclarations = git config -f .gitmodules --get-regexp '^submodule\..*\.path$'
        foreach ($declaration in $moduleDeclarations) {
            $parts = $declaration -split '\s+', 2
            if ($parts.Length -ne 2) {
                throw "Could not parse SIXM .gitmodules entry: $declaration"
            }
            $moduleName = $parts[0] -replace '^submodule\.', '' -replace '\.path$', ''
            $pathToName[$parts[1]] = $moduleName
        }

        $SubModules = Get-Content $pinFile |
            Where-Object { $_.Trim() -and !$_.Trim().StartsWith('#') } |
            ForEach-Object {
                $line = $_.Trim()
                $parts = $line -split '\s+', 2
                if ($parts.Length -ne 2 -or $parts[1] -notmatch '^[0-9a-fA-F]{40}$') {
                    throw "Could not parse SIXM submodule pin: $line"
                }
                [PSCustomObject]@{
                    Path = $parts[0]
                    Hash = $parts[1].ToLowerInvariant()
                }
            }

        if ($SubModules.Count -ne $pathToName.Count) {
            throw "SIXM submodule pin lock has $($SubModules.Count) entries, .gitmodules has $($pathToName.Count)"
        }

        foreach ($submodule in $SubModules) {
            if (!$pathToName.ContainsKey($submodule.Path)) {
                throw "SIXM .gitmodules has no path for pinned submodule $($submodule.Path)"
            }
            $moduleName = $pathToName[$submodule.Path]
            $configuredPath = git config -f .gitmodules --get "submodule.$moduleName.path"
            if ($configuredPath -ne $submodule.Path) {
                throw "SIXM .gitmodules path mismatch for ${moduleName}: $configuredPath"
            }

            $SubmodulePath = $submodule.Path
            $SubmoduleRemote = git config -f .gitmodules --get "submodule.$moduleName.url"
            if (!$SubmoduleRemote) {
                throw "SIXM .gitmodules has no URL for submodule $moduleName"
            }

            if (Test-Path "$SubmodulePath\.git") {
                $currentHash = (git -C $SubmodulePath rev-parse HEAD).Trim()
                if ($currentHash -eq $submodule.Hash) {
                    continue
                }
                git -C $SubmodulePath cat-file -e "$($submodule.Hash)^{commit}" 2>$null
                if ($LASTEXITCODE -ne 0) {
                    git -C $SubmodulePath fetch --depth=1 origin $submodule.Hash
                    if ($LASTEXITCODE -ne 0) {
                        throw "Failed to fetch pinned commit $($submodule.Hash) for $moduleName"
                    }
                }
                git -C $SubmodulePath checkout --detach $submodule.Hash
                if ($LASTEXITCODE -ne 0) {
                    throw "Failed to checkout pinned commit $($submodule.Hash) for $moduleName"
                }
                continue
            }

            if ((Test-Path $SubmodulePath) -and (Get-ChildItem $SubmodulePath -Force | Select-Object -First 1)) {
                throw "SIXM submodule path is populated but is not a Git checkout: $SubmodulePath"
            }

            $Tag = (git ls-remote --tags $SubmoduleRemote | Select-String -Pattern $submodule.Hash | Select-Object -First 1) -replace '^.*tags/([^^]+).*$', '$1'

            if ($Tag) {
                git clone -b $Tag --depth 1 --single-branch $SubmoduleRemote $SubmodulePath
            } else {
                git clone --no-checkout $SubmoduleRemote $SubmodulePath
            }
            if ($LASTEXITCODE -ne 0) {
                throw "Failed to clone $moduleName from $SubmoduleRemote"
            }

            git -C $SubmodulePath cat-file -e "$($submodule.Hash)^{commit}" 2>$null
            if ($LASTEXITCODE -ne 0) {
                git -C $SubmodulePath fetch --depth=1 origin $submodule.Hash
                if ($LASTEXITCODE -ne 0) {
                    throw "Failed to fetch pinned commit $($submodule.Hash) for $moduleName"
                }
            }
            git -C $SubmodulePath checkout --detach $submodule.Hash
            if ($LASTEXITCODE -ne 0) {
                throw "Failed to checkout pinned commit $($submodule.Hash) for $moduleName"
            }
        }
    Pop-Location
}
