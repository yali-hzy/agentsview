# Run from the repository root with Go, a native C compiler, and built web assets.
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true

$goOS = go env GOOS
$goArch = go env GOARCH
if ($goOS -ne $env:TARGET_OS -or $goArch -ne $env:TARGET_ARCH) {
    throw "Wrong runner architecture: $goOS/$goArch"
}
if (!(Test-Path -LiteralPath 'internal/web/dist/index.html')) {
    throw 'The embedded web UI build is missing'
}

go mod download github.com/mattn/go-sqlite3
$sqliteModule = go list -m -f '{{.Dir}}' github.com/mattn/go-sqlite3
$include = Join-Path (Get-Location).Path '.sqlite-include'
$package = Join-Path (Get-Location).Path 'dist/harness-capture'
$scratch = Join-Path ([IO.Path]::GetTempPath()) ('harness-capture-' + [guid]::NewGuid())
$staging = Join-Path $scratch 'staging'
$extract = Join-Path $scratch 'extracted'
New-Item -ItemType Directory -Force $include, $package, $staging, $extract | Out-Null
Copy-Item -Force -LiteralPath (Join-Path $sqliteModule 'sqlite3-binding.h') -Destination (Join-Path $include 'sqlite3.h')
$env:CGO_CFLAGS = '-O2 -g "-I{0}"' -f ($include -replace '\\', '/')
go run ./internal/pricing/cmd/litellm-snapshot -restore

$rev = git rev-parse --short HEAD
$exe = 'agentsview'
if ($IsWindows) {
    $exe = 'bin/agentsview.exe'
    New-Item -ItemType Directory (Join-Path $staging 'bin') | Out-Null
}
$ldflags = "-s -w -X main.version=harness-capture-$rev -X main.commit=$rev -X main.distribution=track3"
go build -buildvcs=false -tags fts5 -ldflags $ldflags -o (Join-Path $staging $exe) ./cmd/agentsview
$tests = 'Test(SelectedCaptureWorkflow|FileEvidence|DatabasesAndWAL|DSHGenerations|PiAndAntigravity)$'
go test -tags fts5 ./internal/evidence ./cmd/agentsview -run $tests
Copy-Item -LiteralPath LICENSE -Destination $staging

$basename = "agentsview-harness-capture-$($env:PLATFORM)"
if ($IsWindows) {
    $archive = Join-Path $package "$basename.zip"
    Compress-Archive -Path (Join-Path $staging '*') -DestinationPath $archive -Force
    Expand-Archive -LiteralPath $archive -DestinationPath $extract
} else {
    $archive = Join-Path $package "$basename.tar.gz"
    tar -C $staging -czf $archive agentsview LICENSE
    tar -xzf $archive -C $extract
}

$program = Join-Path $extract $exe
& $program --version
$fixture = (Resolve-Path 'internal/parser/testdata/data-version-corpus/pi').Path
$data = Join-Path $scratch 'data'
$found = & $program discover --root "pi=$fixture" --data-dir $data | ConvertFrom-Json
if ($found.Sessions.Count -ne 1) { throw 'Expected one Pi fixture session' }
$snapshot = & $program capture $found.Sessions[0].Key --root "pi=$fixture" --data-dir $data
$saved = & $program capture list --data-dir $data | ConvertFrom-Json
if ($saved.Snapshot -ne $snapshot) { throw 'Expected the captured snapshot' }

$digest = (Get-FileHash -LiteralPath $archive -Algorithm SHA256).Hash.ToLowerInvariant()
"$digest  $([IO.Path]::GetFileName($archive))" | Set-Content -LiteralPath (Join-Path $package 'SHA256SUMS.txt') -Encoding ascii
